// Package fbheader reads the database header values from MON$DATABASE
// (SPEC §5.4 fb-header): transaction markers, gap = Next − OAT, tps, size,
// and watches settings that matter for performance (forced writes, page
// size, sweep interval ...), recording each change in config_change.
package fbheader

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/firebird"
	"fbmon/internal/store"
)

// Module is the fb-header module.
type Module struct {
	fb  *firebird.Client
	env core.ModuleEnv

	prev     header
	prevOwn  uint64
	prevAt   time.Time
	havePrev bool
	settings map[string]string // last recorded value per watched key
}

func New(fb *firebird.Client) *Module { return &Module{fb: fb} }

func (*Module) Name() string  { return "fb-header" }
func (*Module) Group() string { return "firebird" }

// ConfigChangeTable is shared: fb-log (M4) adds firebird.conf changes to it.
var ConfigChangeTable = store.EventTable{
	ID: "config-changes", Title: "Config changes", Table: "config_change", TSCol: "ts",
	Columns: []store.EventColumn{
		{Name: "ts", Title: "Time", Type: "time"},
		{Name: "module", Title: "Module", Type: "text"},
		{Name: "key", Title: "Setting", Type: "text"},
		{Name: "old", Title: "Old", Type: "text"},
		{Name: "new", Title: "New", Type: "text"},
	},
}

// ConfigChangeMigration creates config_change; every module that writes to it
// runs it (IF NOT EXISTS).
const ConfigChangeMigration = `CREATE TABLE IF NOT EXISTS config_change (ts INTEGER NOT NULL,
	module TEXT NOT NULL, key TEXT NOT NULL, old TEXT, new TEXT, run_id INTEGER, incident_id INTEGER)`

func (*Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title:       "Firebird header",
		Description: "Transaction markers (OIT, OAT, OST, Next), gap = Next − OAT, tps, database size; records changes of forced writes, page size, sweep interval, page buffers, backup state, read-only, ODS.",
		Metrics: []core.MetricInfo{
			{Name: "fb.gap", Description: "Next − OAT: transactions the oldest active one holds back"},
			{Name: "fb.tps", Unit: "/s", Description: "new transactions per second, without fbmon's own"},
			{Name: "fb.next_tx"}, {Name: "fb.oat"}, {Name: "fb.oit"}, {Name: "fb.ost"},
			{Name: "fb.db_size_mb", Unit: "MiB"},
		},
		EventTables:     []store.EventTable{ConfigChangeTable},
		DefaultLight:    30 * time.Second,
		DefaultDetailed: 5 * time.Second,
	}
}

func (*Module) Migrations() []string {
	return []string{ConfigChangeMigration, `CREATE INDEX IF NOT EXISTS config_change_ts ON config_change(ts)`}
}

func (m *Module) Check(context.Context) core.PrereqResult {
	if p := m.fb.Problem(); p != "" {
		return core.Unavailable(p)
	}
	return core.Available()
}

func (m *Module) Start(ctx context.Context, env core.ModuleEnv) error {
	m.env = env
	m.havePrev = false
	settings, err := loadSettings(ctx, env.Store)
	if err != nil {
		return err
	}
	m.settings = settings
	return nil
}

func (*Module) Stop(context.Context) error { return nil }
func (*Module) Rules() []core.Rule         { return nil }
func (*Module) ReportSection(context.Context, core.TimeRange) (core.Section, error) {
	return core.Section{}, nil
}

// header is one MON$DATABASE row.
type header struct {
	pageSize, odsMajor, odsMinor        int64
	oit, oat, ost, next                 int64
	pageBuffers, sweepInterval          int64
	forcedWrites, readOnly, backupState int64
	pages                               int64
}

const headerQuery = `SELECT MON$PAGE_SIZE, MON$ODS_MAJOR, MON$ODS_MINOR,
	MON$OLDEST_TRANSACTION, MON$OLDEST_ACTIVE, MON$OLDEST_SNAPSHOT, MON$NEXT_TRANSACTION,
	MON$PAGE_BUFFERS, MON$SWEEP_INTERVAL, MON$FORCED_WRITES, MON$READ_ONLY, MON$BACKUP_STATE,
	MON$PAGES FROM MON$DATABASE`

func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	var h header
	err := m.fb.ReadOnly(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, headerQuery).Scan(&h.pageSize, &h.odsMajor, &h.odsMinor,
			&h.oit, &h.oat, &h.ost, &h.next, &h.pageBuffers, &h.sweepInterval,
			&h.forcedWrites, &h.readOnly, &h.backupState, &h.pages)
	})
	if err != nil {
		return err
	}
	now := m.env.Clock.Now()
	own := m.fb.OwnTransactions()
	ts := now.UnixMilli()

	pts := []store.Point{
		m.point("fb.gap", "", ts, float64(h.next-h.oat)),
		m.point("fb.next_tx", "", ts, float64(h.next)),
		m.point("fb.oat", "", ts, float64(h.oat)),
		m.point("fb.oit", "", ts, float64(h.oit)),
		m.point("fb.ost", "", ts, float64(h.ost)),
		m.point("fb.db_size_mb", "MiB", ts, float64(h.pages*h.pageSize)/(1<<20)),
	}
	if m.havePrev {
		if tps, ok := TPS(m.prev.next, h.next, m.prevOwn, own, now.Sub(m.prevAt)); ok {
			pts = append(pts, m.point("fb.tps", "/s", ts, tps))
		}
	}
	m.prev, m.prevOwn, m.prevAt, m.havePrev = h, own, now, true

	changes := m.diffSettings(h.settings())
	var runID any
	if len(changes) > 0 {
		if id := m.env.Store.ActiveRunID(ctx); id != 0 {
			runID = id
		}
	}
	err = m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		for _, p := range pts {
			if err := b.Point(p); err != nil {
				return err
			}
		}
		for _, c := range changes {
			if _, err := b.Tx().ExecContext(ctx,
				"INSERT INTO config_change(ts, module, key, old, new, run_id) VALUES (?, 'fb-header', ?, ?, ?, ?)",
				ts, c.key, nullIfEmpty(c.old), c.new, runID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, c := range changes {
		m.settings[c.key] = c.new
		if c.old != "" { // the first sighting is a baseline, not a change
			m.env.Bus.Publish(core.Event{Topic: "fb.config_change", TS: ts, Module: "fb-header",
				Data: map[string]any{"key": c.key, "old": c.old, "new": c.new}})
			m.env.Logger.Warn("Firebird setting changed", "key", c.key, "old", c.old, "new", c.new)
		}
	}
	return nil
}

func (m *Module) point(name, unit string, ts int64, v float64) store.Point {
	return store.Point{Module: "fb-header", Name: name, Unit: unit, TS: ts, Value: v}
}

// TPS is the rate of new transactions between two samples, without the ones
// fbmon started itself. ok is false when the counter went back (restore,
// server restart) or no time passed.
func TPS(prevNext, next int64, prevOwn, own uint64, dt time.Duration) (float64, bool) {
	if next < prevNext || dt <= 0 {
		return 0, false
	}
	n := float64(next-prevNext) - float64(own-prevOwn)
	if n < 0 {
		n = 0
	}
	return n / dt.Seconds(), true
}

// settings are the watched values as text.
func (h header) settings() map[string]string {
	onOff := func(v int64) string {
		if v == 1 {
			return "on"
		}
		return "off"
	}
	backup := map[int64]string{0: "normal", 1: "stalled", 2: "merge"}[h.backupState]
	if backup == "" {
		backup = strconv.FormatInt(h.backupState, 10)
	}
	return map[string]string{
		"forced_writes":  onOff(h.forcedWrites),
		"page_size":      strconv.FormatInt(h.pageSize, 10),
		"sweep_interval": strconv.FormatInt(h.sweepInterval, 10),
		"page_buffers":   strconv.FormatInt(h.pageBuffers, 10),
		"backup_state":   backup,
		"read_only":      onOff(h.readOnly),
		"ods":            fmt.Sprintf("%d.%d", h.odsMajor, h.odsMinor),
	}
}

type change struct{ key, old, new string }

func (m *Module) diffSettings(cur map[string]string) []change {
	var out []change
	for _, k := range []string{"forced_writes", "page_size", "sweep_interval", "page_buffers", "backup_state", "read_only", "ods"} {
		if old, seen := m.settings[k]; !seen || old != cur[k] {
			out = append(out, change{key: k, old: old, new: cur[k]})
		}
	}
	return out
}

// loadSettings returns the newest recorded value of each key, so a restart
// does not report every setting as new.
func loadSettings(ctx context.Context, st *store.Store) (map[string]string, error) {
	rows, err := st.DB().QueryContext(ctx, `SELECT key, new FROM config_change c
		WHERE module = 'fb-header' AND ts = (SELECT MAX(ts) FROM config_change
			WHERE module = 'fb-header' AND key = c.key)`)
	if err != nil {
		return nil, fmt.Errorf("load recorded settings: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k string
		var v sql.NullString
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v.String
	}
	return out, rows.Err()
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
