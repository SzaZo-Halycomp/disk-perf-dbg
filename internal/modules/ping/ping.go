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
	track       *tracker // outages of the configured targets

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
		track:       newTracker(mc.Int("down_after", 3), mc.Int("up_after", 2)),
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
		EventTables: []store.EventTable{{
			ID: "net-outages", Title: "Network outages", Table: "net_outage", TSCol: "ts_start", Retention: store.RetainLong,
			Columns: []store.EventColumn{
				{Name: "ts_start", Title: "Down since", Type: "time"},
				{Name: "ts_end", Title: "Back at", Type: "time"},
				{Name: "duration_ms", Title: "ms", Type: "number"},
				{Name: "target", Title: "Target", Type: "text"},
				{Name: "ip", Title: "Address", Type: "text"},
				{Name: "layer", Title: "Layer", Type: "text"},
				{Name: "via", Title: "Behind", Type: "text"},
				{Name: "rounds", Title: "Lost rounds", Type: "number"},
				{Name: "lost", Title: "Lost echoes", Type: "number"},
			},
		}},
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

// Migrations: net_outage has one row per outage of a configured target
// (ADR 007); ts_end stays NULL while it lasts, duration_ms and the lost
// counts grow every round.
func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE net_outage (ts_start INTEGER NOT NULL, ts_end INTEGER, duration_ms INTEGER, ip TEXT,
			target TEXT, layer TEXT, via TEXT, rounds INTEGER, lost INTEGER, run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX net_outage_ts ON net_outage(ts_start)`,
	}
}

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

func (m *Module) Start(ctx context.Context, env core.ModuleEnv) error {
	m.env = env
	// An outage left open by an earlier process ends at its last round seen.
	if _, err := env.Store.DB().ExecContext(ctx, `UPDATE net_outage SET ts_end = ts_start + COALESCE(duration_ms, 0)
		WHERE ts_end IS NULL`); err != nil {
		env.Logger.Warn("ping: cannot close old outages", "err", err)
	}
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
	out, _ := m.targetsNow(now)
	return out
}

// targetsNow is Targets, and how many of them (the first ones) are
// configured.
func (m *Module) targetsNow(now time.Time) ([]core.NetTarget, int) {
	out := m.targets.List()
	nCfg := min(len(out), m.maxTargets)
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
	return out, nCfg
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
	targets, nCfg := m.targetsNow(now)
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
	nCfgFailed := 0 // configured targets that failed: their outage events tell, not a log line per round
	for i, r := range results {
		l := map[string]string{"ip": r.Target}
		if t := targets[i]; t.Name != "" || t.Layer != "" {
			l["target"], l["layer"] = t.Label(), t.Layer
		}
		if r.Err != nil {
			failed = append(failed, r.Target+": "+r.Err.Error())
			if i < nCfg { // no route: lost, as the outage counts it
				pt("ping.loss_pct", "%", 100, l)
				nCfgFailed++
				worstLoss = 100
			}
			continue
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
	if len(targets) > len(failed) || nCfgFailed > 0 {
		pt("ping.worst_loss_pct", "%", worstLoss, nil)
		pt("ping.worst_rtt_ms", "ms", worstRtt, nil)
	}
	changes := m.track.round(ts, m.count, targets[:nCfg], results[:nCfg])
	var runID any
	if len(changes) > 0 {
		if id := m.env.Store.ActiveRunID(ctx); id != 0 {
			runID = id
		}
	}
	if err := m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		for _, p := range pts {
			if err := b.Point(p); err != nil {
				return err
			}
		}
		for _, c := range changes {
			if err := writeOutage(ctx, b, c, ts, runID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, c := range changes {
		m.publishOutage(c)
	}
	if len(failed) > 0 && len(failed) == len(targets) {
		return fmt.Errorf("ping failed: %v", failed)
	}
	for _, f := range failed[nCfgFailed:] {
		m.env.Logger.Warn("ping", "target", f)
	}
	return nil
}

// writeOutage inserts, updates or closes a target's net_outage row.
func writeOutage(ctx context.Context, b *store.Batch, c change, ts int64, runID any) error {
	end := ts
	if c.Kind == outUp {
		end = c.End
	}
	dur := end - c.Start
	if c.Kind == outDown || *c.row == 0 {
		res, err := b.Tx().ExecContext(ctx, `INSERT INTO net_outage(ts_start, duration_ms, ip, target, layer, via,
			rounds, lost, run_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.Start, dur, c.Target.Addr, c.Target.Label(), c.Target.Layer, c.Target.Via, c.Rounds, c.Lost, runID)
		if err != nil {
			return err
		}
		if *c.row, err = res.LastInsertId(); err != nil {
			return err
		}
	}
	var tsEnd any
	if c.Kind == outUp {
		tsEnd = end
	}
	_, err := b.Tx().ExecContext(ctx, `UPDATE net_outage SET duration_ms = ?, rounds = ?, lost = ?, ts_end = ?
		WHERE rowid = ?`, dur, c.Rounds, c.Lost, tsEnd, *c.row)
	return err
}

// publishOutage tells the incident detector: a target with a layer that is
// down is a trigger (SPEC §4.3) for as long as it stays down, and once more
// when it is back, so the incident covers the recovery.
func (m *Module) publishOutage(c change) {
	if c.Kind == outDown {
		m.env.Logger.Warn("ping: target down", "target", c.Target.Label(), "layer", c.Target.Layer)
	} else if c.Kind == outUp {
		m.env.Logger.Info("ping: target back", "target", c.Target.Label(), "layer", c.Target.Layer,
			"down_for", time.Duration(c.End-c.Start)*time.Millisecond)
	}
	m.env.Bus.Publish(core.Event{Topic: "net.outage", TS: c.Start, Module: "ping", Data: map[string]any{
		"ip": c.Target.Addr, "target": c.Target.Label(), "layer": c.Target.Layer, "via": c.Target.Via,
		"rounds": c.Rounds, "lost": c.Lost, "open": c.Kind != outUp, "down_after": m.track.downAfter}})
}
