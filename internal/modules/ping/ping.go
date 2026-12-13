// Package ping is the ping module (SPEC §5.3): ICMP echo to the configured
// targets and to the client addresses the other modules report on the bus
// ("clients.seen" from tcp-stats and fb-mon), every interval: RTT and loss
// per target. Configured targets come from the live list the Network page
// edits (ADR 007); with discover on, the first start fills an empty list
// with the router, the ISP hop and public targets.
package ping

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	probing "github.com/prometheus-community/pro-bing"
	"golang.org/x/net/icmp"

	"fbmon/internal/core"
	"fbmon/internal/netdisc"
	"fbmon/internal/store"
)

// Module is the ping module.
type Module struct {
	targets     *core.NetTargets // configured, live (Network page)
	discover    bool             // fill an empty list at the first start (network watch)
	proc        string           // the host's /proc, for the default route
	autoClients bool
	count       int
	maxTargets  int
	clientTTL   time.Duration

	env        core.ModuleEnv
	privileged bool
	unsub      func()
	done       chan struct{}
	stopDisc   context.CancelFunc
	discDone   chan struct{}

	mu      sync.Mutex
	clients map[string]seenSet // per publishing module: its latest client list
}

// New returns the module.
func New(cfg *core.Config) *Module {
	mc, _ := cfg.Module("ping")
	return &Module{
		targets:     cfg.Targets,
		discover:    mc.Bool("discover", false),
		proc:        cfg.Host.Proc,
		autoClients: mc.Bool("auto_clients", true),
		count:       max(1, mc.Int("count", 3)),
		maxTargets:  max(1, mc.Int("max_targets", 64)),
		clientTTL:   10 * time.Minute,
		clients:     map[string]seenSet{},
	}
}

func (*Module) Name() string  { return "ping" }
func (*Module) Group() string { return "network" }

func (m *Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title:       "Ping",
		Description: m.describe(),
		Metrics: []core.MetricInfo{
			{Name: "ping.rtt_ms", Unit: "ms", Description: "average RTT per target (label ip; target and layer when set)"},
			{Name: "ping.rtt_max_ms", Unit: "ms", Description: "highest RTT per target (label ip; target and layer when set)"},
			{Name: "ping.loss_pct", Unit: "%", Description: "lost echoes per target (label ip; target and layer when set)"},
			{Name: "ping.targets", Description: "targets pinged"},
			{Name: "ping.worst_loss_pct", Unit: "%"}, {Name: "ping.worst_rtt_ms", Unit: "ms"},
		},
		DefaultLight:    30 * time.Second,
		DefaultDetailed: 5 * time.Second,
	}
}

func (m *Module) describe() string {
	var to []string
	if n := len(m.targets.List()); n > 0 {
		to = append(to, fmt.Sprintf("%d configured targets (Network page)", n))
	} else if m.discover {
		to = append(to, "the router, ISP hop and public targets found at the first start")
	}
	if m.autoClients {
		to = append(to, "the clients connected now (tcp-stats, fb-mon)")
	}
	return fmt.Sprintf("%d ICMP echoes per target and interval to %s.", m.count, strings.Join(to, " and "))
}

func (*Module) Migrations() []string { return nil }

// Check needs a raw ICMP socket (CAP_NET_RAW) or, failing that, the
// unprivileged ICMP sockets the kernel allows by net.ipv4.ping_group_range.
func (m *Module) Check(context.Context) core.PrereqResult {
	if len(m.targets.List()) == 0 && !m.autoClients && !m.discover {
		return core.Unavailable("no targets, auto_clients and discover off")
	}
	if c, err := icmp.ListenPacket("ip4:icmp", "0.0.0.0"); err == nil {
		c.Close()
		m.privileged = true
		return core.Available()
	}
	if c, err := icmp.ListenPacket("udp4", "0.0.0.0"); err == nil {
		c.Close()
		m.privileged = false
		return core.Available()
	}
	return core.Unavailable("cannot open an ICMP socket: needs CAP_NET_RAW (or net.ipv4.ping_group_range)")
}

func (m *Module) Start(_ context.Context, env core.ModuleEnv) error {
	m.env = env
	if m.discover && len(m.targets.List()) == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		m.stopDisc, m.discDone = cancel, make(chan struct{})
		go func() {
			defer close(m.discDone)
			defer cancel()
			m.discoverFirst(ctx)
		}()
	}
	if !m.autoClients {
		return nil
	}
	ch, unsub := env.Bus.Subscribe("clients.seen", 64)
	m.unsub, m.done = unsub, make(chan struct{})
	go func() {
		defer close(m.done)
		for ev := range ch {
			m.seen(ev)
		}
	}()
	return nil
}

func (m *Module) Stop(context.Context) error {
	if m.stopDisc != nil {
		m.stopDisc()
		<-m.discDone
		m.stopDisc = nil
	}
	if m.unsub != nil {
		m.unsub()
		<-m.done
		m.unsub = nil
	}
	return nil
}

// discoverFirst saves the router, the ISP hop and the public targets when
// no target was saved yet (network watch, ADR 007). The traceroute takes a
// few seconds, so it runs beside the first rounds.
func (m *Module) discoverFirst(ctx context.Context) {
	f := netdisc.Discover(ctx, m.proc)
	if f.RouteErr != "" {
		m.env.Logger.Warn("ping discover: no router", "err", f.RouteErr)
	}
	if f.TraceErr != "" {
		m.env.Logger.Warn("ping discover: no ISP hop", "err", f.TraceErr)
	}
	saved, err := m.targets.SaveFirst(f.Targets)
	switch {
	case err != nil:
		m.env.Logger.Error("ping discover: cannot save targets", "err", err)
	case saved:
		m.env.Logger.Info("ping discover: targets saved", "targets", len(f.Targets))
	}
}

// seenSet is one module's latest list of connected clients.
type seenSet struct {
	at  time.Time
	ips []string
}

// seen keeps the publisher's latest list: a client that disconnected (a PC
// switched off) is not pinged any more, which would look like 100 % loss.
func (m *Module) seen(ev core.Event) {
	raw, _ := ev.Data["ips"].([]string)
	var ips []string
	for _, s := range raw {
		a, err := netip.ParseAddr(s)
		if err != nil || a.IsLoopback() || a.IsUnspecified() {
			continue
		}
		ips = append(ips, a.Unmap().String())
	}
	m.mu.Lock()
	m.clients[ev.Module] = seenSet{at: time.UnixMilli(ev.TS), ips: ips}
	m.mu.Unlock()
}

// Targets returns what to ping now: the configured targets first, then the
// clients currently connected by any publisher's latest list (a list older
// than the TTL, from a module that stopped, is dropped), up to maxTargets.
func (m *Module) Targets(now time.Time) []core.NetTarget {
	out := m.targets.List()
	have := map[string]bool{}
	for _, t := range out {
		have[t.Addr] = true
	}
	var cl []string
	m.mu.Lock()
	for mod, set := range m.clients {
		if now.Sub(set.at) > m.clientTTL {
			delete(m.clients, mod)
			continue
		}
		for _, ip := range set.ips {
			if !have[ip] {
				have[ip] = true
				cl = append(cl, ip)
			}
		}
	}
	m.mu.Unlock()
	sort.Strings(cl)
	for _, ip := range cl {
		out = append(out, core.NetTarget{Addr: ip})
	}
	if len(out) > m.maxTargets {
		out = out[:m.maxTargets]
	}
	return out
}

// Result is one target's round.
type Result struct {
	Target  string
	Sent    int
	Recv    int
	LossPct float64
	AvgMs   float64
	MaxMs   float64
	Err     error
}

const (
	echoGap      = 200 * time.Millisecond
	parallel     = 16
	budgetMargin = 300 * time.Millisecond // left for storing the results
)

func (m *Module) pingOne(ctx context.Context, target string) Result {
	r := Result{Target: target}
	p, err := probing.NewPinger(target)
	if err != nil {
		r.Err = err
		return r
	}
	p.SetPrivileged(m.privileged)
	p.Count = m.count
	p.Interval = echoGap
	p.Timeout = time.Duration(m.count)*echoGap + 2*time.Second
	// Stay within the cycle's budget: a target that does not answer counts
	// as loss instead of failing the whole cycle (and the other targets).
	if dl, ok := ctx.Deadline(); ok {
		if left := time.Until(dl) - budgetMargin; left < p.Timeout {
			p.Timeout = max(left, time.Duration(m.count-1)*echoGap+100*time.Millisecond)
		}
	}
	if err := p.RunWithContext(ctx); err != nil {
		r.Err = err
		return r
	}
	st := p.Statistics()
	r.Sent, r.Recv, r.LossPct = st.PacketsSent, st.PacketsRecv, st.PacketLoss
	if st.PacketsRecv > 0 {
		r.AvgMs = float64(st.AvgRtt) / float64(time.Millisecond)
		r.MaxMs = float64(st.MaxRtt) / float64(time.Millisecond)
	}
	return r
}

func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	now := m.env.Clock.Now()
	targets := m.Targets(now)
	results := make([]Result, len(targets))
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			results[i] = m.pingOne(ctx, t.Addr)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}

	ts := now.UnixMilli()
	var pts []store.Point
	pt := func(name, unit string, v float64, labels map[string]string) {
		pts = append(pts, store.Point{Module: "ping", Name: name, Unit: unit, Labels: labels, TS: ts, Value: v})
	}
	var worstLoss, worstRtt float64
	var failed []string
	for i, r := range results {
		if r.Err != nil {
			failed = append(failed, r.Target+": "+r.Err.Error())
			continue
		}
		l := map[string]string{"ip": r.Target}
		if t := targets[i]; t.Name != "" || t.Layer != "" {
			l["target"], l["layer"] = t.Label(), t.Layer
		}
		pt("ping.loss_pct", "%", r.LossPct, l)
		if r.Recv > 0 {
			pt("ping.rtt_ms", "ms", r.AvgMs, l)
			pt("ping.rtt_max_ms", "ms", r.MaxMs, l)
		}
		worstLoss = max(worstLoss, r.LossPct)
		worstRtt = max(worstRtt, r.MaxMs)
		if r.LossPct > 0 {
			m.env.Bus.Publish(core.Event{Topic: "ping.loss", TS: ts, Module: "ping",
				Data: map[string]any{"ip": r.Target, "loss_pct": r.LossPct}})
		}
	}
	pt("ping.targets", "", float64(len(targets)), nil)
	if len(targets) > len(failed) {
		pt("ping.worst_loss_pct", "%", worstLoss, nil)
		pt("ping.worst_rtt_ms", "ms", worstRtt, nil)
	}
	if err := m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		for _, p := range pts {
			if err := b.Point(p); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if len(failed) > 0 && len(failed) == len(targets) {
		return fmt.Errorf("ping failed: %v", failed)
	}
	for _, f := range failed {
		m.env.Logger.Warn("ping", "target", f)
	}
	return nil
}
