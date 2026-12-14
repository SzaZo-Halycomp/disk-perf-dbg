// Package netpath is the net-path module (SPEC §5.3, ADR 007): what ping
// cannot see. This machine's own link (carrier, speed, addresses, default
// route), the path out (a TTL-limited traceroute every trace_every and
// after each outage), DNS through the router and a public resolver, and
// bare TCP connects. It never scans: it asks only the configured names,
// servers and host:port targets (SPEC §10 rule 8).
package netpath

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/icmp"

	"fbmon/internal/core"
	"fbmon/internal/netdisc"
	"fbmon/internal/store"
)

const (
	dnsTimeout     = 2 * time.Second
	connectTimeout = 3 * time.Second
	traceHops      = 8
	traceWait      = 700 * time.Millisecond
	traceMinGap    = time.Minute // an outage storm does not trace every round
	gatewayServer  = "gateway"   // dns.servers entry meaning the default route's gateway
)

// traceDst is where the traceroute goes: a public anycast address close to
// every provider.
var traceDst = netip.MustParseAddr("1.1.1.1")

// Module is the net-path module.
type Module struct {
	proc, sys  string
	traceEvery time.Duration
	names      []string
	servers    []string
	connect    []string

	env   core.ModuleEnv
	raw   bool // CAP_NET_RAW: traceroute possible
	trace func(ctx context.Context, dst netip.Addr) ([]netip.Addr, error)
	// ifaceAddrs returns an interface's addresses (host network); a field so
	// tests can give their own.
	ifaceAddrs func(iface string) []string

	unsub    func()
	stop     context.CancelFunc
	done     chan struct{}
	traceReq chan struct{}

	mu       sync.Mutex
	last     linkState
	haveLast bool
	lastHops string
}

// New returns the module.
func New(cfg *core.Config) *Module {
	mc, _ := cfg.Module("net-path")
	m := &Module{
		proc:       cfg.Host.Proc,
		sys:        cfg.Host.Sys,
		traceEvery: 10 * time.Minute,
		names:      []string{"example.com", "cloudflare.com"},
		servers:    []string{gatewayServer, "1.1.1.1"},
		connect:    []string{"1.1.1.1:443", "www.google.com:443"},
		ifaceAddrs: hostAddrs,
	}
	if d, err := time.ParseDuration(mc.String("trace_every", "")); err == nil && d > 0 {
		m.traceEvery = d
	}
	if dns, ok := mc.Extra["dns"].(map[string]any); ok {
		sub := core.ModuleConfig{Extra: dns}
		if l := sub.Strings("names"); len(l) > 0 {
			m.names = l
		}
		if l := sub.Strings("servers"); len(l) > 0 {
			m.servers = l
		}
	}
	if _, ok := mc.Extra["connect"]; ok {
		m.connect = mc.Strings("connect")
	}
	m.trace = func(ctx context.Context, dst netip.Addr) ([]netip.Addr, error) {
		return netdisc.Trace(ctx, dst, traceHops, traceWait)
	}
	return m
}

func (*Module) Name() string  { return "net-path" }
func (*Module) Group() string { return "network" }

func (m *Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title: "Network path",
		Description: fmt.Sprintf("This machine's link and default route; a traceroute to %s every %s and after each outage; DNS for %s through %s; TCP connect to %s. Nothing is scanned.",
			traceDst, m.traceEvery, strings.Join(m.names, ", "), strings.Join(m.servers, ", "), strings.Join(m.connect, ", ")),
		Metrics: []core.MetricInfo{
			{Name: "link.up", Description: "1 when the default route's interface has carrier (label iface)"},
			{Name: "link.speed_mbit", Unit: "Mbit/s", Description: "its link speed"},
			{Name: "path.route", Description: "1 when there is a default route"},
			{Name: "dns.ms", Unit: "ms", Description: "time to resolve a name (labels name, server)"},
			{Name: "dns.fail", Description: "1 when the name did not resolve (labels name, server)"},
			{Name: "connect.ms", Unit: "ms", Description: "TCP connect time (label target)"},
			{Name: "connect.fail", Description: "1 when the connect failed (label target)"},
		},
		EventTables: []store.EventTable{{
			ID: "net-path-changes", Title: "Network path changes", Table: "net_path_change", TSCol: "ts", Retention: store.RetainLong,
			Columns: []store.EventColumn{
				{Name: "ts", Title: "Time", Type: "time"},
				{Name: "kind", Title: "What", Type: "text"},
				{Name: "iface", Title: "Interface", Type: "text"},
				{Name: "old", Title: "Before", Type: "text"},
				{Name: "new", Title: "Now", Type: "text"},
			},
		}},
		DefaultLight:    10 * time.Second,
		DefaultDetailed: 5 * time.Second,
	}
}

// Migrations: net_path_change has a row per change of the link (kind link),
// its addresses (address), the default gateway (gateway) and the hops of
// the traceroute (hops; the first one at start).
func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE net_path_change (ts INTEGER NOT NULL, kind TEXT, iface TEXT, old TEXT, new TEXT,
			run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX net_path_change_ts ON net_path_change(ts)`,
	}
}

// Check needs the host's /proc for the default route; the traceroute also
// needs a raw ICMP socket (CAP_NET_RAW), and without one the rest runs.
func (m *Module) Check(context.Context) core.PrereqResult {
	if _, err := netdisc.DefaultRoute(m.proc); err != nil && errors.Is(err, os.ErrNotExist) {
		return core.Unavailable("cannot read the routing table: " + err.Error())
	}
	if c, err := icmp.ListenPacket("ip4:icmp", "0.0.0.0"); err == nil {
		c.Close()
		m.raw = true
	} else {
		m.raw = false
	}
	return core.Available()
}

func (m *Module) Start(ctx context.Context, env core.ModuleEnv) error {
	m.env = env
	var hops string
	if err := env.Store.DB().QueryRowContext(ctx, `SELECT new FROM net_path_change WHERE kind = 'hops'
		ORDER BY ts DESC LIMIT 1`).Scan(&hops); err == nil {
		m.lastHops = hops
	}
	if !m.raw {
		env.Logger.Warn("net-path: no traceroute (needs CAP_NET_RAW)")
		return nil
	}
	m.traceReq = make(chan struct{}, 1)
	ch, unsub := env.Bus.Subscribe("net.outage", 16)
	tctx, cancel := context.WithCancel(context.Background())
	m.unsub, m.stop, m.done = unsub, cancel, make(chan struct{})
	go func() {
		for ev := range ch {
			if ev.Data["open"] == false { // an outage just ended: has the path changed?
				select {
				case m.traceReq <- struct{}{}:
				default:
				}
			}
		}
	}()
	go m.tracer(tctx)
	return nil
}

func (m *Module) Stop(context.Context) error {
	if m.stop != nil {
		m.unsub()
		m.stop()
		<-m.done
		m.stop = nil
	}
	return nil
}

// tracer runs the traceroute at start, every traceEvery and when an outage
// ends, at most once a minute.
func (m *Module) tracer(ctx context.Context) {
	defer close(m.done)
	tick := time.NewTicker(m.traceEvery)
	defer tick.Stop()
	var last time.Time
	run := func() {
		if time.Since(last) < traceMinGap {
			return
		}
		last = time.Now()
		m.traceOnce(ctx)
	}
	run()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			run()
		case <-m.traceReq:
			run()
		}
	}
}

// traceOnce traces the path and records the hops when they changed.
// Unanswered hops are "*"; a trace with no answer at all (the line is down)
// records nothing.
func (m *Module) traceOnce(ctx context.Context) {
	tctx, cancel := context.WithTimeout(ctx, traceHops*traceWait+5*time.Second)
	defer cancel()
	hops, err := m.trace(tctx, traceDst)
	if err != nil {
		m.env.Logger.Warn("net-path: traceroute", "err", err)
		return
	}
	s := HopList(hops)
	if strings.Trim(s, "* ") == "" {
		return
	}
	m.mu.Lock()
	old := m.lastHops
	changed := s != old
	m.lastHops = s
	m.mu.Unlock()
	if !changed {
		return
	}
	ts := m.env.Clock.Now().UnixMilli()
	runID := m.runID(ctx) // not inside the batch: the store has one connection
	if err := m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		return insertChange(ctx, b, ts, "hops", "", old, s, runID)
	}); err != nil {
		m.env.Logger.Error("net-path: cannot save hops", "err", err)
	}
}

// HopList is the hops as text, "*" for no answer.
func HopList(hops []netip.Addr) string {
	out := make([]string, len(hops))
	for i, h := range hops {
		out[i] = "*"
		if h.IsValid() {
			out[i] = h.String()
		}
	}
	return strings.Join(out, " ")
}

func (m *Module) runID(ctx context.Context) any {
	if id := m.env.Store.ActiveRunID(ctx); id != 0 {
		return id
	}
	return nil
}

func insertChange(ctx context.Context, b *store.Batch, ts int64, kind, iface, old, new string, runID any) error {
	_, err := b.Tx().ExecContext(ctx, `INSERT INTO net_path_change(ts, kind, iface, old, new, run_id)
		VALUES (?, ?, ?, ?, ?, ?)`, ts, kind, iface, old, new, runID)
	return err
}

// linkState is this machine's link to the network.
type linkState struct {
	iface     string
	route     bool
	gateway   string
	carrier   bool
	operstate string
	speed     int // Mbit/s; 0 unknown
	addrs     string
}

func (l linkState) up() bool {
	return l.carrier && (l.operstate == "up" || l.operstate == "unknown")
}

func (l linkState) text() string {
	if !l.up() {
		return "down (" + l.operstate + ")"
	}
	if l.speed > 0 {
		return fmt.Sprintf("up %d Mbit/s", l.speed)
	}
	return "up"
}

func readTrim(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// readLink reads the default route and its interface. With no default
// route (DHCP lost it when the cable came out), the last interface is read.
func (m *Module) readLink(prevIface string) linkState {
	var l linkState
	if r, err := netdisc.DefaultRoute(m.proc); err == nil {
		l.iface, l.route, l.gateway = r.Iface, true, r.Gateway.String()
	} else {
		l.iface = prevIface
	}
	if l.iface == "" {
		return l
	}
	dir := filepath.Join(m.sys, "class/net", l.iface)
	l.carrier = readTrim(filepath.Join(dir, "carrier")) == "1"
	l.operstate = readTrim(filepath.Join(dir, "operstate"))
	if l.operstate == "" {
		l.operstate = "gone"
	}
	if n, err := strconv.Atoi(readTrim(filepath.Join(dir, "speed"))); err == nil && n > 0 {
		l.speed = n
	}
	l.addrs = strings.Join(m.ifaceAddrs(l.iface), " ")
	return l
}

// hostAddrs lists an interface's IPv4 addresses (fbmon runs in the host's
// network namespace in the network watch setup).
func hostAddrs(iface string) []string {
	ifc, err := net.InterfaceByName(iface)
	if err != nil {
		return nil
	}
	as, err := ifc.Addrs()
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range as {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() {
			out = append(out, p.String())
		}
	}
	slices.Sort(out)
	return out
}

// change is one net_path_change row.
type change struct{ kind, iface, old, new string }

// diff lists what changed between two link states.
func diff(a, b linkState) []change {
	var out []change
	if a.iface != b.iface || a.up() != b.up() || (b.up() && a.speed != b.speed) {
		old := a.text()
		if a.iface != b.iface && a.iface != "" {
			old = a.iface + " " + old
		}
		out = append(out, change{"link", b.iface, old, b.text()})
	}
	if a.addrs != b.addrs {
		out = append(out, change{"address", b.iface, a.addrs, b.addrs})
	}
	gw := func(l linkState) string {
		if !l.route {
			return "no default route"
		}
		return l.gateway
	}
	if gw(a) != gw(b) {
		out = append(out, change{"gateway", b.iface, gw(a), gw(b)})
	}
	return out
}

func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	now := m.env.Clock.Now()
	ts := now.UnixMilli()
	m.mu.Lock()
	prev, had := m.last, m.haveLast
	m.mu.Unlock()
	link := m.readLink(prev.iface)

	var pts []store.Point
	pt := func(name, unit string, v float64, labels map[string]string) {
		pts = append(pts, store.Point{Module: "net-path", Name: name, Unit: unit, Labels: labels, TS: ts, Value: v})
	}
	pt("path.route", "", b2f(link.route), nil)
	if link.iface != "" {
		l := map[string]string{"iface": link.iface}
		pt("link.up", "", b2f(link.up()), l)
		if link.up() && link.speed > 0 {
			pt("link.speed_mbit", "Mbit/s", float64(link.speed), l)
		}
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	add := func(p ...store.Point) {
		mu.Lock()
		pts = append(pts, p...)
		mu.Unlock()
	}
	for _, srv := range m.servers {
		addr := srv
		if srv == gatewayServer {
			addr = ""
			if link.route {
				addr = link.gateway
			}
		}
		for _, name := range m.names {
			wg.Add(1)
			go func() {
				defer wg.Done()
				l := map[string]string{"name": name, "server": srv}
				took, err := time.Duration(0), errNoServer
				if addr != "" {
					took, err = Resolve(ctx, addr, name, dnsTimeout)
				}
				if err != nil {
					add(store.Point{Module: "net-path", Name: "dns.fail", Labels: l, TS: ts, Value: 1})
					return
				}
				add(store.Point{Module: "net-path", Name: "dns.fail", Labels: l, TS: ts, Value: 0},
					store.Point{Module: "net-path", Name: "dns.ms", Unit: "ms", Labels: l, TS: ts, Value: msOf(took)})
			}()
		}
	}
	for _, target := range m.connect {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l := map[string]string{"target": target}
			took, err := Connect(ctx, target, connectTimeout)
			if err != nil {
				add(store.Point{Module: "net-path", Name: "connect.fail", Labels: l, TS: ts, Value: 1})
				return
			}
			add(store.Point{Module: "net-path", Name: "connect.fail", Labels: l, TS: ts, Value: 0},
				store.Point{Module: "net-path", Name: "connect.ms", Unit: "ms", Labels: l, TS: ts, Value: msOf(took)})
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}

	var changes []change
	if had {
		changes = diff(prev, link)
	}
	var runID any
	if len(changes) > 0 {
		runID = m.runID(ctx)
	}
	if err := m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		for _, p := range pts {
			if err := b.Point(p); err != nil {
				return err
			}
		}
		for _, c := range changes {
			if err := insertChange(ctx, b, ts, c.kind, c.iface, c.old, c.new, runID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, c := range changes {
		m.env.Logger.Info("net-path: "+c.kind+" changed", "iface", c.iface, "old", c.old, "new", c.new)
	}
	m.mu.Lock()
	m.last, m.haveLast = link, true
	m.mu.Unlock()
	return nil
}

var errNoServer = errors.New("no default gateway to ask")

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func msOf(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// Resolve asks server (an address, port 53 when none is given) for name's
// A record over UDP, without the system resolver's search domains, cache or
// /etc/hosts, and returns how long the answer took. A name with no address
// is an error.
func Resolve(ctx context.Context, server, name string, timeout time.Duration) (time.Duration, error) {
	if _, _, err := net.SplitHostPort(server); err != nil {
		server = net.JoinHostPort(server, "53")
	}
	qn, err := dnsmessage.NewName(strings.TrimSuffix(name, ".") + ".")
	if err != nil {
		return 0, err
	}
	id := uint16(time.Now().UnixNano())
	msg := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: id, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: qn, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}},
	}
	q, err := msg.Pack()
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	var d net.Dialer
	c, err := d.DialContext(ctx, "udp", server)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	if _, err := c.Write(q); err != nil {
		return 0, err
	}
	buf := make([]byte, 1500)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return 0, err
		}
		var p dnsmessage.Parser
		h, err := p.Start(buf[:n])
		if err != nil || h.ID != id || !h.Response {
			continue // not our answer
		}
		if h.RCode != dnsmessage.RCodeSuccess {
			return 0, fmt.Errorf("%s: %s", name, h.RCode)
		}
		if err := p.SkipAllQuestions(); err != nil {
			return 0, err
		}
		answers, err := p.AllAnswers()
		if err != nil {
			return 0, err
		}
		for _, a := range answers {
			if a.Header.Type == dnsmessage.TypeA {
				return time.Since(start), nil
			}
		}
		return 0, fmt.Errorf("%s: no address", name)
	}
}

// Connect opens a TCP connection to target (host:port) and closes it at
// once, without sending data; it returns how long the handshake took. A
// host name goes through the system resolver.
func Connect(ctx context.Context, target string, timeout time.Duration) (time.Duration, error) {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if _, err := netip.ParseAddr(host); err != nil { // a name: resolve first, time only the handshake
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return 0, err
		}
		host = ips[0].Unmap().String()
		for _, ip := range ips { // IPv4 first: many home lines have no IPv6 route
			if ip.Unmap().Is4() {
				host = ip.Unmap().String()
				break
			}
		}
	}
	var d net.Dialer
	start := time.Now()
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return 0, err
	}
	took := time.Since(start)
	c.Close()
	return took, nil
}
