// Package cgroup measures Docker containers through their cgroup v2 files
// (SPEC §5.1): CPU use and throttling, memory, PSI and I/O per container.
// Container names come from the Docker API; the files from the host's
// /sys/fs/cgroup (host.sys, default /host/sys).
package cgroup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/docker"
	"fbmon/internal/store"
)

// refreshEvery is how often the container list is read from Docker.
const refreshEvery = 30 * time.Second

// maxContainers bounds the containers watched when none are configured.
const maxContainers = 50

var resources = []string{"cpu", "io", "memory"}

// Module is the cgroup module.
type Module struct {
	sys, proc string
	names     []string // configured container names; empty = all running
	dk        *docker.Client

	env       core.ModuleEnv
	conts     []container
	refreshed time.Time
	prev      map[string]sample // by container id
	prevAt    time.Time
}

type container struct {
	id, name, dir string
}

// New returns the cgroup module. dk is nil without docker.socket.
func New(cfg *core.Config, dk *docker.Client) *Module {
	mc, _ := cfg.Module("cgroup")
	return &Module{sys: cfg.Host.Sys, proc: cfg.Host.Proc, names: mc.Strings("containers"), dk: dk}
}

func (*Module) Name() string  { return "cgroup" }
func (*Module) Group() string { return "host" }

func (*Module) Describe() core.ModuleInfo {
	const lbl = "label container"
	return core.ModuleInfo{
		Title: "Containers (cgroup)",
		Description: "Per Docker container from cgroup v2: CPU use and throttling, memory, " +
			"cpu/io/memory pressure and I/O. All running containers, or modules.cgroup.containers.",
		Metrics: []core.MetricInfo{
			{Name: "cg.cpu_pct", Unit: "%", Description: lbl + "; 100 % = one CPU"},
			{Name: "cg.throttled_pct", Unit: "%", Description: lbl + "; share of the interval the CPU limit throttled it"},
			{Name: "cg.mem_mb", Unit: "MiB", Description: lbl},
			{Name: "cg.mem_limit_pct", Unit: "%", Description: lbl + "; only with a memory limit"},
			{Name: "cg.oom_kills", Description: lbl + "; OOM kills in the interval (only when > 0)"},
			{Name: "cg.psi_some_pct", Unit: "%", Description: lbl + ", resource=cpu|io|memory"},
			{Name: "cg.psi_full_pct", Unit: "%", Description: lbl + ", resource=cpu|io|memory"},
			{Name: "cg.io_r_s", Unit: "/s", Description: lbl}, {Name: "cg.io_w_s", Unit: "/s", Description: lbl},
			{Name: "cg.io_rkb_s", Unit: "kB/s", Description: lbl}, {Name: "cg.io_wkb_s", Unit: "kB/s", Description: lbl},
		},
		DefaultLight:    60 * time.Second,
		DefaultDetailed: 5 * time.Second,
	}
}

func (*Module) Migrations() []string { return nil }

func (m *Module) root() string { return filepath.Join(m.sys, "fs", "cgroup") }

func (m *Module) Check(ctx context.Context) core.PrereqResult {
	if _, err := os.Stat(filepath.Join(m.root(), "cgroup.controllers")); err != nil {
		return core.Unavailable(fmt.Sprintf("no cgroup v2 at %s: mount the host's /sys there (%v)", m.root(), err))
	}
	if m.dk == nil {
		return core.Unavailable("needs docker.socket to find the containers")
	}
	if err := m.dk.Ping(ctx); err != nil {
		return core.Unavailable(fmt.Sprintf("docker: %v", err))
	}
	return core.Available()
}

func (m *Module) Start(_ context.Context, env core.ModuleEnv) error {
	m.env = env
	m.conts, m.refreshed, m.prev = nil, time.Time{}, nil
	return nil
}

func (*Module) Stop(context.Context) error { return nil }

func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	now := m.env.Clock.Now()
	if m.conts == nil || now.Sub(m.refreshed) >= refreshEvery {
		if err := m.refresh(ctx); err != nil {
			return err
		}
		m.refreshed = now
	}
	cur := make(map[string]sample, len(m.conts))
	for _, c := range m.conts {
		s, err := readSample(c.dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				m.refreshed = time.Time{} // gone: read the list again next time
				continue
			}
			m.env.Logger.Info("cgroup read failed", "container", c.name, "err", err)
			continue
		}
		cur[c.id] = s
	}
	ts := now.UnixMilli()
	var pts []store.Point
	wallUs := float64(now.Sub(m.prevAt).Microseconds())
	for _, c := range m.conts {
		s, ok := cur[c.id]
		if !ok {
			continue
		}
		lbl := map[string]string{"container": c.name}
		add := func(name, unit string, v float64, extra ...string) {
			l := lbl
			if len(extra) == 2 {
				l = map[string]string{"container": c.name, extra[0]: extra[1]}
			}
			pts = append(pts, store.Point{Module: "cgroup", Name: name, Unit: unit, Labels: l, TS: ts, Value: v})
		}
		add("cg.mem_mb", "MiB", float64(s.memCurrent)/(1<<20))
		if s.memMax > 0 {
			add("cg.mem_limit_pct", "%", 100*float64(s.memCurrent)/float64(s.memMax))
		}
		p, ok := m.prev[c.id]
		if !ok || wallUs <= 0 {
			continue
		}
		sec := wallUs / 1e6
		add("cg.cpu_pct", "%", 100*delta(s.cpuUsageUs, p.cpuUsageUs)/wallUs)
		add("cg.throttled_pct", "%", clamp(100*delta(s.throttledUs, p.throttledUs)/wallUs))
		if d := delta(s.oomKills, p.oomKills); d > 0 {
			add("cg.oom_kills", "", d)
		}
		for _, r := range resources {
			if cp, ok := s.psi[r]; ok {
				pp := p.psi[r]
				add("cg.psi_some_pct", "%", clamp(100*delta(cp.some, pp.some)/wallUs), "resource", r)
				add("cg.psi_full_pct", "%", clamp(100*delta(cp.full, pp.full)/wallUs), "resource", r)
			}
		}
		add("cg.io_r_s", "/s", delta(s.io.rios, p.io.rios)/sec)
		add("cg.io_w_s", "/s", delta(s.io.wios, p.io.wios)/sec)
		add("cg.io_rkb_s", "kB/s", delta(s.io.rbytes, p.io.rbytes)/1024/sec)
		add("cg.io_wkb_s", "kB/s", delta(s.io.wbytes, p.io.wbytes)/1024/sec)
	}
	m.prev, m.prevAt = cur, now
	if len(pts) == 0 {
		return nil
	}
	return m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		for _, p := range pts {
			if err := b.Point(p); err != nil {
				return err
			}
		}
		return nil
	})
}

// refresh reads the running containers and finds their cgroup directories.
func (m *Module) refresh(ctx context.Context) error {
	list, err := m.dk.List(ctx)
	if err != nil {
		return fmt.Errorf("docker list: %w", err)
	}
	want := map[string]bool{}
	for _, n := range m.names {
		want[n] = true
	}
	var out []container
	for _, c := range list {
		if !c.Running || (len(want) > 0 && !want[c.Name]) {
			continue
		}
		if len(want) == 0 && len(out) >= maxContainers {
			break
		}
		dir := m.findDir(ctx, c.ID)
		if dir == "" {
			m.env.Logger.Debug("no cgroup directory found", "container", c.Name)
			continue
		}
		out = append(out, container{id: c.ID, name: c.Name, dir: dir})
	}
	m.conts = out
	return nil
}

// findDir returns the cgroup directory of a container: the systemd driver's
// system.slice/docker-<id>.scope, the cgroupfs driver's docker/<id>, else
// the path in /proc/<pid>/cgroup of its init process.
func (m *Module) findDir(ctx context.Context, id string) string {
	for _, d := range []string{
		filepath.Join(m.root(), "system.slice", "docker-"+id+".scope"),
		filepath.Join(m.root(), "docker", id),
	} {
		if _, err := os.Stat(filepath.Join(d, "cpu.stat")); err == nil {
			return d
		}
	}
	ct, err := m.dk.Inspect(ctx, id)
	if err != nil || ct.PID == 0 {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(m.proc, strconv.Itoa(ct.PID), "cgroup"))
	if err != nil {
		return ""
	}
	if p := CgroupPath(string(b)); p != "" {
		d := filepath.Join(m.root(), p)
		if _, err := os.Stat(filepath.Join(d, "cpu.stat")); err == nil {
			return d
		}
	}
	return ""
}

// CgroupPath returns the cgroup v2 path ("0::/path") of a /proc/<pid>/cgroup.
func CgroupPath(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok {
			return strings.TrimSpace(p)
		}
	}
	return ""
}

// ---- files --------------------------------------------------------------------

type psiTotals struct{ some, full uint64 }

type ioTotals struct{ rbytes, wbytes, rios, wios uint64 }

type sample struct {
	cpuUsageUs, throttledUs uint64
	memCurrent, memMax      uint64 // memMax 0 = no limit
	oomKills                uint64
	psi                     map[string]psiTotals
	io                      ioTotals
}

func readSample(dir string) (sample, error) {
	var s sample
	kv, err := readKV(filepath.Join(dir, "cpu.stat"))
	if err != nil {
		return s, err
	}
	s.cpuUsageUs, s.throttledUs = kv["usage_usec"], kv["throttled_usec"]
	if s.memCurrent, err = readUint(filepath.Join(dir, "memory.current")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return s, err
	}
	if b, err := os.ReadFile(filepath.Join(dir, "memory.max")); err == nil {
		if v := strings.TrimSpace(string(b)); v != "max" {
			s.memMax, _ = strconv.ParseUint(v, 10, 64)
		}
	}
	if ev, err := readKV(filepath.Join(dir, "memory.events")); err == nil {
		s.oomKills = ev["oom_kill"]
	}
	s.psi = map[string]psiTotals{}
	for _, r := range resources {
		if b, err := os.ReadFile(filepath.Join(dir, r+".pressure")); err == nil {
			s.psi[r] = ParsePSITotals(string(b))
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "io.stat")); err == nil {
		s.io = ParseIOStat(string(b))
	}
	return s, nil
}

// ParsePSITotals returns the some and full totals (µs) of a pressure file.
func ParsePSITotals(s string) psiTotals {
	var t psiTotals
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		for _, kv := range f[1:] {
			if v, ok := strings.CutPrefix(kv, "total="); ok {
				n, _ := strconv.ParseUint(v, 10, 64)
				switch f[0] {
				case "some":
					t.some = n
				case "full":
					t.full = n
				}
			}
		}
	}
	return t
}

// ParseIOStat sums io.stat over all devices.
func ParseIOStat(s string) ioTotals {
	var t ioTotals
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		for _, kv := range f[min(1, len(f)):] {
			k, v, _ := strings.Cut(kv, "=")
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				continue
			}
			switch k {
			case "rbytes":
				t.rbytes += n
			case "wbytes":
				t.wbytes += n
			case "rios":
				t.rios += n
			case "wios":
				t.wios += n
			}
		}
	}
	return t
}

func readKV(path string) (map[string]uint64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]uint64{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), " ")
		if !ok {
			continue
		}
		if n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64); err == nil {
			out[k] = n
		}
	}
	return out, sc.Err()
}

func readUint(path string) (uint64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
}

func delta(a, b uint64) float64 {
	if a < b {
		return 0 // counter reset (container restarted)
	}
	return float64(a - b)
}

func clamp(v float64) float64 { return max(0, min(100, v)) }
