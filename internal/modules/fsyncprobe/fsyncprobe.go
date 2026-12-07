// Package fsyncprobe measures how long a small synchronous write takes on
// the database's own storage (SPEC §5.2 fsync-probe): every interval it does
// count × (pwrite 8 KiB + fdatasync) on <dir>/.fbmon-fsync. This is the
// commit path Firebird waits on, so it shows slow-flush disks (SMR, full
// caches) directly.
package fsyncprobe

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/store"
)

const (
	blockSize = 8 << 10 // 8 KiB, like a database page write
	fileName  = ".fbmon-fsync"
)

// Module is the fsync-probe module.
type Module struct {
	dir         string
	count       int
	thresholdMs float64
	env         core.ModuleEnv

	// needMount: in a container, the probe dir must be a mount of its own.
	needMount bool

	f   *os.File
	buf []byte
	seq uint64

	afterSync func() // test hook, called after each fsync
}

// New returns the module for the probe dir and count in cfg; single fsyncs
// over incidents.thresholds.fsync_ms are recorded as events.
func New(cfg *core.Config) *Module {
	mc, _ := cfg.Module("fsync-probe")
	count := mc.Int("count", 5)
	if count < 1 {
		count = 1
	}
	return &Module{
		dir:         mc.String("dir", "/probe"),
		count:       count,
		thresholdMs: float64(cfg.Incidents.Thresholds.FsyncMs),
		needMount:   inContainer(),
	}
}

func (*Module) Name() string  { return "fsync-probe" }
func (*Module) Group() string { return "storage" }

func (m *Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title: "fsync probe",
		Description: fmt.Sprintf("Times %d × (8 KiB write + fdatasync) per interval in %s, on the same storage as the database.",
			m.count, m.dir),
		Metrics: []core.MetricInfo{
			{Name: "fsync.min_ms", Unit: "ms"}, {Name: "fsync.avg_ms", Unit: "ms"},
			{Name: "fsync.p95_ms", Unit: "ms"}, {Name: "fsync.max_ms", Unit: "ms"},
		},
		EventTables: []store.EventTable{{
			ID: "fsync-slow", Title: "Slow fsync", Table: "fsync_slow", TSCol: "ts",
			Columns: []store.EventColumn{
				{Name: "ts", Title: "Time", Type: "time"},
				{Name: "latency_ms", Title: "Latency (ms)", Type: "number"},
				{Name: "threshold_ms", Title: "Threshold (ms)", Type: "number"},
				{Name: "run_id", Title: "Run", Type: "number"},
			},
		}},
		DefaultLight:    30 * time.Second,
		DefaultDetailed: 5 * time.Second,
	}
}

func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE fsync_slow (ts INTEGER NOT NULL, latency_ms REAL NOT NULL,
			threshold_ms REAL, run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX fsync_slow_ts ON fsync_slow(ts)`,
	}
}

func (m *Module) Check(context.Context) core.PrereqResult {
	fi, err := os.Stat(m.dir)
	if err != nil || !fi.IsDir() {
		return core.Unavailable(fmt.Sprintf("probe dir %s is not mounted (mount the database's dataset there, read-write)", m.dir))
	}
	if m.needMount && !isMountPoint(m.dir) {
		return core.Unavailable(fmt.Sprintf("probe dir %s is not a mount: writes would hit the container's own layer, not the database's disk", m.dir))
	}
	f, err := os.OpenFile(filepath.Join(m.dir, fileName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return core.Unavailable(fmt.Sprintf("probe dir %s is not writable: %v", m.dir, err))
	}
	f.Close()
	return core.Available()
}

func (m *Module) Start(_ context.Context, env core.ModuleEnv) error {
	m.env = env
	f, err := os.OpenFile(filepath.Join(m.dir, fileName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	m.f = f
	// Random data: ZFS (and other compressing file systems) would turn
	// zeros into holes and never write them.
	m.buf = make([]byte, blockSize)
	if _, err := rand.Read(m.buf); err != nil {
		f.Close()
		return err
	}
	return nil
}

func (m *Module) Stop(context.Context) error {
	if m.f == nil {
		return nil
	}
	name := m.f.Name()
	err := m.f.Close()
	m.f = nil
	_ = os.Remove(name)
	return err
}

func (*Module) Rules() []core.Rule { return nil }
func (*Module) ReportSection(context.Context, core.TimeRange) (core.Section, error) {
	return core.Section{}, nil
}

func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	if m.f == nil {
		return fmt.Errorf("probe file not open")
	}
	start := m.env.Clock.Now()
	lat := make([]float64, 0, m.count)
	var slow []float64
	for i := 0; i < m.count; i++ {
		if err := ctx.Err(); err != nil {
			break // over budget: keep what was measured
		}
		m.seq++
		binary.LittleEndian.PutUint64(m.buf, m.seq) // never the same block twice
		t0 := time.Now()
		if _, err := m.f.WriteAt(m.buf, int64(i)*blockSize); err != nil {
			return fmt.Errorf("probe write: %w", err)
		}
		if err := fdatasync(m.f); err != nil {
			return fmt.Errorf("probe fdatasync: %w", err)
		}
		ms := float64(time.Since(t0).Microseconds()) / 1000
		if m.afterSync != nil {
			m.afterSync()
		}
		lat = append(lat, ms)
		if m.thresholdMs > 0 && ms > m.thresholdMs {
			slow = append(slow, ms)
		}
	}
	if len(lat) == 0 {
		return ctx.Err()
	}
	overBudget := ctx.Err() != nil
	// A slow fsync is what this probe is for: when it overran the cycle's
	// budget, its result must still be stored, so the write gets its own
	// context instead of the (possibly expired) collect context.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	ctx = wctx

	st := summarize(lat)
	ts := start.UnixMilli()
	var runID any
	if len(slow) > 0 {
		if id := m.env.Store.ActiveRunID(ctx); id != 0 {
			runID = id
		}
	}
	err := m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		for _, p := range []struct {
			n string
			v float64
		}{{"fsync.min_ms", st.min}, {"fsync.avg_ms", st.avg}, {"fsync.p95_ms", st.p95}, {"fsync.max_ms", st.max}} {
			if err := b.Point(store.Point{Module: "fsync-probe", Name: p.n, Unit: "ms", TS: ts, Value: p.v}); err != nil {
				return err
			}
		}
		for _, ms := range slow {
			if _, err := b.Tx().ExecContext(ctx,
				"INSERT INTO fsync_slow(ts, latency_ms, threshold_ms, run_id) VALUES (?, ?, ?, ?)",
				ts, ms, m.thresholdMs, runID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, ms := range slow {
		m.env.Bus.Publish(core.Event{Topic: "probe.fsync_slow", TS: ts, Module: "fsync-probe",
			Data: map[string]any{"latency_ms": ms, "threshold_ms": m.thresholdMs}})
	}
	if overBudget {
		return fmt.Errorf("only %d of %d fsyncs fit in the interval (max %.0f ms)", len(lat), m.count, st.max)
	}
	return nil
}

type summary struct{ min, avg, p95, max float64 }

// summarize returns min, average, 95th percentile (nearest rank) and max.
func summarize(v []float64) summary {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	var sum float64
	for _, x := range s {
		sum += x
	}
	rank := int(0.95*float64(len(s))+0.999999) - 1 // ceil(0.95 n) - 1
	if rank < 0 {
		rank = 0
	}
	return summary{min: s[0], avg: sum / float64(len(s)), p95: s[rank], max: s[len(s)-1]}
}

// inContainer reports whether fbmon runs in a container.
func inContainer() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

// isMountPoint reports whether dir is a mount point, by /proc/self/mountinfo.
func isMountPoint(dir string) bool {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return true // cannot tell: do not block the module
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) > 4 && unescapeMount(fields[4]) == abs {
			return true
		}
	}
	return false
}

// unescapeMount decodes the octal escapes (\040 for space) of mountinfo paths.
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			var v int
			if _, err := fmt.Sscanf(s[i+1:i+4], "%o", &v); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
