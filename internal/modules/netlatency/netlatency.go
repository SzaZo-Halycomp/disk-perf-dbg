// Package netlatency is the net-latency module (SPEC §5.3): it watches the
// Firebird ports with AF_PACKET on one interface, follows each TCP flow and
// measures the server response time (first server payload after a client
// request) and the client think time. It stores per-minute histograms per
// client, stall events and rates. Only TCP headers are captured: the kernel
// filter cuts every packet after them, and no payload is stored (SPEC §10.4).
package netlatency

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/docker"
	"fbmon/internal/hostnet"
	"fbmon/internal/store"
)

const (
	flushEvery = 10 * time.Second
	openEvery  = time.Second
)

// Module is the net-latency module.
type Module struct {
	dk        *docker.Client
	container string
	proc      string
	iface     string     // as configured; "auto": the Firebird container's veth (or bridge)
	mu        sync.Mutex // capIface and autoNote: set by the capture goroutine, read by Describe
	capIface  string     // the interface in use
	autoNote  string     // why auto fell back to the bridge
	ports     []uint16
	stall     time.Duration
	clientGap time.Duration
	cfgErr    error

	env    core.ModuleEnv
	cancel context.CancelFunc
	done   chan struct{}

	// Owned by the capture goroutine: incident and mark events, and the
	// client gaps kept around them.
	incidents <-chan core.Event
	marks     <-chan core.Event
	unsub     []func()
	gaps      gapKeeper
}

// New returns the module.
func New(cfg *core.Config, dk *docker.Client) *Module {
	mc, _ := cfg.Module("net-latency")
	m := &Module{
		dk:        dk,
		proc:      cfg.Host.Proc,
		iface:     mc.String("interface", "auto"),
		stall:     time.Duration(mc.Int("stall_ms", 1000)) * time.Millisecond,
		clientGap: time.Duration(mc.Int("client_gap_ms", 5000)) * time.Millisecond,
	}
	m.ports, m.cfgErr = mc.Ports("ports", []uint16{3050, 8100})
	if cfg.Firebird != nil {
		m.container = cfg.Firebird.Container
	}
	return m
}

func (m *Module) auto() bool { return m.iface == "" || m.iface == "auto" }

// resolveInterface returns the interface to capture on, and for "auto" a
// note when it had to fall back. "auto" (or empty) is the host side of the
// Firebird container's veth: every packet to or from Firebird crosses it
// once, also from containers on the same bridge, which a capture on the
// bridge device does not see (the bridge switches those frames between its
// ports). Finding the veth needs pid: host and CAP_SYS_ADMIN; without them
// it is the bridge of the container's network.
func (m *Module) resolveInterface(ctx context.Context) (string, string, error) {
	if !m.auto() {
		return m.iface, "", nil
	}
	if m.container == "" || m.dk == nil {
		return "", "", fmt.Errorf("interface: auto needs firebird.container and docker.socket; or set modules.net-latency.interface")
	}
	ct, err := m.dk.Inspect(ctx, m.container)
	if err != nil {
		return "", "", fmt.Errorf("interface: auto: %w", err)
	}
	if ct.NetworkMode == "host" {
		return "", "", fmt.Errorf("container %s uses the host network: set modules.net-latency.interface to the NIC the clients come in on", m.container)
	}
	if len(ct.Networks) != 1 {
		var names []string
		for name, n := range ct.Networks {
			names = append(names, name+"="+docker.BridgeInterface(name, n))
		}
		sort.Strings(names)
		return "", "", fmt.Errorf("container %s is on %d networks %v: set modules.net-latency.interface", m.container, len(ct.Networks), names)
	}
	var vethErr error
	if ct.Running && ct.PID > 0 {
		veth, err := hostnet.VethPeer(hostnet.NSPath(m.proc, ct.PID))
		if err == nil {
			return veth, "", nil
		}
		vethErr = err
	} else {
		vethErr = fmt.Errorf("container %s is not running", m.container)
	}
	for name, n := range ct.Networks {
		if ifc := docker.BridgeInterface(name, n); ifc != "" {
			return ifc, "on the bridge: traffic from other containers on it is not seen (veth: " + vethErr.Error() + ")", nil
		}
	}
	return "", "", fmt.Errorf("container %s: no veth (%v) and no bridge interface", m.container, vethErr)
}

func (*Module) Name() string  { return "net-latency" }
func (*Module) Group() string { return "network" }

func (m *Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title: "Network latency",
		Description: fmt.Sprintf("AF_PACKET on %s, TCP ports %v (headers only): server response time and client think time per flow, per-minute histograms per client, stalls over %v (server) / %v (client). Services API long-poll connections are recognised and not measured.",
			m.describeIface(), m.ports, m.stall, m.clientGap),
		Streaming: true,
		Metrics: []core.MetricInfo{
			{Name: "net.requests_s", Unit: "/s", Description: "answered requests per second; label port"},
			{Name: "net.resp_avg_ms", Unit: "ms"}, {Name: "net.resp_p95_ms", Unit: "ms"},
			{Name: "net.resp_max_ms", Unit: "ms", Description: "slowest server response in the interval"},
			{Name: "net.client_resp_max_ms", Unit: "ms", Description: "slowest response per client (label ip)"},
			{Name: "net.retrans_s", Unit: "/s", Description: "retransmitted segments"},
			{Name: "net.resets", Description: "TCP resets in the interval"},
			{Name: "net.flows", Description: "tracked TCP connections"},
			{Name: "net.service_polls", Description: "connections recognised as Services API long-polls (not measured)"},
			{Name: "net.capture_drops", Description: "packets the kernel dropped (ring full) in the interval"},
			{Name: "net.capture_dups", Description: "packets seen twice in the interval (dropped)"},
		},
		EventTables: []store.EventTable{{
			ID: "net-stalls", Title: "Network stalls", Table: "net_stall", TSCol: "ts",
			Columns: []store.EventColumn{
				{Name: "ts", Title: "Started", Type: "time"},
				{Name: "kind", Title: "Waiting for", Type: "text"},
				{Name: "duration_ms", Title: "ms", Type: "number"},
				{Name: "client_ip", Title: "Client", Type: "text"},
				{Name: "client_port", Title: "Client port", Type: "number"},
				{Name: "server_port", Title: "Port", Type: "number"},
				{Name: "bytes_before", Title: "Bytes before", Type: "number"},
				{Name: "bytes_after", Title: "Bytes after", Type: "number"},
			},
		}},
	}
}

func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE net_stall (ts INTEGER NOT NULL, client_ip TEXT, client_port INTEGER, server_port INTEGER,
			kind TEXT, duration_ms REAL, bytes_before INTEGER, bytes_after INTEGER, run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX net_stall_ts ON net_stall(ts)`,
		`CREATE TABLE net_hist_1m (ts INTEGER NOT NULL, client_ip TEXT, server_port INTEGER,
			b0 INTEGER, b1 INTEGER, b2 INTEGER, b3 INTEGER, b4 INTEGER, b5 INTEGER, b6 INTEGER, b7 INTEGER,
			b8 INTEGER, b9 INTEGER, count INTEGER, sum_ms REAL, max_ms REAL, retrans INTEGER)`,
		`CREATE INDEX net_hist_1m_ts ON net_hist_1m(ts)`,
	}
}

func (m *Module) Check(ctx context.Context) core.PrereqResult {
	if m.cfgErr != nil {
		return core.Unavailable("modules.net-latency." + m.cfgErr.Error())
	}
	ifc, note, err := m.resolveInterface(ctx)
	if err != nil {
		return core.Unavailable(err.Error())
	}
	c, err := openCapture(ifc, m.ports)
	if err != nil {
		return core.Unavailable(err.Error())
	}
	c.close()
	m.setIface(ifc, note)
	return core.PrereqResult{Available: true, Reason: note}
}

func (m *Module) setIface(ifc, note string) {
	m.mu.Lock()
	m.capIface, m.autoNote = ifc, note
	m.mu.Unlock()
}

func (m *Module) currentIface() (string, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.capIface, m.autoNote
}

func (m *Module) describeIface() string {
	capIface, _ := m.currentIface()
	switch {
	case capIface != "" && capIface != m.iface:
		return capIface + " (auto)"
	case m.iface == "" || m.iface == "auto":
		return "the Firebird container's bridge (auto)"
	}
	return m.iface
}

func (m *Module) Start(ctx context.Context, env core.ModuleEnv) error {
	m.env = env
	if ifc, _ := m.currentIface(); ifc == "" {
		ifc, note, err := m.resolveInterface(ctx)
		if err != nil {
			return err
		}
		m.setIface(ifc, note)
	}
	inc, u1 := env.Bus.Subscribe("incident.", 64)
	marks, u2 := env.Bus.Subscribe("mark.added", 64)
	m.incidents, m.marks, m.unsub, m.gaps = inc, marks, []func(){u1, u2}, gapKeeper{}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel, m.done = cancel, make(chan struct{})
	go func() {
		defer close(m.done)
		m.run(ctx)
	}()
	return nil
}

// events applies the incident and mark events that arrived, returning the
// buffered client gaps to store now.
func (m *Module) events() []Stall {
	var out []Stall
	for {
		select {
		case ev := <-m.incidents:
			switch ev.Topic {
			case "incident.opened":
				out = append(out, m.gaps.incidentOpened(time.UnixMilli(ev.TS))...)
			case "incident.closed":
				m.gaps.incidentClosed(time.Now())
			}
		case ev := <-m.marks:
			out = append(out, m.gaps.mark(time.UnixMilli(ev.TS), time.Now())...)
		default:
			return out
		}
	}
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
	for _, u := range m.unsub {
		u()
	}
	m.unsub = nil
	return nil
}

func (*Module) Collect(context.Context, core.Profile) error { return nil }
func (*Module) Rules() []core.Rule                          { return nil }
func (*Module) ReportSection(context.Context, core.TimeRange) (core.Section, error) {
	return core.Section{}, nil
}

func (m *Module) run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := m.captureLoop(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		ifc, _ := m.currentIface()
		m.env.Logger.Warn("capture stopped, reopening", "interface", ifc, "err", err, "in", backoff)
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

func (m *Module) captureLoop(ctx context.Context) error {
	if m.auto() {
		// the container may have been re-created: its veth has a new name
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		ifc, note, err := m.resolveInterface(rctx)
		cancel()
		if err != nil {
			return err
		}
		m.setIface(ifc, note)
	}
	ifc, note := m.currentIface()
	c, err := openCapture(ifc, m.ports)
	if err != nil {
		return err
	}
	defer c.close()
	m.env.Logger.Info("capture started", "interface", ifc, "ports", m.ports, "note", note)
	w := newWriter(m)
	tr := NewTracker(TrackerConfig{Ports: m.ports, Stall: m.stall, ClientGap: m.clientGap})
	nextOpen, nextFlush := time.Now().Add(openEvery), time.Now().Add(flushEvery)
	for ctx.Err() == nil {
		data, ts, err := c.read()
		switch {
		case err == errTimeout:
		case err != nil:
			w.flush(tr, c, true)
			return err
		default:
			if p, ok := ParseEthernet(data, ts); ok {
				for _, s := range tr.Add(p) {
					w.stall(s)
				}
			}
		}
		now := time.Now()
		w.stalls = append(w.stalls, m.events()...)
		if now.After(nextOpen) {
			for _, o := range tr.OpenStalls(now) {
				m.env.Bus.Publish(core.Event{Topic: "net.stall_open", TS: o.Start.UnixMilli(), Module: "net-latency",
					Data: map[string]any{"client_ip": o.Key.Client.String(), "client_port": o.Key.ClientPort,
						"server_port": o.Key.ServerPort, "waiting_ms": now.Sub(o.Start).Milliseconds()}})
			}
			nextOpen = now.Add(openEvery)
		}
		if now.After(nextFlush) {
			w.flush(tr, c, false)
			nextFlush = now.Add(flushEvery)
		}
	}
	w.flush(tr, c, true)
	return ctx.Err()
}

// ---- storage -----------------------------------------------------------------

type writer struct {
	m        *Module
	stalls   []Stall
	hist     minuteHists
	last     time.Time
	lastDrop uint64
	lastDups int64
}

func newWriter(m *Module) *writer {
	return &writer{m: m, last: time.Now()}
}

func (w *writer) stall(s Stall) {
	topic := "net.stall"
	if s.Kind == "client" {
		topic = "net.client_gap"
		w.stalls = append(w.stalls, w.m.gaps.add(s, time.Now())...)
	} else {
		w.stalls = append(w.stalls, s)
	}
	w.m.env.Bus.Publish(core.Event{Topic: topic, TS: s.Start.UnixMilli(), Module: "net-latency",
		Data: map[string]any{"client_ip": s.Key.Client.String(), "server_port": s.Key.ServerPort,
			"duration_ms": s.Duration.Milliseconds()}})
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// flush writes the interval's metrics and stalls, and the minute's
// histograms when the minute is over (or at the end).
func (w *writer) flush(tr *Tracker, c *capture, final bool) {
	now := time.Now()
	sec := now.Sub(w.last).Seconds()
	w.last = now
	ts := w.m.env.Clock.Now().UnixMilli()
	stats := tr.TakeStats()

	// per port aggregates
	perPort := map[uint16]*ClientStats{}
	for k, s := range stats {
		agg := perPort[k.ServerPort]
		if agg == nil {
			agg = &ClientStats{}
			perPort[k.ServerPort] = agg
		}
		agg.Merge(s)
	}
	var pts []store.Point
	pt := func(name, unit string, v float64, labels map[string]string) {
		pts = append(pts, store.Point{Module: "net-latency", Name: name, Unit: unit, Labels: labels, TS: ts, Value: v})
	}
	for _, port := range w.m.ports {
		l := map[string]string{"port": strconv.Itoa(int(port))}
		agg := perPort[port]
		if agg == nil {
			agg = &ClientStats{}
		}
		if sec > 0 {
			pt("net.requests_s", "/s", float64(agg.Count)/sec, l)
			pt("net.retrans_s", "/s", float64(agg.Retrans)/sec, l)
		}
		pt("net.resets", "", float64(agg.Resets), l)
		if agg.Count > 0 {
			sorted := agg.Sorted()
			pt("net.resp_avg_ms", "ms", agg.SumMs/float64(agg.Count), l)
			pt("net.resp_p95_ms", "ms", Percentile(sorted, 0.95), l)
			pt("net.resp_max_ms", "ms", agg.MaxMs, l)
		}
	}
	keys := make([]StatKey, 0, len(stats))
	for k := range stats {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if c := keys[i].Client.Compare(keys[j].Client); c != 0 {
			return c < 0
		}
		return keys[i].ServerPort < keys[j].ServerPort
	})
	for _, k := range keys {
		if s := stats[k]; s.Count > 0 {
			pt("net.client_resp_max_ms", "ms", s.MaxMs, map[string]string{"ip": k.Client.String(), "port": strconv.Itoa(int(k.ServerPort))})
		}
	}
	pt("net.flows", "", float64(tr.Flows()), nil)
	pt("net.service_polls", "", float64(tr.PollFlows()), nil)
	drops := c.drops()
	pt("net.capture_drops", "", float64(drops-w.lastDrop), nil)
	pt("net.capture_dups", "", float64(tr.Dups-w.lastDups), nil)
	w.lastDrop, w.lastDups = drops, tr.Dups

	// the minute histograms: a finished minute, and the open one at the end
	var hist []histMinute
	if done, ok := w.hist.add(ts, stats); ok {
		hist = append(hist, done)
	}
	if final {
		if cur, ok := w.hist.take(); ok {
			hist = append(hist, cur)
		}
	}

	stalls := w.stalls
	w.stalls = nil
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := w.m.env.Store
	var runID any
	if id := st.ActiveRunID(ctx); id != 0 {
		runID = id
	}
	err := st.WriteBatch(ctx, func(b *store.Batch) error {
		for _, p := range pts {
			if err := b.Point(p); err != nil {
				return err
			}
		}
		for _, s := range stalls {
			if _, err := b.Tx().ExecContext(ctx, `INSERT INTO net_stall(ts, client_ip, client_port, server_port, kind,
				duration_ms, bytes_before, bytes_after, run_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				s.Start.UnixMilli(), s.Key.Client.String(), s.Key.ClientPort, s.Key.ServerPort, s.Kind,
				ms(s.Duration), s.BytesBefore, s.BytesAfter, runID); err != nil {
				return err
			}
		}
		for _, hm := range hist {
			for k, h := range hm.rows {
				args := []any{hm.ts, k.Client.String(), k.ServerPort}
				for _, n := range h.Hist {
					args = append(args, n)
				}
				args = append(args, h.Count, h.SumMs, h.MaxMs, h.Retrans)
				if _, err := b.Tx().ExecContext(ctx, `INSERT INTO net_hist_1m(ts, client_ip, server_port,
					b0, b1, b2, b3, b4, b5, b6, b7, b8, b9, count, sum_ms, max_ms, retrans)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, args...); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		w.m.env.Logger.Warn("store network data", "err", err)
	}
}
