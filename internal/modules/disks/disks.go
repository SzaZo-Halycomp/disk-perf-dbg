// Package disks computes per-device I/O statistics like `iostat -x` (SPEC
// §5.2 disks) from deltas of <proc>/diskstats, including flushes (kernel
// 5.5+), and records model/rotational/size from <sys>/block. Whole disks
// (sd*, nvme*) are read only when watched (ADR 005) and are labelled by
// their name (label disk), which follows the disk when its sdX changes;
// other devices that match include (zvols, md, dm) keep label dev.
package disks

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/hostdisk"
	"fbmon/internal/store"
)

const sectorBytes = 512 // diskstats always counts 512-byte sectors

// Module is the disks module.
type Module struct {
	proc, sys string
	devDir    string
	watch     *core.DiskWatch
	include   *regexp.Regexp
	includeRE string
	env       core.ModuleEnv

	prev    map[string]counters   // by key: "id:"+disk ID for a watched disk, else the device name
	prevAt  time.Time
	info    map[string]deviceInfo // by key; last recorded, to write disk_info only on change
	scanErr string
}

// New returns the disks module for the paths and filter in cfg.
func New(cfg *core.Config) *Module {
	mc, _ := cfg.Module("disks")
	return &Module{proc: cfg.Host.Proc, sys: cfg.Host.Sys, devDir: cfg.Disks.DevDir, watch: cfg.Watch,
		includeRE: mc.String("include", "^(sd|nvme|zd)")}
}

func (*Module) Name() string  { return "disks" }
func (*Module) Group() string { return "host" }

var eventTables = []store.EventTable{{
	ID: "disks", Title: "Disks", Table: "disk_info", TSCol: "ts", Retention: store.RetainForever,
	Columns: []store.EventColumn{
		{Name: "ts", Title: "Seen", Type: "time"},
		{Name: "name", Title: "Disk", Type: "text"},
		{Name: "dev", Title: "Device", Type: "text"},
		{Name: "disk_id", Title: "ID", Type: "text"},
		{Name: "model", Title: "Model", Type: "text"},
		{Name: "rotational", Title: "Rotational", Type: "number"},
		{Name: "size_gb", Title: "Size (GB)", Type: "number"},
		{Name: "run_id", Title: "Run", Type: "number"},
	},
}}

func (*Module) Describe() core.ModuleInfo {
	lbl := "label disk (watched disks, by name) or dev (zvols, md, dm)"
	return core.ModuleInfo{
		Title:       "Disks",
		Description: "Per-device r/s, w/s, kB/s, await, flushes (f/s, f_await), queue size and %util, as iostat -x computes them; " +
			"of the watched disks (Disks page) and of zvols.",
		Metrics: []core.MetricInfo{
			{Name: "disk.r_s", Unit: "/s", Description: lbl}, {Name: "disk.w_s", Unit: "/s", Description: lbl},
			{Name: "disk.rkb_s", Unit: "kB/s", Description: lbl}, {Name: "disk.wkb_s", Unit: "kB/s", Description: lbl},
			{Name: "disk.r_await_ms", Unit: "ms", Description: lbl + "; no point when the interval had no reads"},
			{Name: "disk.w_await_ms", Unit: "ms", Description: lbl + "; no point when the interval had no writes"},
			{Name: "disk.f_s", Unit: "/s", Description: lbl},
			{Name: "disk.f_await_ms", Unit: "ms", Description: lbl + "; no point when the interval had no flushes"},
			{Name: "disk.aqu_sz", Description: lbl}, {Name: "disk.util_pct", Unit: "%", Description: lbl},
		},
		EventTables:     eventTables,
		DefaultLight:    30 * time.Second,
		DefaultDetailed: 2 * time.Second,
	}
}

func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE disk_info (ts INTEGER NOT NULL, dev TEXT NOT NULL, model TEXT,
			rotational INTEGER, size_gb REAL, run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX disk_info_ts ON disk_info(ts)`,
		`ALTER TABLE disk_info ADD COLUMN disk_id TEXT`,
		`ALTER TABLE disk_info ADD COLUMN name TEXT`,
	}
}

func (m *Module) Check(context.Context) core.PrereqResult {
	re, err := regexp.Compile(m.includeRE)
	if err != nil {
		return core.Unavailable(fmt.Sprintf("modules.disks.include %q: %v", m.includeRE, err))
	}
	m.include = re
	path := filepath.Join(m.proc, "diskstats")
	if _, err := os.ReadFile(path); err != nil {
		return core.Unavailable(fmt.Sprintf("cannot read %s: mount the host's /proc there (%v)", path, err))
	}
	return core.Available()
}

func (m *Module) Start(_ context.Context, env core.ModuleEnv) error {
	m.env = env
	m.prev = nil
	m.info = make(map[string]deviceInfo)
	if _, err := os.Stat(filepath.Join(m.sys, "block")); err != nil {
		env.Logger.Warn("no /sys/block: device names are guessed and there is no model/size info",
			"path", filepath.Join(m.sys, "block"))
	}
	return nil
}

func (*Module) Stop(context.Context) error { return nil }
func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	now := m.env.Clock.Now()
	all, err := readDiskstats(filepath.Join(m.proc, "diskstats"))
	if err != nil {
		return err
	}
	watching, err := hostdisk.Watching(m.watch, m.sys, hostdisk.DevDir(m.devDir))
	if err != nil && err.Error() != m.scanErr {
		m.env.Logger.Warn("cannot save the disk watch list", "err", err)
	}
	m.scanErr = ""
	if err != nil {
		m.scanErr = err.Error()
	}
	cur := make(map[string]counters)
	labels := map[string]map[string]string{}
	devs := map[string]string{} // key → device name now
	for name, c := range all {
		if hostdisk.DiskName.MatchString(name) {
			if w, ok := watching[name]; ok {
				key := "id:" + w.ID
				cur[key], devs[key] = c, name
				labels[key] = map[string]string{"disk": w.Name}
			}
			continue
		}
		if m.include.MatchString(name) && m.wholeDisk(name) {
			cur[name], devs[name] = c, name
			labels[name] = map[string]string{"dev": name}
		}
	}

	ts := now.UnixMilli()
	var pts []store.Point
	if m.prev != nil {
		dtMs := float64(now.Sub(m.prevAt).Microseconds()) / 1000
		for key, c := range cur {
			p, ok := m.prev[key]
			if !ok || dtMs <= 0 {
				continue
			}
			s, ok := compute(p, c, dtMs)
			if !ok {
				m.env.Logger.Info("diskstats counters went back (device reset or moved?), interval skipped", "dev", devs[key])
				continue
			}
			lbl := labels[key]
			add := func(n, unit string, v float64) {
				pts = append(pts, store.Point{Module: "disks", Name: n, Unit: unit, Labels: lbl, TS: ts, Value: v})
			}
			add("disk.r_s", "/s", s.rS)
			add("disk.w_s", "/s", s.wS)
			add("disk.rkb_s", "kB/s", s.rkBs)
			add("disk.wkb_s", "kB/s", s.wkBs)
			if s.rAwait >= 0 {
				add("disk.r_await_ms", "ms", s.rAwait)
			}
			if s.wAwait >= 0 {
				add("disk.w_await_ms", "ms", s.wAwait)
			}
			if c.hasFlush {
				add("disk.f_s", "/s", s.fS)
				if s.fAwait >= 0 {
					add("disk.f_await_ms", "ms", s.fAwait)
				}
			}
			add("disk.aqu_sz", "", s.aquSz)
			add("disk.util_pct", "%", s.util)
		}
	}
	m.prev, m.prevAt = cur, now

	changed := m.changedInfo(devs, watching)
	var runID any
	if len(changed) > 0 {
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
		for _, d := range changed {
			if _, err := b.Tx().ExecContext(ctx,
				"INSERT INTO disk_info(ts, dev, model, rotational, size_gb, run_id, disk_id, name) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
				ts, d.dev, d.model, d.rotational, d.sizeGB, runID, nullable(d.id), nullable(d.name)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, d := range changed {
		m.info[d.key] = d
	}
	return nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// wholeDisk keeps whole devices and drops partitions: with /sys/block, a
// device is whole when it is listed there; without, by its name.
func (m *Module) wholeDisk(name string) bool {
	if _, err := os.Stat(filepath.Join(m.sys, "block")); err == nil {
		_, err := os.Stat(filepath.Join(m.sys, "block", name))
		return err == nil
	}
	return wholeDiskName.MatchString(name)
}

var wholeDiskName = regexp.MustCompile(`^(sd[a-z]+|vd[a-z]+|xvd[a-z]+|nvme\d+n\d+|zd\d+|dm-\d+|md\d+)$`)

// ---- statistics --------------------------------------------------------------

// counters are the diskstats fields used, by position (Documentation/admin-guide/iostats.rst).
type counters struct {
	reads, readSectors, readMs    uint64 // fields 1, 3, 4
	writes, writeSectors, writeMs uint64 // fields 5, 7, 8
	ioMs, weightedMs              uint64 // fields 10, 11
	flushes, flushMs              uint64 // fields 15, 16 (kernel 5.5+)
	hasFlush                      bool
}

type stats struct {
	rS, wS, rkBs, wkBs     float64
	rAwait, wAwait, fAwait float64 // -1 when there was no such I/O
	fS, aquSz, util        float64
}

// compute derives iostat -x values from two samples dtMs apart. ok is false
// when a counter went backwards.
func compute(p, c counters, dtMs float64) (stats, bool) {
	var s stats
	d := func(a, b uint64) (float64, bool) {
		if a < b {
			return 0, false
		}
		return float64(a - b), true
	}
	var okAll = true
	get := func(a, b uint64) float64 {
		v, ok := d(a, b)
		okAll = okAll && ok
		return v
	}
	dr, drs, drm := get(c.reads, p.reads), get(c.readSectors, p.readSectors), get(c.readMs, p.readMs)
	dw, dws, dwm := get(c.writes, p.writes), get(c.writeSectors, p.writeSectors), get(c.writeMs, p.writeMs)
	dio, dweighted := get(c.ioMs, p.ioMs), get(c.weightedMs, p.weightedMs)
	var df, dfm float64
	if c.hasFlush && p.hasFlush {
		df, dfm = get(c.flushes, p.flushes), get(c.flushMs, p.flushMs)
	}
	if !okAll {
		return s, false
	}
	sec := dtMs / 1000
	s.rS, s.wS, s.fS = dr/sec, dw/sec, df/sec
	s.rkBs = drs * sectorBytes / 1024 / sec
	s.wkBs = dws * sectorBytes / 1024 / sec
	s.rAwait, s.wAwait, s.fAwait = await(drm, dr), await(dwm, dw), await(dfm, df)
	s.aquSz = dweighted / dtMs
	s.util = dio / dtMs * 100
	if s.util > 100 {
		s.util = 100
	}
	return s, true
}

func await(ms, n float64) float64 {
	if n == 0 {
		return -1
	}
	return ms / n
}

// readDiskstats parses <proc>/diskstats into counters by device name.
func readDiskstats(path string) (map[string]counters, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := make(map[string]counters)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fl := strings.Fields(sc.Text())
		if len(fl) < 14 {
			continue
		}
		v := make([]uint64, len(fl)-3)
		for i := range v {
			if v[i], err = strconv.ParseUint(fl[i+3], 10, 64); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", path, fl[2], err)
			}
		}
		c := counters{
			reads: v[0], readSectors: v[2], readMs: v[3],
			writes: v[4], writeSectors: v[6], writeMs: v[7],
			ioMs: v[9], weightedMs: v[10],
		}
		if len(v) >= 17 {
			c.flushes, c.flushMs, c.hasFlush = v[15], v[16], true
		}
		out[fl[2]] = c
	}
	return out, sc.Err()
}

// ---- device info -------------------------------------------------------------

type deviceInfo struct {
	key        string
	id, name   string // a watched disk's ID and name
	dev        string
	model      string
	rotational int
	sizeGB     float64
}

// changedInfo returns the info of devices that are new or changed (also a
// new sdX, or a new name) since last recorded.
func (m *Module) changedInfo(devs map[string]string, watching map[string]hostdisk.Watched) []deviceInfo {
	var out []deviceInfo
	for key, dev := range devs {
		d := m.readInfo(dev)
		d.key = key
		if w, ok := watching[dev]; ok && strings.HasPrefix(key, "id:") {
			d.id, d.name = w.ID, w.Name
			if w.Disk.Model != "" {
				d.model = w.Disk.Model
			}
		}
		if old, ok := m.info[key]; !ok || old != d {
			out = append(out, d)
		}
	}
	return out
}

func (m *Module) readInfo(name string) deviceInfo {
	d := deviceInfo{dev: name, rotational: -1}
	base := filepath.Join(m.sys, "block", name)
	if b, err := os.ReadFile(filepath.Join(base, "device", "model")); err == nil {
		d.model = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile(filepath.Join(base, "queue", "rotational")); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			d.rotational = v
		}
	}
	if b, err := os.ReadFile(filepath.Join(base, "size")); err == nil {
		if v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64); err == nil {
			d.sizeGB = float64(int64(v*sectorBytes/1e9*10+0.5)) / 10 // one decimal
		}
	}
	return d
}
