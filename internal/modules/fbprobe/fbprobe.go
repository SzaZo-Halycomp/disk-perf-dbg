// Package fbprobe runs a tiny synthetic workload in a separate probe
// database on the same server (SPEC §5.4 fb-probe): connect, SELECT 1, and
// INSERT + COMMIT of one row, each timed. The commit time is what a client
// waits for on every save; with forced writes on it follows the disk's
// flush latency. The monitored database is never touched.
package fbprobe

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/firebird"
	"fbmon/internal/store"
)

const cleanupEvery = 10 * time.Minute // delete rows older than an hour this often

// Module is the fb-probe module.
type Module struct {
	fb        *firebird.Client
	dbPath    string
	commitMs  float64
	connectMs float64
	env       core.ModuleEnv

	mu          sync.Mutex
	ready       bool // probe database exists and has its table
	lastCleanup time.Time
}

// New returns the module. The probe database is modules.fb-probe.db_path, or
// fbmon_probe.fdb next to the monitored database.
func New(cfg *core.Config, fb *firebird.Client) *Module {
	mc, _ := cfg.Module("fb-probe")
	path := mc.String("db_path", "")
	if path == "" && cfg.Firebird != nil && cfg.Firebird.Database != "" {
		path = firebird.SiblingPath(cfg.Firebird.Database, "fbmon_probe.fdb")
	}
	th := cfg.Incidents.Thresholds
	return &Module{fb: fb, dbPath: path, commitMs: float64(th.ProbeCommitMs), connectMs: float64(th.ProbeConnectMs)}
}

func (*Module) Name() string  { return "fb-probe" }
func (*Module) Group() string { return "firebird" }

func (m *Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title: "Firebird probe",
		Description: fmt.Sprintf("Times connect, SELECT 1 and INSERT + COMMIT in the probe database %s (created if missing; forced writes as the monitored database). Never touches the monitored database.",
			m.dbPath),
		Metrics: []core.MetricInfo{
			{Name: "fbprobe.connect_ms", Unit: "ms"}, {Name: "fbprobe.select_ms", Unit: "ms"},
			{Name: "fbprobe.insert_ms", Unit: "ms"},
			{Name: "fbprobe.commit_ms", Unit: "ms", Description: "commit latency: what every save waits for"},
		},
		EventTables: []store.EventTable{{
			ID: "fb-probe-slow", Title: "Slow probe", Table: "fb_probe_slow", TSCol: "ts",
			Columns: []store.EventColumn{
				{Name: "ts", Title: "Time", Type: "time"},
				{Name: "step", Title: "Step", Type: "text"},
				{Name: "ms", Title: "Took (ms)", Type: "number"},
				{Name: "threshold_ms", Title: "Threshold (ms)", Type: "number"},
				{Name: "error", Title: "Error", Type: "text"},
				{Name: "run_id", Title: "Run", Type: "number"},
			},
		}},
		DefaultLight:    30 * time.Second,
		DefaultDetailed: 5 * time.Second,
	}
}

func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE fb_probe_slow (ts INTEGER NOT NULL, step TEXT NOT NULL, ms REAL, threshold_ms REAL,
			error TEXT, run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX fb_probe_slow_ts ON fb_probe_slow(ts)`,
	}
}

func (m *Module) Check(context.Context) core.PrereqResult {
	if p := m.fb.Problem(); p != "" {
		return core.Unavailable(p)
	}
	if m.dbPath == "" {
		return core.Unavailable("modules.fb-probe.db_path not set")
	}
	// SPEC §10.1-2: the probe writes, so it must never point at the application database.
	if firebird.SamePath(m.dbPath, m.fb.Config().Database) {
		return core.Unavailable("modules.fb-probe.db_path is the monitored database: the probe needs its own database")
	}
	return core.Available()
}

func (m *Module) Start(_ context.Context, env core.ModuleEnv) error {
	m.env = env
	return nil
}

func (*Module) Stop(context.Context) error { return nil }
func (*Module) Rules() []core.Rule         { return nil }
func (*Module) ReportSection(context.Context, core.TimeRange) (core.Section, error) {
	return core.Section{}, nil
}

// result is one probe cycle; a step that was not reached stays negative.
type result struct {
	connectMs, selectMs, insertMs, commitMs float64
	failedStep                              string
	err                                     error
	timedOut                                bool // the failed step's value is its time so far
}

func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	// The probe gets its own time limit instead of the cycle's budget: a
	// commit slower than the interval is the finding, not a failure to hide.
	// The scheduler skips the cycles it overlaps. Stopping the module (a
	// cancel, not a deadline) still stops it.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.Canceled) {
			cancel()
		}
	})
	defer stop()

	if err := m.ensureDatabase(pctx); err != nil {
		return err
	}
	start := m.env.Clock.Now()
	r := m.probe(pctx)
	m.cleanup(pctx)

	wctx, wcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer wcancel()
	if err := m.store(wctx, start.UnixMilli(), r); err != nil {
		return err
	}
	if r.err != nil {
		return fmt.Errorf("probe %s: %w", r.failedStep, r.err)
	}
	return nil
}

// probeTimeout caps one probe cycle. A step still running then is recorded
// with the time it had taken so far (at least probeTimeout).
const probeTimeout = 30 * time.Second

// watchRepeat is how often a step still running past its threshold is
// published again, so an incident stays open while it hangs.
const watchRepeat = 5 * time.Second

// watch publishes probe.<step>_slow with open=true when the step started at
// since is still running after thresholdMs, and every watchRepeat after
// that, until the returned stop is called (more than once is fine).
func (m *Module) watch(step string, thresholdMs float64, since time.Time) func() {
	if thresholdMs <= 0 || m.env.Bus == nil {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTimer(time.Duration(thresholdMs * float64(time.Millisecond)))
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				m.env.Bus.Publish(core.Event{Topic: "probe." + step + "_slow", TS: since.UnixMilli(), Module: "fb-probe",
					Data: map[string]any{"ms": ms(time.Since(since)), "threshold_ms": thresholdMs, "open": true}})
				t.Reset(watchRepeat)
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done) }) }
}

// probe runs one cycle on a fresh attachment, so connect time is measured too.
func (m *Module) probe(ctx context.Context) result {
	r := result{connectMs: -1, selectMs: -1, insertMs: -1, commitMs: -1}
	var t0 time.Time
	// fail records the error; a step that timed out keeps its elapsed time
	// as a lower bound, since "slower than N ms" is the measurement.
	fail := func(step string, dst *float64, err error) result {
		r.failedStep, r.err = step, err
		if !t0.IsZero() && (errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil) {
			*dst = ms(time.Since(t0))
			r.timedOut = true
		}
		return r
	}
	db, err := m.fb.OpenOther(m.dbPath)
	if err != nil {
		return fail("connect", &r.connectMs, err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	t0 = time.Now()
	stopConnWatch := m.watch("connect", m.connectMs, t0) // connect + SELECT 1
	defer stopConnWatch()
	conn, err := db.Conn(ctx)
	if err != nil {
		return fail("connect", &r.connectMs, err)
	}
	defer conn.Close()
	r.connectMs = ms(time.Since(t0))

	t0 = time.Now()
	var one int
	if err := conn.QueryRowContext(ctx, "SELECT 1 FROM RDB$DATABASE").Scan(&one); err != nil {
		return fail("select", &r.selectMs, err)
	}
	r.selectMs = ms(time.Since(t0))
	stopConnWatch()

	t0 = time.Now()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fail("insert", &r.insertMs, err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO FBMON_PROBE (NOTE) VALUES ('probe')"); err != nil {
		_ = tx.Rollback()
		return fail("insert", &r.insertMs, err)
	}
	r.insertMs = ms(time.Since(t0))
	t0 = time.Now()
	stopCommitWatch := m.watch("commit", m.commitMs, t0)
	defer stopCommitWatch()
	if err := tx.Commit(); err != nil {
		return fail("commit", &r.commitMs, err)
	}
	r.commitMs = ms(time.Since(t0))
	return r
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func (m *Module) store(ctx context.Context, ts int64, r result) error {
	type slow struct {
		step    string
		ms, thr float64
		errText string
	}
	var slows []slow
	// SPEC §4.3: the trigger is connect + SELECT 1.
	if conn := r.connectMs + max(r.selectMs, 0); r.connectMs >= 0 && m.connectMs > 0 && conn > m.connectMs {
		slows = append(slows, slow{"connect", conn, m.connectMs, ""})
	}
	if r.commitMs >= 0 && m.commitMs > 0 && r.commitMs > m.commitMs {
		slows = append(slows, slow{"commit", r.commitMs, m.commitMs, ""})
	}
	if r.err != nil {
		v := -1.0
		if r.timedOut {
			v = map[string]float64{"connect": r.connectMs, "select": r.selectMs, "insert": r.insertMs, "commit": r.commitMs}[r.failedStep]
		}
		// A timed-out connect (or select) or commit already has its slow row above.
		last := ""
		if len(slows) > 0 {
			last = slows[len(slows)-1].step
		}
		if !(r.timedOut && (last == r.failedStep || (last == "connect" && r.failedStep == "select"))) {
			slows = append(slows, slow{r.failedStep, v, 0, r.err.Error()})
		} else {
			slows[len(slows)-1].errText = r.err.Error()
		}
	}
	var runID any
	if len(slows) > 0 {
		if id := m.env.Store.ActiveRunID(ctx); id != 0 {
			runID = id
		}
	}
	err := m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		for _, p := range []struct {
			name string
			v    float64
		}{{"fbprobe.connect_ms", r.connectMs}, {"fbprobe.select_ms", r.selectMs},
			{"fbprobe.insert_ms", r.insertMs}, {"fbprobe.commit_ms", r.commitMs}} {
			if p.v < 0 {
				continue // step not reached
			}
			if err := b.Point(store.Point{Module: "fb-probe", Name: p.name, Unit: "ms", TS: ts, Value: p.v}); err != nil {
				return err
			}
		}
		for _, s := range slows {
			var msVal any
			if s.ms >= 0 {
				msVal = s.ms
			}
			if _, err := b.Tx().ExecContext(ctx,
				"INSERT INTO fb_probe_slow(ts, step, ms, threshold_ms, error, run_id) VALUES (?, ?, ?, ?, ?, ?)",
				ts, s.step, msVal, s.thr, nullIfEmpty(s.errText), runID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, s := range slows {
		if s.ms < 0 || s.thr <= 0 {
			continue // failed at once (e.g. database down) or a step without a trigger
		}
		data := map[string]any{"ms": s.ms, "threshold_ms": s.thr}
		if s.errText != "" {
			data["error"] = s.errText
		}
		m.env.Bus.Publish(core.Event{Topic: "probe." + s.step + "_slow", TS: ts, Module: "fb-probe", Data: data})
	}
	return nil
}

// ensureDatabase creates the probe database and its table once, with forced
// writes set like the monitored database's.
func (m *Module) ensureDatabase(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ready {
		return nil
	}
	db, err := m.fb.OpenOther(m.dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	err = db.PingContext(ctx)
	if firebird.IsMissingDatabase(err) {
		if err := m.create(ctx); err != nil {
			return err
		}
		err = db.PingContext(ctx)
	}
	if err != nil {
		return fmt.Errorf("probe database %s: %w", m.dbPath, err)
	}
	if err := ensureTable(ctx, db); err != nil {
		return err
	}
	m.ready = true
	return nil
}

func (m *Module) create(ctx context.Context) error {
	// Forced writes of the monitored database, read-only (SPEC §10.1).
	var fw int
	err := m.fb.ReadOnly(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT MON$FORCED_WRITES FROM MON$DATABASE").Scan(&fw)
	})
	if err != nil {
		return fmt.Errorf("read forced writes of the monitored database: %w", err)
	}
	m.env.Logger.Info("creating the probe database", "path", m.dbPath, "forced_writes", fw == 1)
	if err := m.fb.CreateDatabase(ctx, m.dbPath); err != nil {
		return fmt.Errorf("create probe database %s (needs CREATE DATABASE rights): %w", m.dbPath, err)
	}
	if err := m.fb.SetForcedWrites(m.dbPath, fw == 1); err != nil {
		return fmt.Errorf("set forced writes of the probe database: %w", err)
	}
	return nil
}

func ensureTable(ctx context.Context, db *sql.DB) error {
	var n int
	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM RDB$RELATIONS WHERE RDB$RELATION_NAME = 'FBMON_PROBE'").Scan(&n); err != nil {
		return fmt.Errorf("probe table: %w", err)
	}
	if n > 0 {
		return nil
	}
	_, err := db.ExecContext(ctx, `CREATE TABLE FBMON_PROBE (
		ID BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
		TS TIMESTAMP DEFAULT CURRENT_TIMESTAMP NOT NULL,
		NOTE VARCHAR(40))`)
	if err != nil {
		return fmt.Errorf("create probe table: %w", err)
	}
	return nil
}

// cleanup deletes probe rows older than an hour, every cleanupEvery.
func (m *Module) cleanup(ctx context.Context) {
	if time.Since(m.lastCleanup) < cleanupEvery {
		return
	}
	m.lastCleanup = time.Now()
	db, err := m.fb.OpenOther(m.dbPath)
	if err != nil {
		return
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, "DELETE FROM FBMON_PROBE WHERE TS < DATEADD(-1 HOUR TO CURRENT_TIMESTAMP)")
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		m.env.Logger.Warn("probe cleanup failed", "err", err)
	}
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
