// Package fbtrace runs a Firebird trace session over the Services API
// (SPEC §5.4 fb-trace, ADR 002) and stores what it reports: slow
// statements, procedures and triggers, failed statements with their error,
// slow commits and rollbacks, and (detailed profile) attach/detach. It also
// keeps per-second rates of statements, transactions, connections, errors
// and lock conflicts.
//
// Safety (SPEC §10.3): one session, named fbmon-<instance>; time threshold
// always set; parameters suppressed unless log_params; stopped on exit.
package fbtrace

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/firebird"
	"fbmon/internal/store"
)

// Module is the fb-trace module.
type Module struct {
	fb   *firebird.Client
	name string // session name

	thrLight, thrDetailed int
	commitMs              int64
	dbPattern             string
	logParams             bool
	maxSQL                int

	env    core.ModuleEnv
	cancel context.CancelFunc
	done   chan struct{}
}

// New returns the module.
func New(cfg *core.Config, fb *firebird.Client) *Module {
	mc, _ := cfg.Module("fb-trace")
	m := &Module{
		fb: fb,
		// Stable across container re-creation, so a leftover session of
		// this instance is found and stopped. Two fbmon on one server need
		// different instance names.
		name:        "fbmon-" + mc.String("instance", "main"),
		thrLight:    mc.Int("threshold_light_ms", 1000),
		thrDetailed: mc.Int("threshold_detailed_ms", 200),
		commitMs:    int64(mc.Int("commit_threshold_ms", 100)),
		dbPattern:   mc.String("db_pattern", ""),
		maxSQL:      mc.Int("max_sql_length", 2000),
	}
	if v, ok := mc.Extra["log_params"].(bool); ok {
		m.logParams = v
	}
	if m.dbPattern == "" && cfg.Firebird != nil {
		m.dbPattern = defaultPattern(cfg.Firebird.Database)
	}
	return m
}

// defaultPattern matches the monitored database by its file name.
func defaultPattern(database string) string {
	name := database
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		return ""
	}
	return "%" + name
}

func (*Module) Name() string  { return "fb-trace" }
func (*Module) Group() string { return "firebird" }

func (m *Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title: "Firebird trace",
		Description: fmt.Sprintf("Trace session %s over the Services API: statements slower than %d ms (light) / %d ms (detailed), failed statements with their error, commits and rollbacks over %d ms; rates of statements, transactions, connections, errors and lock conflicts.",
			m.name, m.thrLight, m.thrDetailed, m.commitMs),
		Streaming: true,
		Metrics: []core.MetricInfo{
			{Name: "fbtrace.slow_statements_s", Unit: "/s", Description: "statements over the trace threshold"},
			{Name: "fbtrace.commits_s", Unit: "/s"}, {Name: "fbtrace.rollbacks_s", Unit: "/s"},
			{Name: "fbtrace.max_commit_ms", Unit: "ms", Description: "slowest commit in the interval"},
			{Name: "fbtrace.attaches_s", Unit: "/s"}, {Name: "fbtrace.detaches_s", Unit: "/s"},
			{Name: "fbtrace.errors_s", Unit: "/s"},
			{Name: "fbtrace.lock_conflicts", Description: "lock conflicts, deadlocks, update conflicts and lock timeouts in the interval"},
		},
		EventTables: []store.EventTable{{
			ID: "fb-trace", Title: "Trace", Table: "fb_trace_event", TSCol: "ts",
			Columns: []store.EventColumn{
				{Name: "ts", Title: "Time", Type: "time"},
				{Name: "event", Title: "Event", Type: "text"},
				{Name: "failed", Title: "Failed", Type: "number"},
				{Name: "duration_ms", Title: "ms", Type: "number"},
				{Name: "user_name", Title: "User", Type: "text"},
				{Name: "ip", Title: "Client", Type: "text"},
				{Name: "process", Title: "Process", Type: "text"},
				{Name: "att_id", Title: "Att", Type: "number"},
				{Name: "tra_id", Title: "Tx", Type: "number"},
				{Name: "object", Title: "Object", Type: "text"},
				{Name: "sql", Title: "SQL", Type: "text"},
				{Name: "plan", Title: "Plan", Type: "text"},
				{Name: "error", Title: "Error", Type: "text"},
				{Name: "reads", Title: "Reads", Type: "number"},
				{Name: "writes", Title: "Writes", Type: "number"},
				{Name: "fetches", Title: "Fetches", Type: "number"},
				{Name: "marks", Title: "Marks", Type: "number"},
				{Name: "records", Title: "Records", Type: "number"},
			},
		}},
	}
}

func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE fb_trace_event (ts INTEGER NOT NULL, event TEXT NOT NULL, failed INTEGER NOT NULL DEFAULT 0,
			att_id INTEGER, tra_id INTEGER, user_name TEXT, ip TEXT, process TEXT, duration_ms INTEGER,
			reads INTEGER, writes INTEGER, fetches INTEGER, marks INTEGER, records INTEGER,
			object TEXT, sql TEXT, plan TEXT, params TEXT, error TEXT, run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX fb_trace_event_ts ON fb_trace_event(ts)`,
	}
}

func (m *Module) Check(context.Context) core.PrereqResult {
	if p := m.fb.Problem(); p != "" {
		return core.Unavailable(p)
	}
	if m.dbPattern == "" {
		return core.Unavailable("modules.fb-trace.db_pattern not set and no database to derive it from")
	}
	return core.Available()
}

func (m *Module) Start(_ context.Context, env core.ModuleEnv) error {
	m.env = env
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel, m.done = cancel, make(chan struct{})
	go func() {
		defer close(m.done)
		m.run(ctx)
	}()
	return nil
}

func (m *Module) Stop(ctx context.Context) error {
	if m.cancel == nil {
		return nil
	}
	m.cancel()
	select {
	case <-m.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	m.cancel = nil
	return nil
}

func (*Module) Collect(context.Context, core.Profile) error { return nil }
func (*Module) Rules() []core.Rule                          { return nil }
func (*Module) ReportSection(context.Context, core.TimeRange) (core.Section, error) {
	return core.Section{}, nil
}

// Config is the trace configuration for threshold ms (Firebird 3+ syntax).
func (m *Module) Config(thresholdMs int) string {
	args := "\tmax_arg_count = 0\n\tmax_arg_length = 0\n"
	if m.logParams {
		args = "\tmax_arg_count = 30\n\tmax_arg_length = 80\n"
	}
	return fmt.Sprintf(`database = %s
{
	enabled = true
	log_connections = true
	log_transactions = true
	log_statement_finish = true
	log_procedure_finish = true
	log_function_finish = true
	log_trigger_finish = true
	log_errors = true
	log_warnings = true
	log_initfini = false
	print_perf = true
	print_plan = true
	time_threshold = %d
	max_sql_length = %d
%s}
`, m.dbPattern, thresholdMs, m.maxSQL, args)
}

func (m *Module) threshold(p core.Profile) int {
	if p == core.ProfileDetailed {
		return m.thrDetailed
	}
	return m.thrLight
}

// ---- session loop ----------------------------------------------------------

const (
	flushEvery   = time.Second      // pending block and stored rows
	metricsEvery = 10 * time.Second // rates
)

func (m *Module) run(ctx context.Context) {
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := m.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errProfileChanged) {
			m.env.Logger.Info("profile changed, restarting the trace session with the new threshold")
			continue
		}
		if time.Since(started) > time.Minute {
			backoff = 5 * time.Second
		}
		m.env.Logger.Warn("trace session ended, restarting", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < time.Minute {
			backoff *= 2
		}
	}
}

// errProfileChanged ends a session so the next one uses the new threshold.
var errProfileChanged = errors.New("profile changed")

// session runs one trace session until the stream breaks, the profile
// changes or ctx ends.
func (m *Module) session(ctx context.Context) error {
	m.stopStale(ctx)
	profile := m.env.CurrentProfile()
	tr, err := m.fb.StartTrace(ctx, m.name, m.Config(m.threshold(profile)))
	if err != nil {
		return err
	}
	m.env.Logger.Info("trace session started", "id", tr.ID(), "name", m.name, "threshold_ms", m.threshold(profile))

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Runs before cancel: stop the session first, then the reader. Closing
	// the reader's service connection first would end the session on the
	// server already, and the stop request would find nothing to stop.
	defer func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer ccancel()
		if err := tr.Close(cctx); err != nil {
			m.env.Logger.Warn("stop trace session", "id", tr.ID(), "err", err)
		}
	}()
	lines := make(chan string, 4096)
	readErr := make(chan error, 1)
	go func() { readErr <- tr.Read(sctx, lines) }()

	h := newHandler(m, profile)
	flush := time.NewTicker(flushEvery)
	defer flush.Stop()
	metrics := time.NewTicker(metricsEvery)
	defer metrics.Stop()
	lastData := time.Now()
	for {
		select {
		case <-ctx.Done():
			h.flush(true)
			return ctx.Err()
		case err := <-readErr:
			h.flush(true)
			h.writeMetrics()
			return err
		case line := <-lines:
			lastData = time.Now()
			h.line(line)
		case <-flush.C:
			// A block is complete only when the next one starts; after a
			// quiet second the last one is complete too.
			h.flush(time.Since(lastData) >= flushEvery)
		case <-metrics.C:
			h.writeMetrics()
			if p := m.env.CurrentProfile(); p != profile {
				h.flush(true)
				return errProfileChanged
			}
		}
	}
}

// stopStale stops leftover sessions of this instance (a crash or kill
// leaves them running on the server).
func (m *Module) stopStale(ctx context.Context) {
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := m.fb.ListTraces(lctx)
	if err != nil {
		m.env.Logger.Warn("list trace sessions", "err", err)
		return
	}
	for _, s := range list {
		if s.Name == m.name {
			if err := m.fb.StopTrace(lctx, s.ID); err != nil {
				m.env.Logger.Warn("stop stale trace session", "id", s.ID, "err", err)
			} else {
				m.env.Logger.Info("stopped stale trace session", "id", s.ID, "name", s.Name)
			}
		}
	}
}

// ---- event handling --------------------------------------------------------

// lock conflict family: lock_conflict, deadlock, update_conflict, lock_timeout
var lockCodes = map[int64]bool{335544345: true, 335544336: true, 335544451: true, 335544510: true}

type row struct {
	ev    *Event
	ts    int64
	kind  string
	error string
}

type handler struct {
	m       *Module
	profile core.Profile
	parser  Parser
	rows    []*row // waiting for flush (an ERROR AT may still join a failed statement)

	start                                 time.Time
	slow, commits, rollbacks              int
	attaches, detaches, errors, lockConfl int
	maxCommit                             int64
}

func newHandler(m *Module, p core.Profile) *handler {
	return &handler{m: m, profile: p, parser: Parser{KeepParams: m.logParams}, start: time.Now()}
}

func (h *handler) line(l string) {
	if ev := h.parser.Feed(l); ev != nil {
		h.event(ev)
	}
}

// ownProcess reports fbmon's own attachments (its MON$ polling and probe).
func ownProcess(p string) bool {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	return p == "fbmon" || p == "fbmon.exe"
}

// kindName maps a trace event kind to the stored event name ("" = not stored).
func kindName(k string) string {
	switch k {
	case "EXECUTE_STATEMENT_FINISH":
		return "statement"
	case "EXECUTE_PROCEDURE_FINISH":
		return "procedure"
	case "EXECUTE_FUNCTION_FINISH":
		return "function"
	case "EXECUTE_TRIGGER_FINISH":
		return "trigger"
	case "COMMIT_TRANSACTION", "COMMIT_RETAINING":
		return "commit"
	case "ROLLBACK_TRANSACTION", "ROLLBACK_RETAINING":
		return "rollback"
	case "ATTACH_DATABASE":
		return "attach"
	case "DETACH_DATABASE":
		return "detach"
	}
	if strings.HasPrefix(k, "ERROR AT") {
		return "error"
	}
	if strings.HasPrefix(k, "WARNING AT") {
		return "warning"
	}
	return ""
}

func (h *handler) event(ev *Event) {
	if ownProcess(ev.Process) {
		return
	}
	kind := kindName(ev.Kind)
	store := false
	switch kind {
	case "statement", "procedure", "function", "trigger":
		h.slow++ // only events over the threshold reach us
		store = true
	case "commit":
		h.commits++
		if ev.DurationMs > h.maxCommit {
			h.maxCommit = ev.DurationMs
		}
		store = ev.DurationMs >= h.m.commitMs
	case "rollback":
		h.rollbacks++
		store = ev.DurationMs >= h.m.commitMs
	case "attach":
		h.attaches++
		store = h.profile == core.ProfileDetailed
	case "detach":
		h.detaches++
		store = h.profile == core.ProfileDetailed
	case "error", "warning":
		if kind == "error" {
			h.errors++
		}
		for _, c := range ev.ErrorCodes {
			if lockCodes[c] {
				h.lockConfl++
				h.m.env.Bus.Publish(core.Event{Topic: "trace.lock_conflict", TS: h.ts(ev), Module: "fb-trace",
					Data: map[string]any{"att_id": ev.AttID, "ip": ev.IP(), "error": ev.ErrorText}})
				break
			}
		}
		// The error belongs to the failed statement just before it.
		for i := len(h.rows) - 1; i >= 0; i-- {
			r := h.rows[i]
			if r.ev.AttID == ev.AttID && r.ev.Failed && r.error == "" {
				r.error = ev.ErrorText
				return
			}
		}
		store = true
	}
	if store {
		h.rows = append(h.rows, &row{ev: ev, ts: h.ts(ev), kind: kind})
	}
}

// ts converts the trace's server wall time to UTC: the server writes its
// local time without a zone, and the event arrives within seconds, so the
// difference to now, rounded to 15 minutes, is the zone offset.
func (h *handler) ts(ev *Event) int64 {
	now := h.m.env.Clock.Now()
	off := now.Sub(ev.TS).Round(15 * time.Minute)
	return ev.TS.Add(off).UnixMilli()
}

// flush writes the rows; with all false it keeps the newest rows for a
// moment, in case their ERROR AT is still on its way.
func (h *handler) flush(all bool) {
	if all {
		if ev := h.parser.Flush(); ev != nil {
			h.event(ev)
		}
	}
	if len(h.rows) == 0 {
		return
	}
	rows := h.rows
	if !all {
		// keep a trailing failed statement without its error yet
		if last := rows[len(rows)-1]; last.ev.Failed && last.error == "" {
			rows = rows[:len(rows)-1]
		}
	}
	if len(rows) == 0 {
		return
	}
	h.rows = append([]*row(nil), h.rows[len(rows):]...)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := h.m.env.Store
	var runID any
	if id := st.ActiveRunID(ctx); id != 0 {
		runID = id
	}
	err := st.WriteBatch(ctx, func(b *store.Batch) error {
		for _, r := range rows {
			e := r.ev
			var params any
			if len(e.Params) > 0 {
				params = strings.Join(e.Params, "\n")
			}
			if _, err := b.Tx().ExecContext(ctx, `INSERT INTO fb_trace_event(ts, event, failed, att_id, tra_id,
				user_name, ip, process, duration_ms, reads, writes, fetches, marks, records, object, sql, plan,
				params, error, run_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.ts, r.kind, e.Failed, e.AttID, nullZero(e.TraID), e.User, e.IP(), e.Process, e.DurationMs,
				e.Reads, e.Writes, e.Fetches, e.Marks, e.Records, nullStr(e.Object), nullStr(e.SQL),
				nullStr(e.Plan), params, nullStr(firstNonEmpty(r.error, e.ErrorText)), runID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		h.m.env.Logger.Warn("store trace events", "err", err, "dropped", len(rows))
		return
	}
	for _, r := range rows {
		if r.kind == "statement" || r.kind == "procedure" {
			h.m.env.Bus.Publish(core.Event{Topic: "trace.slow_statement", TS: r.ts, Module: "fb-trace",
				Data: map[string]any{"duration_ms": r.ev.DurationMs, "att_id": r.ev.AttID, "ip": r.ev.IP(), "failed": r.ev.Failed}})
		}
	}
}

// writeMetrics stores the rates since the last call and resets the counters.
func (h *handler) writeMetrics() {
	now := time.Now()
	sec := now.Sub(h.start).Seconds()
	if sec < 1 {
		return
	}
	ts := h.m.env.Clock.Now().UnixMilli()
	p := func(name, unit string, v float64) store.Point {
		return store.Point{Module: "fb-trace", Name: name, Unit: unit, TS: ts, Value: v}
	}
	pts := []store.Point{
		p("fbtrace.slow_statements_s", "/s", float64(h.slow)/sec),
		p("fbtrace.commits_s", "/s", float64(h.commits)/sec),
		p("fbtrace.rollbacks_s", "/s", float64(h.rollbacks)/sec),
		p("fbtrace.max_commit_ms", "ms", float64(h.maxCommit)),
		p("fbtrace.attaches_s", "/s", float64(h.attaches)/sec),
		p("fbtrace.detaches_s", "/s", float64(h.detaches)/sec),
		p("fbtrace.errors_s", "/s", float64(h.errors)/sec),
		p("fbtrace.lock_conflicts", "", float64(h.lockConfl)),
	}
	h.slow, h.commits, h.rollbacks, h.attaches, h.detaches, h.errors, h.lockConfl, h.maxCommit = 0, 0, 0, 0, 0, 0, 0, 0
	h.start = now
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := h.m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		for _, pt := range pts {
			if err := b.Point(pt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		h.m.env.Logger.Warn("store trace metrics", "err", err)
	}
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullZero(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
