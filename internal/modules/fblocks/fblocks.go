// Package fblocks polls the Firebird lock table with
// `docker exec <container> fb_lock_print -d <db> -o` (SPEC §5.4 fb-locks):
// header counters as rates, the number of lock owners, and the owners
// waiting for a lock (pending requests).
package fblocks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/docker"
	"fbmon/internal/store"
)

// Module is the fb-locks module.
type Module struct {
	dk        *docker.Client
	container string
	database  string
	bin       string
	env       core.ModuleEnv

	prev     Header
	prevAt   time.Time
	havePrev bool
	pendingN int // consecutive samples with pending owners
}

// New returns the module. dk is nil when no docker socket is configured.
func New(cfg *core.Config, dk *docker.Client) *Module {
	m := &Module{dk: dk}
	if fb := cfg.Firebird; fb != nil {
		m.container, m.database, m.bin = fb.Container, fb.Database, fb.Bin
	}
	return m
}

func (*Module) Name() string  { return "fb-locks" }
func (*Module) Group() string { return "firebird" }

func (*Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title:       "Firebird lock table",
		Description: "fb_lock_print -o through docker exec: enqueues, converts, rejects, blocks, deadlocks and mutex acquires as rates; lock owners; owners waiting for a lock.",
		Metrics: []core.MetricInfo{
			{Name: "fblock.pending_owners", Description: "owners waiting for a lock"},
			{Name: "fblock.owners"},
			{Name: "fblock.enqs_s", Unit: "/s"}, {Name: "fblock.converts_s", Unit: "/s"},
			{Name: "fblock.rejects_s", Unit: "/s"}, {Name: "fblock.blocks_s", Unit: "/s"},
			{Name: "fblock.deadlocks_s", Unit: "/s"}, {Name: "fblock.deadlock_scans_s", Unit: "/s"},
			{Name: "fblock.acquires_s", Unit: "/s"}, {Name: "fblock.acquire_blocks_s", Unit: "/s"},
			{Name: "fblock.mutex_wait_pct", Unit: "%", Description: "acquire blocks / acquires over the interval"},
		},
		EventTables: []store.EventTable{{
			ID: "fb-lock-pending", Title: "Lock waits", Table: "fb_lock_pending", TSCol: "ts",
			Columns: []store.EventColumn{
				{Name: "ts", Title: "Time", Type: "time"},
				{Name: "owner_id", Title: "Owner", Type: "text"},
				{Name: "pending", Title: "Pending", Type: "number"},
				{Name: "requests", Title: "Requests", Type: "number"},
				{Name: "pid", Title: "PID", Type: "number"},
				{Name: "thread_id", Title: "Thread", Type: "number"},
				{Name: "flags", Title: "Flags", Type: "text"},
			},
		}, {
			ID: "fb-lock-dumps", Title: "Lock table dumps", Table: "fb_lock_dump", TSCol: "ts",
			Columns: []store.EventColumn{
				{Name: "ts", Title: "Time", Type: "time"},
				{Name: "incident_id", Title: "Incident", Type: "number"},
				{Name: "text", Title: "fb_lock_print -a", Type: "text"},
			},
		}},
		DefaultLight:    60 * time.Second,
		DefaultDetailed: 5 * time.Second,
	}
}

func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE fb_lock_pending (ts INTEGER NOT NULL, owner_id TEXT, owner_type INTEGER, pid INTEGER,
			thread_id INTEGER, flags TEXT, requests INTEGER, pending INTEGER, run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX fb_lock_pending_ts ON fb_lock_pending(ts)`,
		// Full dumps taken on incidents.
		`CREATE TABLE fb_lock_dump (ts INTEGER NOT NULL, incident_id INTEGER, text TEXT)`,
		`CREATE INDEX fb_lock_dump_ts ON fb_lock_dump(ts)`,
	}
}

// CheckContainer is the shared prerequisite of the docker exec modules.
func CheckContainer(ctx context.Context, dk *docker.Client, container string) core.PrereqResult {
	switch {
	case container == "":
		return core.Unavailable("firebird.container not set")
	case dk == nil:
		return core.Unavailable("docker.socket not set")
	}
	if _, err := os.Stat(dk.Socket()); err != nil {
		return core.Unavailable("no docker socket at " + dk.Socket() + " (mount /var/run/docker.sock)")
	}
	ct, err := dk.Inspect(ctx, container)
	if err != nil {
		if docker.IsNotFound(err) {
			return core.Unavailable("container " + container + " not found")
		}
		return core.Unavailable(err.Error())
	}
	if !ct.Running {
		return core.Unavailable("container " + container + " is not running")
	}
	return core.Available()
}

func (m *Module) Check(ctx context.Context) core.PrereqResult {
	if !strings.HasPrefix(m.database, "/") {
		return core.Unavailable("firebird.database must be the server-side file path (not an alias) for fb_lock_print")
	}
	return CheckContainer(ctx, m.dk, m.container)
}

func (m *Module) Start(_ context.Context, env core.ModuleEnv) error {
	m.env = env
	m.havePrev, m.pendingN = false, 0
	return nil
}

func (*Module) Stop(context.Context) error { return nil }
func (*Module) Rules() []core.Rule         { return nil }
func (*Module) ReportSection(context.Context, core.TimeRange) (core.Section, error) {
	return core.Section{}, nil
}

// Dump returns the full lock table (-a), for incidents.
func (m *Module) Dump(ctx context.Context) (string, error) {
	res, err := m.dk.Exec(ctx, m.container, []string{path.Join(m.bin, "fb_lock_print"), "-d", m.database, "-a"}, nil)
	if err != nil {
		return "", err
	}
	return string(res.Stdout), nil
}

func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	res, err := m.dk.Exec(ctx, m.container, []string{path.Join(m.bin, "fb_lock_print"), "-d", m.database, "-o"}, nil)
	if err != nil {
		return err
	}
	pr, ok := Parse(string(res.Stdout))
	if !ok {
		msg := strings.TrimSpace(string(res.Stderr) + " " + string(res.Stdout))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return fmt.Errorf("fb_lock_print exit %d: %s", res.ExitCode, msg)
	}
	now := m.env.Clock.Now()
	ts := now.UnixMilli()
	pending := pr.PendingOwners()

	pt := func(name, unit string, v float64) store.Point {
		return store.Point{Module: "fb-locks", Name: name, Unit: unit, TS: ts, Value: v}
	}
	pts := []store.Point{
		pt("fblock.pending_owners", "", float64(len(pending))),
		pt("fblock.owners", "", float64(pr.Header.Owners)),
	}
	if m.havePrev {
		pts = append(pts, Rates(m.prev, pr.Header, now.Sub(m.prevAt), ts)...)
	}
	m.prev, m.prevAt, m.havePrev = pr.Header, now, true

	var runID any
	if len(pending) > 0 {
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
		for _, o := range pending {
			if _, err := b.Tx().ExecContext(ctx, `INSERT INTO fb_lock_pending(ts, owner_id, owner_type, pid,
				thread_id, flags, requests, pending, run_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ts, o.ID, o.Type, o.PID, o.ThreadID, o.Flags, o.Requests, o.Pending, runID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(pending) > 0 {
		m.pendingN++
		m.env.Bus.Publish(core.Event{Topic: "locks.pending", TS: ts, Module: "fb-locks",
			Data: map[string]any{"owners": len(pending), "samples": m.pendingN}})
	} else {
		m.pendingN = 0
	}
	return nil
}

// Snapshot stores the full lock table (-a) for an incident (SPEC §4.3).
func (m *Module) Snapshot(ctx context.Context, incidentID int64) error {
	text, err := m.Dump(ctx)
	if err != nil {
		return err
	}
	_, err = m.env.Store.DB().ExecContext(ctx, "INSERT INTO fb_lock_dump(ts, incident_id, text) VALUES (?, ?, ?)",
		m.env.Clock.Now().UnixMilli(), incidentID, text)
	return err
}

// errReset is internal: the lock table was re-created between samples.
var errReset = errors.New("lock table re-created")

// Rates turns two header samples into per-second metrics. It returns nil when
// the lock table was re-created in between (the counters restart).
func Rates(prev, cur Header, dt time.Duration, ts int64) []store.Point {
	if delta(prev, cur) != nil || dt <= 0 {
		return nil
	}
	sec := dt.Seconds()
	r := func(name string, a, b int64) store.Point {
		return store.Point{Module: "fb-locks", Name: name, Unit: "/s", TS: ts, Value: float64(b-a) / sec}
	}
	pts := []store.Point{
		r("fblock.enqs_s", prev.Enqs, cur.Enqs), r("fblock.converts_s", prev.Converts, cur.Converts),
		r("fblock.rejects_s", prev.Rejects, cur.Rejects), r("fblock.blocks_s", prev.Blocks, cur.Blocks),
		r("fblock.deadlocks_s", prev.Deadlocks, cur.Deadlocks),
		r("fblock.deadlock_scans_s", prev.DeadlockScans, cur.DeadlockScans),
		r("fblock.acquires_s", prev.Acquires, cur.Acquires),
		r("fblock.acquire_blocks_s", prev.AcquireBlocks, cur.AcquireBlocks),
	}
	if da := cur.Acquires - prev.Acquires; da > 0 {
		pts = append(pts, store.Point{Module: "fb-locks", Name: "fblock.mutex_wait_pct", Unit: "%", TS: ts,
			Value: 100 * float64(cur.AcquireBlocks-prev.AcquireBlocks) / float64(da)})
	}
	return pts
}

func delta(prev, cur Header) error {
	if prev.Created != cur.Created || cur.Enqs < prev.Enqs || cur.Acquires < prev.Acquires ||
		cur.Converts < prev.Converts || cur.Rejects < prev.Rejects || cur.Blocks < prev.Blocks ||
		cur.Deadlocks < prev.Deadlocks || cur.DeadlockScans < prev.DeadlockScans || cur.AcquireBlocks < prev.AcquireBlocks {
		return errReset
	}
	return nil
}
