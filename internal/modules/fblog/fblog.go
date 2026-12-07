// Package fblog reads new firebird.log entries (SPEC §5.4 fb-log) and
// watches firebird.conf for changes (the config watcher, SPEC §5.4
// fb-header). It reads through a read-only bind mount when mount_path is
// set, else with `docker exec tail` / `cat firebird.conf` (SPEC §10.5).
package fblog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strconv"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/docker"
	"fbmon/internal/modules/fbheader"
	"fbmon/internal/modules/fblocks"
	"fbmon/internal/store"
)

// window is how much of the end of firebird.log one read looks at.
const window = 256 << 10

// Module is the fb-log module.
type Module struct {
	dk        *docker.Client
	container string
	logPath   string // in the container
	mountPath string // the same file through a bind mount in fbmon, optional
	confPath  string // firebird.conf in the container
	loc       *time.Location
	locErr    error
	env       core.ModuleEnv

	anchor []byte
	conf   map[string]string // last recorded firebird.conf settings
}

// New returns the module.
func New(cfg *core.Config, dk *docker.Client) *Module {
	mc, _ := cfg.Module("fb-log")
	m := &Module{dk: dk, logPath: mc.String("path", "/opt/firebird/firebird.log"), mountPath: mc.String("mount_path", "")}
	bin := "/opt/firebird/bin"
	if fb := cfg.Firebird; fb != nil {
		m.container = fb.Container
		if fb.Bin != "" {
			bin = fb.Bin
		}
	}
	m.confPath = mc.String("conf_path", path.Join(path.Dir(bin), "firebird.conf"))
	m.loc, m.locErr = time.LoadLocation(mc.String("timezone", "UTC"))
	return m
}

func (*Module) Name() string  { return "fb-log" }
func (*Module) Group() string { return "firebird" }

func (m *Module) Describe() core.ModuleInfo {
	src := "docker exec tail in " + m.container
	if m.mountPath != "" {
		src = "the bind mount " + m.mountPath
	}
	return core.ModuleInfo{
		Title:       "Firebird log",
		Description: fmt.Sprintf("New %s entries (read from %s) with a severity guess; firebird.conf changes recorded as config changes.", m.logPath, src),
		Metrics: []core.MetricInfo{
			{Name: "fblog.errors", Description: "error entries in the interval"},
			{Name: "fblog.entries", Description: "entries in the interval"},
		},
		EventTables: []store.EventTable{{
			ID: "fb-log", Title: "firebird.log", Table: "fb_log", TSCol: "ts",
			Columns: []store.EventColumn{
				{Name: "ts", Title: "Time", Type: "time"},
				{Name: "severity", Title: "Severity", Type: "text"},
				{Name: "host", Title: "Host", Type: "text"},
				{Name: "message", Title: "Message", Type: "text"},
			},
		}},
		DefaultLight:    60 * time.Second,
		DefaultDetailed: 10 * time.Second,
	}
}

func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE fb_log (ts INTEGER NOT NULL, host TEXT, severity TEXT, message TEXT,
			run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX fb_log_ts ON fb_log(ts)`,
		// Where the last read ended, so a restart neither repeats nor skips.
		`CREATE TABLE fb_log_cursor (id INTEGER PRIMARY KEY CHECK (id = 1), anchor BLOB)`,
		fbheader.ConfigChangeMigration,
	}
}

func (m *Module) Check(ctx context.Context) core.PrereqResult {
	if m.locErr != nil {
		return core.Unavailable("modules.fb-log.timezone: " + m.locErr.Error())
	}
	if m.mountPath != "" {
		if _, err := os.Stat(m.mountPath); err != nil {
			return core.Unavailable("modules.fb-log.mount_path: " + err.Error())
		}
		return core.Available()
	}
	return fblocks.CheckContainer(ctx, m.dk, m.container)
}

func (m *Module) Start(ctx context.Context, env core.ModuleEnv) error {
	m.env = env
	m.anchor = nil
	err := env.Store.DB().QueryRowContext(ctx, "SELECT anchor FROM fb_log_cursor WHERE id = 1").Scan(&m.anchor)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	m.conf, err = loadConf(ctx, env.Store)
	return err
}

func (*Module) Stop(context.Context) error { return nil }
func (*Module) Rules() []core.Rule         { return nil }
func (*Module) ReportSection(context.Context, core.TimeRange) (core.Section, error) {
	return core.Section{}, nil
}

// readTail returns the last window bytes of firebird.log.
func (m *Module) readTail(ctx context.Context) ([]byte, error) {
	if m.mountPath != "" {
		f, err := os.Open(m.mountPath)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if off := st.Size() - window; off > 0 {
			if _, err := f.Seek(off, io.SeekStart); err != nil {
				return nil, err
			}
		}
		return io.ReadAll(io.LimitReader(f, window))
	}
	res, err := m.dk.Exec(ctx, m.container, []string{"tail", "-c", strconv.Itoa(window), m.logPath}, nil)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("tail %s: exit %d: %s", m.logPath, res.ExitCode, res.Stderr)
	}
	return res.Stdout, nil
}

func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	chunk, err := m.readTail(ctx)
	if err != nil {
		return err
	}
	data, contiguous := NewData(chunk, m.anchor)
	if !contiguous {
		m.env.Logger.Warn("firebird.log was rotated or grew faster than one read; some lines may be missing")
	}
	entries := ParseLog(string(data), m.loc)
	newAnchor := Anchor(chunk)

	// firebird.conf through the container (the watcher needs docker access).
	changes, confErr := m.readConf(ctx)

	ts := m.env.Clock.Now().UnixMilli()
	errs := 0
	for _, e := range entries {
		if e.Severity == "error" {
			errs++
		}
	}
	var runID any
	if len(entries)+len(changes) > 0 {
		if id := m.env.Store.ActiveRunID(ctx); id != 0 {
			runID = id
		}
	}
	err = m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		for _, p := range []store.Point{
			{Module: "fb-log", Name: "fblog.entries", TS: ts, Value: float64(len(entries))},
			{Module: "fb-log", Name: "fblog.errors", TS: ts, Value: float64(errs)},
		} {
			if err := b.Point(p); err != nil {
				return err
			}
		}
		for _, e := range entries {
			if _, err := b.Tx().ExecContext(ctx, "INSERT INTO fb_log(ts, host, severity, message, run_id) VALUES (?, ?, ?, ?, ?)",
				e.TS.UnixMilli(), e.Host, e.Severity, e.Message, runID); err != nil {
				return err
			}
		}
		for _, c := range changes {
			if _, err := b.Tx().ExecContext(ctx,
				"INSERT INTO config_change(ts, module, key, old, new, run_id) VALUES (?, 'fb-log', ?, ?, ?, ?)",
				ts, c.key, nullIfEmpty(c.old), c.new, runID); err != nil {
				return err
			}
		}
		_, err := b.Tx().ExecContext(ctx,
			"INSERT INTO fb_log_cursor(id, anchor) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET anchor = excluded.anchor", newAnchor)
		return err
	})
	if err != nil {
		return err
	}
	m.anchor = newAnchor
	for _, c := range changes {
		m.conf[c.key] = c.new
		if c.old != "" {
			m.env.Bus.Publish(core.Event{Topic: "fb.config_change", TS: ts, Module: "fb-log",
				Data: map[string]any{"key": c.key, "old": c.old, "new": c.new}})
			m.env.Logger.Warn("firebird.conf changed", "key", c.key, "old", c.old, "new", c.new)
		}
	}
	for _, e := range entries {
		if e.Severity == "error" {
			m.env.Bus.Publish(core.Event{Topic: "fblog.error", TS: e.TS.UnixMilli(), Module: "fb-log",
				Data: map[string]any{"message": e.Message}})
		}
	}
	if confErr != nil {
		return fmt.Errorf("firebird.conf: %w", confErr)
	}
	return nil
}

type confChange struct{ key, old, new string }

const confPrefix = "firebird.conf:"

// readConf reads firebird.conf and returns the settings that changed since
// the last recorded values. A setting that was removed becomes "(default)".
func (m *Module) readConf(ctx context.Context) ([]confChange, error) {
	if m.dk == nil || m.container == "" {
		return nil, nil
	}
	res, err := m.dk.Exec(ctx, m.container, []string{"cat", m.confPath}, nil)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("cat %s: exit %d: %s", m.confPath, res.ExitCode, res.Stderr)
	}
	cur := map[string]string{}
	for k, v := range ConfSettings(string(res.Stdout)) {
		cur[confPrefix+k] = v
	}
	return diffConf(m.conf, cur), nil
}

func diffConf(prev, cur map[string]string) []confChange {
	var out []confChange
	for k, v := range cur {
		old, seen := prev[k]
		if !seen && len(prev) > 0 {
			old = "(default)" // added after the baseline: a change, not a first sighting
		}
		if !seen || old != v {
			out = append(out, confChange{key: k, old: old, new: v})
		}
	}
	for k, old := range prev {
		if _, still := cur[k]; !still && old != "(default)" {
			out = append(out, confChange{key: k, old: old, new: "(default)"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

func loadConf(ctx context.Context, st *store.Store) (map[string]string, error) {
	rows, err := st.DB().QueryContext(ctx, `SELECT key, new FROM config_change c
		WHERE module = 'fb-log' AND ts = (SELECT MAX(ts) FROM config_change WHERE module = 'fb-log' AND key = c.key)`)
	if err != nil {
		return nil, fmt.Errorf("load recorded firebird.conf: %w", err)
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
