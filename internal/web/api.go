package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/firebird"
	"fbmon/internal/store"
)

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("PUT /api/profile", s.setProfile)
	mux.HandleFunc("GET /api/runs", s.listRuns)
	mux.HandleFunc("POST /api/runs", s.startRun)
	mux.HandleFunc("POST /api/runs/stop", s.stopRun)
	mux.HandleFunc("PATCH /api/runs/{id}", s.updateRun)
	mux.HandleFunc("GET /api/runs/compare", s.compareRuns)
	mux.HandleFunc("GET /api/marks", s.listMarks)
	mux.HandleFunc("GET /api/incidents", s.listIncidents)
	mux.HandleFunc("GET /api/incidents/{id}", s.getIncident)
	s.reportRoutes(mux)
	s.diskRoutes(mux)
	s.networkRoutes(mux)
	s.settingsRoutes(mux)
	mux.HandleFunc("POST /api/marks", s.addMark)
	mux.HandleFunc("GET /api/modules", s.listModules)
	mux.HandleFunc("PUT /api/modules/{name}", s.updateModule)
	mux.HandleFunc("GET /api/metrics", s.listMetrics)
	mux.HandleFunc("GET /api/metrics/query", s.queryMetrics)
	mux.HandleFunc("GET /api/events", s.listEventTables)
	mux.HandleFunc("GET /api/events/{id}", s.queryEvents)
	mux.HandleFunc("POST /api/firebird/test", s.testFirebird)
}

// apiError is the JSON body of every error answer.
type apiError struct {
	Error string `json:"error"`
}

func (s *Server) fail(w http.ResponseWriter, code int, err error) {
	if code >= 500 {
		s.deps.Log.Error("api", "err", err)
	}
	writeJSON(w, code, apiError{Error: err.Error()})
}

// readJSON decodes a small JSON body into v, rejecting unknown fields.
func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("bad JSON body: %w", err)
	}
	return nil
}

// timeRange reads from/to (UTC epoch ms) from the query. Defaults: the last hour.
func (s *Server) timeRange(r *http.Request) (from, to int64, err error) {
	q := r.URL.Query()
	to = s.deps.Clock.Now().UnixMilli()
	if v := q.Get("to"); v != "" {
		if to, err = strconv.ParseInt(v, 10, 64); err != nil {
			return 0, 0, fmt.Errorf("to: %w", err)
		}
	}
	from = to - time.Hour.Milliseconds()
	if v := q.Get("from"); v != "" {
		if from, err = strconv.ParseInt(v, 10, 64); err != nil {
			return 0, 0, fmt.Errorf("from: %w", err)
		}
	}
	if to < from {
		return 0, 0, errors.New("to is before from")
	}
	return from, to, nil
}

type statusResponse struct {
	Profile core.Profile `json:"profile"`
	Run     *store.Run   `json:"run"`
	TimeMs  int64        `json:"time_ms"`
	// Incident is the open incident, if any.
	Incident *store.Incident `json:"incident"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	resp := statusResponse{Profile: s.deps.Manager.Scheduler().Profile(), TimeMs: s.deps.Clock.Now().UnixMilli()}
	run, ok, err := s.deps.Runs.Active(r.Context())
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	if ok {
		resp.Run = &run
	}
	if s.deps.Incidents != nil {
		if in, ok := s.deps.Incidents.Current(); ok {
			resp.Incident = &in
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// live replaces the open incident's stored row with the detector's state,
// which may be a few seconds newer.
func (s *Server) live(in store.Incident) store.Incident {
	if s.deps.Incidents != nil && in.Open() {
		if cur, ok := s.deps.Incidents.Current(); ok && cur.ID == in.ID {
			return cur
		}
	}
	return in
}

func (s *Server) listIncidents(w http.ResponseWriter, r *http.Request) {
	from, to, err := s.timeRange(r)
	if err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	limit := 500
	if v := r.URL.Query().Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 {
			s.fail(w, http.StatusBadRequest, errors.New("limit must be a positive number"))
			return
		}
	}
	list, err := s.deps.Store.ListIncidents(r.Context(), from, to, limit)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	for i := range list {
		list[i] = s.live(list[i])
	}
	writeJSON(w, http.StatusOK, list)
}

// IncidentWindow is how much before and after an incident its detail page
// shows (SPEC §9: ±2 min).
const IncidentWindow = 2 * time.Minute

type incidentResponse struct {
	store.Incident
	// The detail page's range: opened_at − 2 min to closed_at (or now) + 2 min.
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

func (s *Server) getIncident(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.fail(w, http.StatusBadRequest, errors.New("id must be a number"))
		return
	}
	in, err := s.deps.Store.GetIncident(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.fail(w, http.StatusNotFound, fmt.Errorf("no incident %d", id))
		return
	}
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	in = s.live(in)
	end := in.ClosedAt
	if end == 0 {
		end = s.deps.Clock.Now().UnixMilli()
	}
	win := IncidentWindow.Milliseconds()
	writeJSON(w, http.StatusOK, incidentResponse{Incident: in, From: in.OpenedAt - win, To: end + win})
}

func (s *Server) setProfile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Profile core.Profile `json:"profile"`
	}
	if err := readJSON(w, r, &body); err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	if err := s.deps.Manager.Scheduler().SetProfile(body.Profile); err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	s.status(w, r)
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 10000 {
			s.fail(w, http.StatusBadRequest, errors.New("limit must be 1..10000"))
			return
		}
		limit = n
	}
	runs, err := s.deps.Store.ListRuns(r.Context(), limit)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) startRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name    string       `json:"name"`
		Notes   string       `json:"notes"`
		Profile core.Profile `json:"profile"`
	}
	if err := readJSON(w, r, &body); err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	run, err := s.deps.Runs.Start(r.Context(), body.Name, body.Notes, body.Profile)
	switch {
	case errors.Is(err, store.ErrRunActive):
		s.fail(w, http.StatusConflict, err)
	case errors.Is(err, core.ErrInvalidProfile):
		s.fail(w, http.StatusBadRequest, err)
	case err != nil:
		s.fail(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusCreated, run)
	}
}

func (s *Server) stopRun(w http.ResponseWriter, r *http.Request) {
	run, err := s.deps.Runs.Stop(r.Context())
	switch {
	case errors.Is(err, core.ErrNoActiveRun):
		s.fail(w, http.StatusConflict, err)
	case err != nil:
		s.fail(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusOK, run)
	}
}

func (s *Server) updateRun(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.fail(w, http.StatusBadRequest, errors.New("run id must be a number"))
		return
	}
	var body store.RunChange
	if err := readJSON(w, r, &body); err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	run, err := s.deps.Runs.Update(r.Context(), id, body)
	switch {
	case errors.Is(err, core.ErrInvalidRun):
		s.fail(w, http.StatusBadRequest, err)
	case errors.Is(err, store.ErrNotFound):
		s.fail(w, http.StatusNotFound, err)
	case err != nil:
		s.fail(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusOK, run)
	}
}

// compareRow is one metric of a run comparison; A or B is nil when that
// run has no data of it.
type compareRow struct {
	store.Metric
	A *store.MetricStats `json:"a,omitempty"`
	B *store.MetricStats `json:"b,omitempty"`
}

type compareResponse struct {
	A       store.Run    `json:"a"`
	B       store.Run    `json:"b"`
	Metrics []compareRow `json:"metrics"`
}

// compareRuns gives the percentiles of every metric in two runs side by
// side (SPEC §9 Runs). An active run counts up to now.
func (s *Server) compareRuns(w http.ResponseWriter, r *http.Request) {
	var runs [2]store.Run
	var stats [2]map[int64]store.MetricStats
	var metrics []store.Metric
	for i, key := range []string{"a", "b"} {
		id, err := strconv.ParseInt(r.URL.Query().Get(key), 10, 64)
		if err != nil {
			s.fail(w, http.StatusBadRequest, fmt.Errorf("%s must be a run id", key))
			return
		}
		run, err := s.deps.Store.GetRun(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, http.StatusNotFound, err)
			return
		}
		if err != nil {
			s.fail(w, http.StatusInternalServerError, err)
			return
		}
		to := run.EndedAt
		if to == 0 {
			to = core.NowMs(s.deps.Clock)
		}
		runs[i] = run
		if metrics, stats[i], err = s.deps.Store.RangeStats(r.Context(), run.StartedAt, to); err != nil {
			s.fail(w, http.StatusInternalServerError, err)
			return
		}
	}
	resp := compareResponse{A: runs[0], B: runs[1], Metrics: []compareRow{}}
	for _, m := range metrics {
		row := compareRow{Metric: m}
		if st, ok := stats[0][m.ID]; ok {
			row.A = &st
		}
		if st, ok := stats[1][m.ID]; ok {
			row.B = &st
		}
		if row.A != nil || row.B != nil {
			resp.Metrics = append(resp.Metrics, row)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) listMarks(w http.ResponseWriter, r *http.Request) {
	from, to, err := s.timeRange(r)
	if err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	marks, err := s.deps.Store.ListMarks(r.Context(), from, to)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, marks)
}

// markSources are the sources a client may name; the client's IP is added.
var markSources = map[string]bool{"ui": true, "mark-page": true, "api": true}

func (s *Server) addMark(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note   string `json:"note"`
		TS     int64  `json:"ts"`
		Source string `json:"source"`
	}
	if err := readJSON(w, r, &body); err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	source := body.Source
	if !markSources[source] {
		source = "api"
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		source += "@" + host
	}
	m, err := s.deps.Runs.AddMark(r.Context(), body.Note, source, body.TS)
	if err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, m)
}

// moduleResponse is one row of the Modules page.
type moduleResponse struct {
	core.ModuleView
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	LastOK    int64  `json:"last_ok,omitempty"`
	LastError string `json:"last_error,omitempty"`
}

func (s *Server) moduleList(r *http.Request) ([]moduleResponse, error) {
	states, err := s.deps.Store.ModuleStates(r.Context())
	if err != nil {
		return nil, err
	}
	byName := make(map[string]store.ModuleState, len(states))
	for _, st := range states {
		byName[st.Name] = st
	}
	views := s.deps.Manager.Modules()
	out := make([]moduleResponse, 0, len(views))
	for _, v := range views {
		st := byName[v.Name]
		out = append(out, moduleResponse{ModuleView: v, Available: st.Available, Reason: st.Reason,
			LastOK: st.LastOK, LastError: st.LastError})
	}
	return out, nil
}

func (s *Server) listModules(w http.ResponseWriter, r *http.Request) {
	list, err := s.moduleList(r)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) updateModule(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := readJSON(w, r, &body); err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	if body.Enabled == nil {
		s.fail(w, http.StatusBadRequest, errors.New(`body needs "enabled"`))
		return
	}
	name := r.PathValue("name")
	err := s.deps.Manager.SetEnabled(r.Context(), name, *body.Enabled)
	switch {
	case errors.Is(err, core.ErrUnknownModule):
		s.fail(w, http.StatusNotFound, err)
		return
	case err != nil:
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	list, err := s.moduleList(r)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	for _, m := range list {
		if m.Name == name {
			writeJSON(w, http.StatusOK, m)
			return
		}
	}
	s.fail(w, http.StatusNotFound, fmt.Errorf("module %s", name))
}

func (s *Server) listMetrics(w http.ResponseWriter, r *http.Request) {
	metrics, err := s.deps.Store.ListMetrics(r.Context())
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, metrics)
}

// maxQueryNames caps the metric names in one query.
const maxQueryNames = 50

func (s *Server) queryMetrics(w http.ResponseWriter, r *http.Request) {
	from, to, err := s.timeRange(r)
	if err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	var names []string
	for _, n := range strings.Split(r.URL.Query().Get("names"), ",") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	if len(names) > maxQueryNames {
		s.fail(w, http.StatusBadRequest, fmt.Errorf("at most %d names", maxQueryNames))
		return
	}
	var step int64
	if v := r.URL.Query().Get("step"); v != "" {
		if step, err = strconv.ParseInt(v, 10, 64); err != nil || step < 0 {
			s.fail(w, http.StatusBadRequest, errors.New("step must be a whole number of ms"))
			return
		}
	}
	if step == 0 {
		step = (to - from) / 1000 // about 1000 points per series
	}
	set, err := s.deps.Store.QueryMetrics(r.Context(), names, from, to, step)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, set)
}

// coreEventTables are the tables every fbmon has; modules add their own.
var coreEventTables = []store.EventTable{
	{ID: "incidents", Title: "Incidents", Table: "incident", TSCol: "opened_at", Columns: []store.EventColumn{
		{Name: "id", Title: "ID", Type: "number"},
		{Name: "opened_at", Title: "Opened", Type: "time"},
		{Name: "closed_at", Title: "Closed", Type: "time"},
		{Name: "summary", Title: "Summary", Type: "text"},
		{Name: "triggers", Title: "Triggers", Type: "text"},
		{Name: "run_id", Title: "Run", Type: "number"},
	}},
	{ID: "marks", Title: "Marks", Table: "mark", TSCol: "ts", Columns: []store.EventColumn{
		{Name: "ts", Title: "Time", Type: "time"},
		{Name: "note", Title: "Note", Type: "text"},
		{Name: "source", Title: "Source", Type: "text"},
		{Name: "run_id", Title: "Run", Type: "number"},
	}},
	{ID: "runs", Title: "Runs", Table: "run", TSCol: "started_at", Columns: []store.EventColumn{
		{Name: "id", Title: "ID", Type: "number"},
		{Name: "started_at", Title: "Started", Type: "time"},
		{Name: "ended_at", Title: "Ended", Type: "time"},
		{Name: "name", Title: "Name", Type: "text"},
		{Name: "profile", Title: "Profile", Type: "text"},
		{Name: "notes", Title: "Notes", Type: "text"},
	}},
}

func (s *Server) eventTables() []store.EventTable {
	return append(append([]store.EventTable(nil), coreEventTables...), s.deps.Manager.EventTables()...)
}

func (s *Server) listEventTables(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.eventTables())
}

type eventsResponse struct {
	Table store.EventTable `json:"table"`
	Rows  []map[string]any `json:"rows"`
	More  bool             `json:"more"` // the limit cut the result
}

func (s *Server) queryEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var table *store.EventTable
	for _, t := range s.eventTables() {
		if t.ID == id {
			table = &t
			break
		}
	}
	if table == nil {
		s.fail(w, http.StatusNotFound, fmt.Errorf("no event table %q", id))
		return
	}
	from, to, err := s.timeRange(r)
	if err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	limit := store.MaxEventRows
	if v := r.URL.Query().Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil {
			s.fail(w, http.StatusBadRequest, errors.New("limit must be a number"))
			return
		}
	}
	rows, more, err := s.deps.Store.QueryEvents(r.Context(), *table, from, to, limit)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, eventsResponse{Table: *table, Rows: rows, More: more})
}

// markPage serves the minimal page for bookmarks on client PCs (SPEC §9).
func (s *Server) markPage(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(s.deps.Static, "mark.html")
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// firebirdTestResponse is the Settings page's connection test result.
type firebirdTestResponse struct {
	OK     bool                 `json:"ok"`
	Target string               `json:"target,omitempty"` // host:port:database, never the password
	User   string               `json:"user,omitempty"`
	Error  string               `json:"error,omitempty"`
	Server *firebird.ServerInfo `json:"server,omitempty"`
}

// testFirebird opens a fresh attachment with the configured settings and
// reports what the server says (SPEC M3: connection test in Settings).
// A failed connection is still a 200: the test ran, its answer is "no".
func (s *Server) testFirebird(w http.ResponseWriter, r *http.Request) {
	fb := s.deps.Firebird
	resp := firebirdTestResponse{}
	if p := fb.Problem(); p != "" {
		resp.Error = p
		writeJSON(w, http.StatusOK, resp)
		return
	}
	cfg := fb.Config()
	resp.Target = net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)) + ":" + cfg.Database
	resp.User = cfg.User
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	info, err := fb.Test(ctx)
	if err != nil {
		resp.Error = err.Error()
	} else {
		resp.OK, resp.Server = true, &info
	}
	writeJSON(w, http.StatusOK, resp)
}
