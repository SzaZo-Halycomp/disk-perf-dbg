// Package host measures CPU, load, memory/swap, PSI and network interface
// throughput (SPEC §5.1) from the host's /proc, mounted at host.proc
// (default /host/proc), and link speeds from host.sys.
package host

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/store"
)

// psiResources are the PSI files read from <proc>/pressure.
var psiResources = []string{"cpu", "io", "memory"}

// Module is the host module.
type Module struct {
	proc, sys string
	env       core.ModuleEnv

	prevCPU  cpuTimes
	prevPSI  map[string]psiTotals // by resource
	prevAt   time.Time
	havePrev bool
	psiOK    bool
	prevNIC  map[string]nicCounters
}

// New returns the host module reading the /proc configured in cfg.
func New(cfg *core.Config) *Module { return &Module{proc: cfg.Host.Proc, sys: cfg.Host.Sys} }

func (*Module) Name() string  { return "host" }
func (*Module) Group() string { return "host" }

func (*Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title:       "Host",
		Description: "CPU (user/system/iowait/steal), load, memory/swap and PSI pressure from /proc; " +
			"throughput of the physical network interfaces against their link speed (/sys).",
		Metrics: []core.MetricInfo{
			{Name: "cpu.user_pct", Unit: "%"}, {Name: "cpu.system_pct", Unit: "%"},
			{Name: "cpu.iowait_pct", Unit: "%"}, {Name: "cpu.steal_pct", Unit: "%"},
			{Name: "load.1"}, {Name: "load.5"}, {Name: "load.15"},
			{Name: "mem.used_pct", Unit: "%"}, {Name: "mem.available_mb", Unit: "MiB"},
			{Name: "swap.used_mb", Unit: "MiB"},
			{Name: "psi.some_avg10", Unit: "%", Description: "label resource=cpu|io|memory"},
			{Name: "psi.full_avg10", Unit: "%", Description: "label resource=cpu|io|memory"},
			{Name: "psi.some_pct", Unit: "%", Description: "share of the interval with some task stalled (from total)"},
			{Name: "psi.full_pct", Unit: "%", Description: "share of the interval with all tasks stalled (from total)"},
			{Name: "nic.rx_mbit_s", Unit: "Mbit/s", Description: "label iface; received"},
			{Name: "nic.tx_mbit_s", Unit: "Mbit/s", Description: "label iface; sent"},
			{Name: "nic.util_pct", Unit: "%", Description: "label iface; the busier direction against the link speed"},
			{Name: "nic.drops_s", Unit: "/s", Description: "label iface; packets dropped (receive + send)"},
		},
		DefaultLight:    30 * time.Second,
		DefaultDetailed: 5 * time.Second,
	}
}

func (*Module) Migrations() []string { return nil }

func (m *Module) Check(ctx context.Context) core.PrereqResult {
	return checkProc(m.proc)
}

func checkProc(proc string) core.PrereqResult {
	if _, err := os.ReadFile(filepath.Join(proc, "stat")); err != nil {
		return core.Unavailable(fmt.Sprintf("cannot read %s/stat: mount the host's /proc there (%v)", proc, err))
	}
	return core.Available()
}

func (m *Module) Start(_ context.Context, env core.ModuleEnv) error {
	m.env = env
	m.havePrev = false
	m.prevPSI = nil
	m.prevNIC = nil
	_, err := os.Stat(filepath.Join(m.proc, "pressure", "io"))
	m.psiOK = err == nil
	if !m.psiOK {
		env.Logger.Warn("PSI not available (kernel without CONFIG_PSI or psi=0): no psi.* metrics", "path", filepath.Join(m.proc, "pressure"))
	}
	return nil
}

func (*Module) Stop(context.Context) error { return nil }
func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	now := m.env.Clock.Now()
	cpu, err := readCPU(m.proc)
	if err != nil {
		return err
	}
	load, err := readLoad(m.proc)
	if err != nil {
		return err
	}
	mem, err := readMem(m.proc)
	if err != nil {
		return err
	}
	var psi map[string]psiFile
	if m.psiOK {
		psi = make(map[string]psiFile, len(psiResources))
		for _, r := range psiResources {
			p, err := readPSI(filepath.Join(m.proc, "pressure", r))
			if err != nil {
				continue // cpu "full" or a single file may be missing on some kernels
			}
			psi[r] = p
		}
	}

	ts := now.UnixMilli()
	var pts []store.Point
	add := func(name, unit string, v float64, labels map[string]string) {
		pts = append(pts, store.Point{Module: "host", Name: name, Unit: unit, Labels: labels, TS: ts, Value: v})
	}

	if m.havePrev {
		if d, ok := cpu.sub(m.prevCPU); ok && d.total() > 0 {
			t := float64(d.total())
			add("cpu.user_pct", "%", 100*float64(d.user+d.nice)/t, nil)
			add("cpu.system_pct", "%", 100*float64(d.system+d.irq+d.softirq)/t, nil)
			add("cpu.iowait_pct", "%", 100*float64(d.iowait)/t, nil)
			add("cpu.steal_pct", "%", 100*float64(d.steal)/t, nil)
		}
		wallUs := float64(now.Sub(m.prevAt).Microseconds())
		for r, p := range psi {
			prev, ok := m.prevPSI[r]
			if !ok || wallUs <= 0 {
				continue
			}
			lbl := map[string]string{"resource": r}
			if p.some.total >= prev.some {
				add("psi.some_pct", "%", clampPct(100*float64(p.some.total-prev.some)/wallUs), lbl)
			}
			if p.hasFull && p.full.total >= prev.full {
				add("psi.full_pct", "%", clampPct(100*float64(p.full.total-prev.full)/wallUs), lbl)
			}
		}
	}
	add("load.1", "", load[0], nil)
	add("load.5", "", load[1], nil)
	add("load.15", "", load[2], nil)
	if mem.totalKB > 0 {
		add("mem.used_pct", "%", 100*float64(mem.totalKB-mem.availableKB)/float64(mem.totalKB), nil)
	}
	add("mem.available_mb", "MiB", float64(mem.availableKB)/1024, nil)
	add("swap.used_mb", "MiB", float64(mem.swapTotalKB-mem.swapFreeKB)/1024, nil)
	for r, p := range psi {
		lbl := map[string]string{"resource": r}
		add("psi.some_avg10", "%", p.some.avg10, lbl)
		if p.hasFull {
			add("psi.full_avg10", "%", p.full.avg10, lbl)
		}
	}

	if nics, err := readNetDev(netDevPath(m.proc)); err == nil {
		sec := now.Sub(m.prevAt).Seconds()
		for name, c := range nics {
			speed, measured := nicSpeed(m.sys, name)
			if !measured {
				delete(nics, name)
				continue
			}
			prev, ok := m.prevNIC[name]
			if !m.havePrev || !ok || sec <= 0 || c.rxBytes < prev.rxBytes || c.txBytes < prev.txBytes || c.drops < prev.drops {
				continue
			}
			lbl := map[string]string{"iface": name}
			rx := float64(c.rxBytes-prev.rxBytes) * 8 / 1e6 / sec
			tx := float64(c.txBytes-prev.txBytes) * 8 / 1e6 / sec
			add("nic.rx_mbit_s", "Mbit/s", rx, lbl)
			add("nic.tx_mbit_s", "Mbit/s", tx, lbl)
			add("nic.drops_s", "/s", float64(c.drops-prev.drops)/sec, lbl)
			if speed > 0 {
				add("nic.util_pct", "%", clampPct(100*max(rx, tx)/speed), lbl)
			}
		}
		m.prevNIC = nics
	}
	m.prevCPU, m.prevAt, m.havePrev = cpu, now, true
	m.prevPSI = make(map[string]psiTotals, len(psi))
	for r, p := range psi {
		m.prevPSI[r] = psiTotals{some: p.some.total, full: p.full.total}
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

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// ---- parsers ---------------------------------------------------------------

type cpuTimes struct {
	user, nice, system, idle, iowait, irq, softirq, steal uint64
}

// sub returns a - b; ok is false when any counter went backwards.
func (a cpuTimes) sub(b cpuTimes) (cpuTimes, bool) {
	ok := a.user >= b.user && a.nice >= b.nice && a.system >= b.system && a.idle >= b.idle &&
		a.iowait >= b.iowait && a.irq >= b.irq && a.softirq >= b.softirq && a.steal >= b.steal
	if !ok {
		return cpuTimes{}, false
	}
	return cpuTimes{a.user - b.user, a.nice - b.nice, a.system - b.system, a.idle - b.idle,
		a.iowait - b.iowait, a.irq - b.irq, a.softirq - b.softirq, a.steal - b.steal}, true
}

// total excludes guest time: the kernel already counts it in user/nice.
func (a cpuTimes) total() uint64 {
	return a.user + a.nice + a.system + a.idle + a.iowait + a.irq + a.softirq + a.steal
}

// readCPU parses the aggregate "cpu" line of <proc>/stat.
func readCPU(proc string) (cpuTimes, error) {
	data, err := os.ReadFile(filepath.Join(proc, "stat"))
	if err != nil {
		return cpuTimes{}, err
	}
	line, _, _ := bytes.Cut(data, []byte("\n"))
	f := strings.Fields(string(line))
	if len(f) < 9 || f[0] != "cpu" {
		return cpuTimes{}, fmt.Errorf("%s/stat: unexpected first line %q", proc, line)
	}
	var v [8]uint64
	for i := range v {
		if v[i], err = strconv.ParseUint(f[i+1], 10, 64); err != nil {
			return cpuTimes{}, fmt.Errorf("%s/stat: %w", proc, err)
		}
	}
	return cpuTimes{v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[7]}, nil
}

func readLoad(proc string) ([3]float64, error) {
	var l [3]float64
	data, err := os.ReadFile(filepath.Join(proc, "loadavg"))
	if err != nil {
		return l, err
	}
	f := strings.Fields(string(data))
	if len(f) < 3 {
		return l, fmt.Errorf("%s/loadavg: unexpected %q", proc, data)
	}
	for i := range l {
		if l[i], err = strconv.ParseFloat(f[i], 64); err != nil {
			return l, fmt.Errorf("%s/loadavg: %w", proc, err)
		}
	}
	return l, nil
}

type memInfo struct {
	totalKB, availableKB, swapTotalKB, swapFreeKB uint64
}

func readMem(proc string) (memInfo, error) {
	var m memInfo
	f, err := os.Open(filepath.Join(proc, "meminfo"))
	if err != nil {
		return m, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		v, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		switch key {
		case "MemTotal":
			m.totalKB = v
		case "MemAvailable":
			m.availableKB = v
		case "SwapTotal":
			m.swapTotalKB = v
		case "SwapFree":
			m.swapFreeKB = v
		}
	}
	if m.totalKB == 0 {
		return m, fmt.Errorf("%s/meminfo: no MemTotal", proc)
	}
	return m, sc.Err()
}

type psiLine struct {
	avg10 float64
	total uint64 // µs
}

type psiFile struct {
	some, full psiLine
	hasFull    bool
}

type psiTotals struct{ some, full uint64 }

// readPSI parses a /proc/pressure/* file:
//
//	some avg10=0.00 avg60=0.09 avg300=1.03 total=2389707043
//	full avg10=0.00 avg60=0.09 avg300=1.00 total=2359812702
func readPSI(path string) (psiFile, error) {
	var p psiFile
	data, err := os.ReadFile(path)
	if err != nil {
		return p, err
	}
	var haveSome bool
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		var l psiLine
		for _, kv := range f[1:] {
			k, v, _ := strings.Cut(kv, "=")
			switch k {
			case "avg10":
				l.avg10, err = strconv.ParseFloat(v, 64)
			case "total":
				l.total, err = strconv.ParseUint(v, 10, 64)
			}
			if err != nil {
				return p, fmt.Errorf("%s: %w", path, err)
			}
		}
		switch f[0] {
		case "some":
			p.some, haveSome = l, true
		case "full":
			p.full, p.hasFull = l, true
		}
	}
	if !haveSome {
		return p, fmt.Errorf("%s: no \"some\" line", path)
	}
	return p, nil
}
