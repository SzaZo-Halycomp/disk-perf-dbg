// Package zfs watches OpenZFS through its kstats (SPEC §5.2): the ARC and,
// per pool, every transaction group (txg) with its open, quiesce, wait and
// sync times, and the pool state. Source: the host's /proc (host.proc,
// default /host/proc), spl/kstat/zfs.
package zfs

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/modules/fbheader"
	"fbmon/internal/store"

	"golang.org/x/sys/unix"
)

// Module is the zfs module.
type Module struct {
	proc   string
	slowMs float64 // a txg sync slower than this is logged (modules.zfs.slow_txg_ms)

	// rawNow returns CLOCK_MONOTONIC_RAW in ns: the clock of the txg birth
	// times (SPL gethrtime). Tests replace it.
	rawNow func() (uint64, error)

	env      core.ModuleEnv
	prevARC  arc
	prevAt   time.Time
	havePrev bool
	lastTxg  map[string]uint64 // pool → newest txg recorded
	state    map[string]string // pool → state last recorded
}

// New returns the zfs module.
func New(cfg *core.Config) *Module {
	mc, _ := cfg.Module("zfs")
	return &Module{proc: cfg.Host.Proc, slowMs: float64(mc.Int("slow_txg_ms", 2000)), rawNow: monotonicRaw}
}

func (*Module) Name() string  { return "zfs" }
func (*Module) Group() string { return "storage" }

var eventTables = []store.EventTable{{
	ID: "zfs-txg", Title: "ZFS txg", Table: "zfs_txg", TSCol: "ts",
	Columns: []store.EventColumn{
		{Name: "ts", Title: "Synced", Type: "time"},
		{Name: "pool", Title: "Pool", Type: "text"},
		{Name: "txg", Title: "txg", Type: "number"},
		{Name: "ndirty", Title: "Dirty bytes", Type: "number"},
		{Name: "nwritten", Title: "Written bytes", Type: "number"},
		{Name: "otime_ms", Title: "Open ms", Type: "number"},
		{Name: "qtime_ms", Title: "Quiesce ms", Type: "number"},
		{Name: "wtime_ms", Title: "Wait ms", Type: "number"},
		{Name: "stime_ms", Title: "Sync ms", Type: "number"},
		{Name: "run_id", Title: "Run", Type: "number"},
	},
}}

func (*Module) Describe() core.ModuleInfo {
	const lbl = "label pool"
	return core.ModuleInfo{
		Title: "ZFS",
		Description: "ARC size and hit ratio; per pool every transaction group (txg) with its open, quiesce, " +
			"wait and sync times and dirty data, and the pool state, from /proc/spl/kstat/zfs.",
		Metrics: []core.MetricInfo{
			{Name: "zfs.arc_size_mb", Unit: "MiB"}, {Name: "zfs.arc_target_mb", Unit: "MiB"},
			{Name: "zfs.arc_hit_pct", Unit: "%", Description: "ARC hits / (hits + misses) in the interval"},
			{Name: "zfs.txg_sync_max_ms", Unit: "ms", Description: lbl + "; longest sync of the txgs that finished in the interval"},
			{Name: "zfs.txg_dirty_max_mb", Unit: "MiB", Description: lbl + "; most dirty data of those txgs"},
			{Name: "zfs.txg_per_min", Unit: "/min", Description: lbl},
		},
		EventTables:     eventTables,
		DefaultLight:    30 * time.Second,
		DefaultDetailed: 5 * time.Second,
	}
}

func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE zfs_txg (ts INTEGER NOT NULL, pool TEXT NOT NULL, txg INTEGER, ndirty INTEGER, nwritten INTEGER,
			otime_ms REAL, qtime_ms REAL, wtime_ms REAL, stime_ms REAL, run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX zfs_txg_ts ON zfs_txg(ts)`,
		fbheader.ConfigChangeMigration,
	}
}

func (m *Module) kstat() string { return filepath.Join(m.proc, "spl", "kstat", "zfs") }

func (m *Module) Check(context.Context) core.PrereqResult {
	p := filepath.Join(m.kstat(), "arcstats")
	if _, err := os.ReadFile(p); err != nil {
		return core.Unavailable(fmt.Sprintf("no ZFS kstats at %s: the host has no ZFS, or mount its /proc there (%v)", p, err))
	}
	return core.Available()
}

func (m *Module) Start(_ context.Context, env core.ModuleEnv) error {
	m.env = env
	m.havePrev = false
	m.lastTxg = map[string]uint64{}
	m.state = map[string]string{}
	return nil
}

func (*Module) Stop(context.Context) error { return nil }

func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	now := m.env.Clock.Now()
	ts := now.UnixMilli()
	var pts []store.Point
	add := func(name, unit string, v float64, lbl map[string]string) {
		pts = append(pts, store.Point{Module: "zfs", Name: name, Unit: unit, Labels: lbl, TS: ts, Value: v})
	}
	a, err := readARC(filepath.Join(m.kstat(), "arcstats"))
	if err != nil {
		return err
	}
	add("zfs.arc_size_mb", "MiB", float64(a.size)/(1<<20), nil)
	add("zfs.arc_target_mb", "MiB", float64(a.c)/(1<<20), nil)
	if m.havePrev && a.hits >= m.prevARC.hits && a.misses >= m.prevARC.misses {
		if n := float64(a.hits - m.prevARC.hits + a.misses - m.prevARC.misses); n > 0 {
			add("zfs.arc_hit_pct", "%", 100*float64(a.hits-m.prevARC.hits)/n, nil)
		}
	}
	interval := now.Sub(m.prevAt)

	rawNs, err := m.rawNow()
	if err != nil {
		return err
	}
	type row struct {
		pool string
		t    Txg
		ts   int64
	}
	var rows []row
	type change struct{ pool, old, new string }
	var changes []change
	for _, pool := range m.pools() {
		dir := filepath.Join(m.kstat(), pool)
		if b, err := os.ReadFile(filepath.Join(dir, "state")); err == nil {
			st := strings.TrimSpace(string(b))
			if old, seen := m.state[pool]; !seen || old != st {
				changes = append(changes, change{pool, m.state[pool], st})
			}
		}
		txgs, err := ReadTxgs(filepath.Join(dir, "txgs"))
		if err != nil {
			m.env.Logger.Info("zfs txgs unreadable", "pool", pool, "err", err)
			continue
		}
		last, seen := m.lastTxg[pool]
		var newest uint64
		for _, t := range txgs {
			if t.State == "C" {
				newest = max(newest, t.Txg)
			}
		}
		if seen && newest > 0 && newest < last {
			// txg numbers only grow in a pool's life: this is a new pool
			// with the same name; start over with all of its txgs.
			m.env.Logger.Info("zfs pool txg numbers went back: pool recreated", "pool", pool, "was", last, "now", newest)
			last = 0
		}
		var syncMax, dirtyMax float64
		n := 0
		for _, t := range txgs {
			if t.State != "C" {
				continue
			}
			if !seen || t.Txg <= last {
				continue // the first read only sets the starting point
			}
			end := t.Birth + t.Otime + t.Qtime + t.Wtime + t.Stime
			wall := ts - int64(float64(rawNs-min(end, rawNs))/1e6)
			rows = append(rows, row{pool, t, wall})
			syncMax = max(syncMax, float64(t.Stime)/1e6)
			dirtyMax = max(dirtyMax, float64(t.Ndirty)/(1<<20))
			n++
			if ms := float64(t.Stime) / 1e6; ms > m.slowMs {
				m.env.Logger.Info("slow zfs txg sync", "pool", pool, "txg", t.Txg, "sync_ms", ms)
			}
		}
		if newest > 0 {
			m.lastTxg[pool] = newest
		}
		if !seen {
			continue
		}
		lbl := map[string]string{"pool": pool}
		if n > 0 {
			add("zfs.txg_sync_max_ms", "ms", syncMax, lbl)
			add("zfs.txg_dirty_max_mb", "MiB", dirtyMax, lbl)
		}
		if interval > 0 {
			add("zfs.txg_per_min", "/min", float64(n)/interval.Minutes(), lbl)
		}
	}
	m.prevARC, m.prevAt, m.havePrev = a, now, true

	var runID any
	if len(rows) > 0 || len(changes) > 0 {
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
		for _, r := range rows {
			t := r.t
			if _, err := b.Tx().ExecContext(ctx, `INSERT INTO zfs_txg(ts, pool, txg, ndirty, nwritten, otime_ms,
				qtime_ms, wtime_ms, stime_ms, run_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.ts, r.pool, t.Txg, t.Ndirty, t.Nwritten, ms(t.Otime), ms(t.Qtime), ms(t.Wtime), ms(t.Stime), runID); err != nil {
				return err
			}
		}
		for _, c := range changes {
			if _, err := b.Tx().ExecContext(ctx, `INSERT INTO config_change(ts, module, key, old, new, run_id)
				VALUES (?, 'zfs', ?, ?, ?, ?)`, ts, "zfs pool "+c.pool+" state", c.old, c.new, runID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, c := range changes {
		m.state[c.pool] = c.new
	}
	return nil
}

func ms(ns uint64) float64 { return float64(ns) / 1e6 }

// pools lists the pool directories (those with a txgs kstat).
func (m *Module) pools() []string {
	ents, err := os.ReadDir(m.kstat())
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(m.kstat(), e.Name(), "txgs")); err == nil {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// ---- parsers --------------------------------------------------------------------

type arc struct{ size, c, hits, misses uint64 }

func readARC(path string) (arc, error) {
	f, err := os.Open(path)
	if err != nil {
		return arc{}, err
	}
	defer f.Close()
	var a arc
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fl := strings.Fields(sc.Text())
		if len(fl) != 3 {
			continue
		}
		v, err := strconv.ParseUint(fl[2], 10, 64)
		if err != nil {
			continue
		}
		switch fl[0] {
		case "size":
			a.size = v
		case "c":
			a.c = v
		case "hits":
			a.hits = v
		case "misses":
			a.misses = v
		}
	}
	return a, sc.Err()
}

// Txg is one row of a pool's txgs kstat (times in ns).
type Txg struct {
	Txg, Birth                 uint64
	State                      string // O open, Q quiescing, W wait for sync, S syncing, C committed
	Ndirty, Nwritten           uint64
	Otime, Qtime, Wtime, Stime uint64
}

// ReadTxgs parses a txgs kstat: a header line, then one line per txg.
func ReadTxgs(path string) ([]Txg, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseTxgs(string(b))
}

// ParseTxgs parses the text of a txgs kstat. Columns are found by name.
func ParseTxgs(s string) ([]Txg, error) {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) == 0 {
		return nil, nil
	}
	col := map[string]int{}
	for i, h := range strings.Fields(lines[0]) {
		col[h] = i
	}
	for _, need := range []string{"txg", "birth", "state", "ndirty", "otime", "qtime", "wtime", "stime"} {
		if _, ok := col[need]; !ok {
			return nil, fmt.Errorf("txgs: no %q column in %q", need, lines[0])
		}
	}
	get := func(f []string, name string) uint64 {
		i, ok := col[name]
		if !ok || i >= len(f) {
			return 0
		}
		v, _ := strconv.ParseUint(f[i], 10, 64)
		return v
	}
	var out []Txg
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		if len(f) < len(col) {
			continue
		}
		out = append(out, Txg{Txg: get(f, "txg"), Birth: get(f, "birth"), State: f[col["state"]],
			Ndirty: get(f, "ndirty"), Nwritten: get(f, "nwritten"),
			Otime: get(f, "otime"), Qtime: get(f, "qtime"), Wtime: get(f, "wtime"), Stime: get(f, "stime")})
	}
	return out, nil
}

// monotonicRaw reads CLOCK_MONOTONIC_RAW, shared by the host and its
// containers. It is not adjusted by NTP, so it drifts from /proc/uptime
// (seconds after weeks of uptime).
func monotonicRaw() (uint64, error) {
	var t unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC_RAW, &t); err != nil {
		return 0, err
	}
	return uint64(t.Nano()), nil
}
