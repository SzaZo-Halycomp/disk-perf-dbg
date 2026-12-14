package web

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/docker"
	"fbmon/internal/store"
)

// SettingsDeps is what the Settings page needs (SPEC §9).
type SettingsDeps struct {
	Live *core.LiveSettings
	// Docker is nil when no socket is configured.
	Docker *docker.Client
	// FirebirdContainer is firebird.container, "" when not set.
	FirebirdContainer string

	mu          sync.Mutex
	lastCompact *compactAnswer
}

func (s *Server) settingsRoutes(mux *http.ServeMux) {
	off := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if s.deps.Settings == nil {
				s.fail(w, http.StatusNotFound, errors.New("settings are not configured"))
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /api/settings", off(s.getSettings))
	mux.HandleFunc("PUT /api/settings", off(s.putSettings))
	mux.HandleFunc("POST /api/docker/test", off(s.testDocker))
	mux.HandleFunc("POST /api/store/compact", off(s.compactStore))
}

type settingsAnswer struct {
	Settings    core.Settings  `json:"settings"`
	DB          store.DBInfo   `json:"db"`
	LastCompact *compactAnswer `json:"last_compact,omitempty"`
	Docker      string         `json:"docker_socket"` // "" = not configured
}

type compactAnswer struct {
	At     int64               `json:"at"`
	Result store.CompactResult `json:"result"`
	Error  string              `json:"error,omitempty"`
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	d := s.deps.Settings
	db, err := s.deps.Store.Info(r.Context())
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	a := settingsAnswer{Settings: d.Live.Get(), DB: db}
	if d.Docker != nil {
		a.Docker = d.Docker.Socket()
	}
	d.mu.Lock()
	a.LastCompact = d.lastCompact
	d.mu.Unlock()
	writeJSON(w, http.StatusOK, a)
}

// putSettings saves thresholds and retention to fbmon.yaml and applies them
// at once: the detector and the probes use the new thresholds from their
// next event or cycle, retention from the next nightly cleanup.
func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var body core.Settings
	if err := readJSON(w, r, &body); err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	err := s.deps.Settings.Live.Set(body)
	switch {
	case errors.Is(err, core.ErrInvalidSettings):
		s.fail(w, http.StatusBadRequest, err)
		return
	case err != nil:
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	s.deps.Log.Info("settings saved", "thresholds", body.Incidents.Thresholds,
		"burst_minutes", body.Incidents.BurstMinutes, "raw_days", body.RawRetentionDays,
		"rollup_days", body.RollupRetentionDays)
	s.getSettings(w, r)
}

// dockerTestAnswer is the Settings page's Docker test result. A daemon that
// does not answer is still a 200: the test ran, its answer is "no".
type dockerTestAnswer struct {
	OK        bool              `json:"ok"`
	Socket    string            `json:"socket,omitempty"`
	Error     string            `json:"error,omitempty"`
	Running   int               `json:"running"`            // running containers
	Firebird  *docker.Container `json:"firebird,omitempty"` // firebird.container, when set and found
	FBName    string            `json:"firebird_name,omitempty"`
	FBError   string            `json:"firebird_error,omitempty"`
	ElapsedMs int64             `json:"elapsed_ms"`
}

func (s *Server) testDocker(w http.ResponseWriter, r *http.Request) {
	d := s.deps.Settings
	var a dockerTestAnswer
	if d.Docker == nil {
		a.Error = "docker.socket is not set in fbmon.yaml"
		writeJSON(w, http.StatusOK, a)
		return
	}
	a.Socket = d.Docker.Socket()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	start := time.Now()
	if err := d.Docker.Ping(ctx); err != nil {
		a.Error = err.Error()
		a.ElapsedMs = time.Since(start).Milliseconds()
		writeJSON(w, http.StatusOK, a)
		return
	}
	list, err := d.Docker.List(ctx)
	if err != nil {
		a.Error = "ping answered, but listing containers failed: " + err.Error()
	} else {
		a.OK, a.Running = true, len(list)
	}
	if name := d.FirebirdContainer; name != "" {
		a.FBName = name
		if c, err := d.Docker.Inspect(ctx, name); err != nil {
			a.FBError = err.Error()
		} else {
			c.Labels = nil // long and not needed here
			a.Firebird = &c
		}
	}
	a.ElapsedMs = time.Since(start).Milliseconds()
	writeJSON(w, http.StatusOK, a)
}

// compactStore starts a VACUUM in the background (it can take minutes, longer
// than an HTTP answer may) and answers 202; GET /api/settings shows
// db.compacting and, when it is done, last_compact.
func (s *Server) compactStore(w http.ResponseWriter, r *http.Request) {
	d := s.deps.Settings
	if info, err := s.deps.Store.Info(r.Context()); err == nil {
		if info.Compacting {
			s.fail(w, http.StatusConflict, store.ErrCompactRunning)
			return
		}
		// VACUUM writes a full copy before it drops the old one.
		if info.DiskFree >= 0 && info.DiskFree < info.SizeBytes {
			s.fail(w, http.StatusConflict, errors.New("not enough free disk space: compacting needs up to the database's size"))
			return
		}
	}
	started := make(chan error, 1)
	go func() {
		log := s.deps.Log
		log.Warn("compacting the database: writes wait until it ends")
		res, err := s.deps.Store.Compact(context.Background())
		if errors.Is(err, store.ErrCompactRunning) {
			started <- err
			return
		}
		close(started)
		a := &compactAnswer{At: s.deps.Clock.Now().UnixMilli(), Result: res}
		if err != nil {
			a.Error = err.Error()
			log.Error("compact failed", "err", err)
		} else {
			log.Info("compact done", "before_mb", res.Before>>20, "after_mb", res.After>>20,
				"took_ms", res.TookMs, "auto_vacuum_changed", res.Changed)
		}
		d.mu.Lock()
		d.lastCompact = a
		d.mu.Unlock()
	}()
	// Wait a moment so a second click gets its 409 here, not silently.
	select {
	case err := <-started:
		if err != nil {
			s.fail(w, http.StatusConflict, err)
			return
		}
	case <-time.After(200 * time.Millisecond):
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"started": true})
}
