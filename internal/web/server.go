// Package web is fbmon's HTTP server: the JSON API and the embedded UI.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/firebird"
	"fbmon/internal/store"
)

// Deps is what the server needs from the rest of the app.
type Deps struct {
	Store   *store.Store
	Manager *core.Manager
	Runs    *core.Runs
	// Incidents is the incident detector; nil in tests that do not need it.
	Incidents *core.Detector
	// Reports makes and serves reports; nil switches the endpoints off.
	Reports *ReportDeps
	// Disks serves the Disks page; nil switches the endpoints off.
	Disks *DisksDeps
	// Network serves the Network page (ADR 007); nil switches the endpoints off.
	Network *NetworkDeps
	// Settings serves the Settings page; nil switches its endpoints off.
	Settings *SettingsDeps
	// Firebird is the shared client; nil when no firebird section is configured.
	Firebird *firebird.Client
	Clock    core.Clock
	Log      *slog.Logger
	Static   fs.FS // the UI files, index.html at the root
	Version  string
}

// Server serves the API and the UI.
type Server struct {
	deps    Deps
	started time.Time
	http    *http.Server
}

func New(listen string, d Deps) *Server {
	s := &Server{deps: d, started: d.Clock.Now()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.health)
	s.routes(mux)
	mux.HandleFunc("GET /mark", s.markPage)
	mux.Handle("GET /", staticHandler(d.Static))
	s.http = &http.Server{
		Addr:              listen,
		Handler:           logRequests(d.Log, mux),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(d.Log.Handler(), slog.LevelWarn),
	}
	return s
}

// Handler returns the HTTP handler, for tests.
func (s *Server) Handler() http.Handler { return s.http.Handler }

// Serve listens on the configured address until Shutdown.
func (s *Server) Serve(ln net.Listener) error {
	err := s.http.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Listen opens the configured address.
func (s *Server) Listen() (net.Listener, error) { return net.Listen("tcp", s.http.Addr) }

// Shutdown stops accepting requests and waits for running ones.
func (s *Server) Shutdown(ctx context.Context) error { return s.http.Shutdown(ctx) }

type healthResponse struct {
	Status  string      `json:"status"` // "ok" or "error"
	Version string      `json:"version"`
	TimeMs  int64       `json:"time_ms"`
	UptimeS int64       `json:"uptime_s"`
	DB      string      `json:"db"`
	Modules core.Status `json:"modules"`
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	now := s.deps.Clock.Now()
	resp := healthResponse{
		Status:  "ok",
		Version: s.deps.Version,
		TimeMs:  now.UnixMilli(),
		UptimeS: int64(now.Sub(s.started).Seconds()),
		DB:      "ok",
		Modules: s.deps.Manager.Status(),
	}
	code := http.StatusOK
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.deps.Store.Ping(ctx); err != nil {
		s.deps.Log.Error("health: database does not answer", "err", err)
		resp.Status, resp.DB = "error", "unreachable"
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, resp)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func staticHandler(files fs.FS) http.Handler {
	fileServer := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		fileServer.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.code = code
	r.ResponseWriter.WriteHeader(code)
}

func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t0 := time.Now()
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Debug("http", "method", r.Method, "path", r.URL.Path, "code", rec.code, "took", time.Since(t0))
	})
}
