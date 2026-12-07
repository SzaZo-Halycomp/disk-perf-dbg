// Package tcpstats is the tcp-stats module (SPEC §5.3): the TCP connections
// on the Firebird ports, seen from inside the Firebird container's network
// namespace. With netlink (SOCK_DIAG + TCP_INFO) it gets RTT, retransmits,
// unacked segments and queues per connection; without the privileges for
// that it falls back to /proc/<pid>/net/tcp (states and queues only). It
// also flags clients that have a main-port connection but no event (aux
// port) connection.
package tcpstats

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/docker"
	"fbmon/internal/hostnet"
	"fbmon/internal/modules/fblocks"
	"fbmon/internal/store"
)

// Module is the tcp-stats module.
type Module struct {
	dk        *docker.Client
	container string
	proc      string
	ports     []uint16
	portSet   map[uint16]bool
	rttMs     float64
	cfgErr    error

	env      core.ModuleEnv
	mode     string // "netlink" or "proc", decided by the last collect
	prevRetr map[string]uint32
	prevAt   time.Time
	warned   bool
}

// New returns the module. dk is nil when no docker socket is configured.
func New(cfg *core.Config, dk *docker.Client) *Module {
	mc, _ := cfg.Module("tcp-stats")
	m := &Module{dk: dk, proc: cfg.Host.Proc, rttMs: float64(mc.Int("rtt_ms", 50))}
	if cfg.Firebird != nil {
		m.container = cfg.Firebird.Container
	}
	m.ports, m.cfgErr = mc.Ports("ports", []uint16{3050, 8100})
	m.portSet = map[uint16]bool{}
	for _, p := range m.ports {
		m.portSet[p] = true
	}
	return m
}

func (*Module) Name() string  { return "tcp-stats" }
func (*Module) Group() string { return "network" }

func (m *Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title: "TCP connections",
		Description: fmt.Sprintf("Connections on ports %v inside the Firebird container's network namespace: RTT, retransmits, unacked, queues (netlink SOCK_DIAG; /proc fallback: states and queues only). Clients with a %d connection and no event connection.",
			m.ports, m.mainPort()),
		Metrics: []core.MetricInfo{
			{Name: "tcp.connections", Description: "established connections; label port"},
			{Name: "tcp.clients", Description: "distinct client addresses"},
			{Name: "tcp.rtt_avg_ms", Unit: "ms"}, {Name: "tcp.rtt_max_ms", Unit: "ms"},
			{Name: "tcp.client_rtt_ms", Unit: "ms", Description: "highest smoothed RTT per client (label ip)"},
			{Name: "tcp.retrans_s", Unit: "/s", Description: "retransmitted segments per second, all connections"},
			{Name: "tcp.client_retrans", Description: "retransmits per client in the interval (label ip; only when > 0)"},
			{Name: "tcp.unacked_max", Description: "most unacknowledged segments on one connection"},
			{Name: "tcp.sendq_max_bytes", Unit: "B"}, {Name: "tcp.recvq_max_bytes", Unit: "B"},
			{Name: "tcp.clients_without_events", Description: "clients connected to the main port without an event (aux port) connection"},
		},
		EventTables: []store.EventTable{{
			ID: "tcp-connections", Title: "TCP connections", Table: "tcp_conn", TSCol: "ts",
			Columns: []store.EventColumn{
				{Name: "ts", Title: "Time", Type: "time"},
				{Name: "client_ip", Title: "Client", Type: "text"},
				{Name: "client_port", Title: "Client port", Type: "number"},
				{Name: "server_port", Title: "Port", Type: "number"},
				{Name: "state", Title: "State", Type: "text"},
				{Name: "rtt_ms", Title: "RTT ms", Type: "number"},
				{Name: "rttvar_ms", Title: "RTT var", Type: "number"},
				{Name: "retrans", Title: "Retrans", Type: "number"},
				{Name: "unacked", Title: "Unacked", Type: "number"},
				{Name: "sendq", Title: "Send-Q", Type: "number"},
				{Name: "recvq", Title: "Recv-Q", Type: "number"},
			},
		}},
		DefaultLight:    30 * time.Second,
		DefaultDetailed: 5 * time.Second,
	}
}

func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE tcp_conn (ts INTEGER NOT NULL, client_ip TEXT, client_port INTEGER, server_port INTEGER,
			rtt_ms REAL, rttvar_ms REAL, retrans INTEGER, unacked INTEGER, sendq INTEGER, recvq INTEGER,
			state TEXT, run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX tcp_conn_ts ON tcp_conn(ts)`,
	}
}

func (m *Module) mainPort() uint16 {
	if len(m.ports) == 0 {
		return 0
	}
	return m.ports[0]
}

func (m *Module) Check(ctx context.Context) core.PrereqResult {
	if m.cfgErr != nil {
		return core.Unavailable("modules.tcp-stats." + m.cfgErr.Error())
	}
	if r := fblocks.CheckContainer(ctx, m.dk, m.container); !r.Available {
		return r
	}
	pid, err := m.pid(ctx)
	if err != nil {
		return core.Unavailable(err.Error())
	}
	if _, err := readNetlink(m.nsPath(pid), m.portSet); err == nil {
		return core.Available()
	} else if _, ferr := os.Stat(m.procTCP(pid, "tcp")); ferr == nil {
		return core.PrereqResult{Available: true, Reason: "fallback to /proc (states and queues only): " + err.Error() +
			" (needs pid: host, CAP_SYS_ADMIN and CAP_NET_ADMIN)"}
	}
	return core.Unavailable("cannot see the Firebird container's sockets: needs pid: host (or " + m.proc + " mounted) and CAP_SYS_ADMIN, CAP_NET_ADMIN")
}

func (m *Module) Start(_ context.Context, env core.ModuleEnv) error {
	m.env = env
	m.prevRetr, m.mode, m.warned = nil, "", false
	return nil
}

func (*Module) Stop(context.Context) error { return nil }
func (*Module) Rules() []core.Rule         { return nil }
func (*Module) ReportSection(context.Context, core.TimeRange) (core.Section, error) {
	return core.Section{}, nil
}

func (m *Module) pid(ctx context.Context) (int, error) {
	ct, err := m.dk.Inspect(ctx, m.container)
	if err != nil {
		return 0, err
	}
	if !ct.Running || ct.PID == 0 {
		return 0, fmt.Errorf("container %s is not running", m.container)
	}
	return ct.PID, nil
}

func (m *Module) nsPath(pid int) string { return hostnet.NSPath(m.proc, pid) }

func (m *Module) procTCP(pid int, file string) string {
	for _, root := range []string{"/proc", m.proc} {
		if root == "" {
			continue
		}
		p := filepath.Join(root, strconv.Itoa(pid), "net", file)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return filepath.Join("/proc", strconv.Itoa(pid), "net", file)
}

// read returns the connections, by netlink when possible.
func (m *Module) read(ctx context.Context) ([]Conn, error) {
	pid, err := m.pid(ctx)
	if err != nil {
		return nil, err
	}
	conns, nerr := readNetlink(m.nsPath(pid), m.portSet)
	if nerr == nil {
		m.mode = "netlink"
		return conns, nil
	}
	var all []Conn
	for _, f := range []string{"tcp", "tcp6"} {
		b, err := os.ReadFile(m.procTCP(pid, f))
		if err != nil {
			if f == "tcp6" && os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("netlink: %v; /proc: %w", nerr, err)
		}
		c, err := ParseProcNetTCP(string(b), m.portSet)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		all = append(all, c...)
	}
	if !m.warned {
		m.env.Logger.Warn("netlink unavailable, using /proc (no RTT or retransmits)", "err", nerr)
		m.warned = true
	}
	m.mode = "proc"
	return all, nil
}

// Summary is what one sample says about the connections.
type Summary struct {
	Established    map[uint16]int
	Clients        []string // sorted
	RttAvg, RttMax float64
	ClientRtt      map[string]float64
	Retrans        uint32            // new retransmits since the previous sample
	ClientRetrans  map[string]uint32 // the same per client
	UnackedMax     uint32
	SendQMax       uint32
	RecvQMax       uint32
	WithoutEvents  []string          // clients on the main port without an aux connection
	RetransByConn  map[string]uint32 // retransmit totals, for the next sample
	NotableConns   []Conn
}

// Summarize computes the sample. prev holds each connection's retransmit
// total from the previous sample (nil on the first one: no deltas then).
// A connection's row is notable when it retransmitted, has queued or
// unacked data, or an RTT over rttMs.
func Summarize(conns []Conn, prev map[string]uint32, mainPort uint16, ports []uint16, rttMs float64) Summary {
	s := Summary{Established: map[uint16]int{}, ClientRtt: map[string]float64{}, ClientRetrans: map[string]uint32{},
		RetransByConn: map[string]uint32{}}
	clients := map[string]bool{}
	onMain, onAux := map[string]bool{}, map[string]bool{}
	var rttSum float64
	var rttN int
	for _, c := range conns {
		ip := c.Client.String()
		s.RetransByConn[c.Key()] = c.Retrans
		if c.State != "ESTABLISHED" {
			continue
		}
		s.Established[c.ServerPort]++
		clients[ip] = true
		if c.ServerPort == mainPort {
			onMain[ip] = true
		} else {
			onAux[ip] = true
		}
		var delta uint32
		if prev != nil {
			if p, ok := prev[c.Key()]; ok && c.Retrans >= p {
				delta = c.Retrans - p
			} else if !ok {
				delta = c.Retrans // a new connection: all of its retransmits are new
			}
		}
		s.Retrans += delta
		if delta > 0 {
			s.ClientRetrans[ip] += delta
		}
		if c.HasInfo {
			rttSum += c.RttMs
			rttN++
			if c.RttMs > s.RttMax {
				s.RttMax = c.RttMs
			}
			if c.RttMs > s.ClientRtt[ip] {
				s.ClientRtt[ip] = c.RttMs
			}
		}
		s.UnackedMax = max(s.UnackedMax, c.Unacked)
		s.SendQMax = max(s.SendQMax, c.SendQ)
		s.RecvQMax = max(s.RecvQMax, c.RecvQ)
		if delta > 0 || c.Unacked > 0 || c.SendQ > 0 || c.RecvQ > 0 || (c.HasInfo && c.RttMs > rttMs) {
			s.NotableConns = append(s.NotableConns, c)
		}
	}
	if rttN > 0 {
		s.RttAvg = rttSum / float64(rttN)
	}
	for ip := range clients {
		s.Clients = append(s.Clients, ip)
	}
	sort.Strings(s.Clients)
	if len(ports) > 1 {
		for _, ip := range s.Clients {
			if onMain[ip] && !onAux[ip] {
				s.WithoutEvents = append(s.WithoutEvents, ip)
			}
		}
	}
	return s
}

func (m *Module) Collect(ctx context.Context, profile core.Profile) error {
	conns, err := m.read(ctx)
	if err != nil {
		return err
	}
	now := m.env.Clock.Now()
	ts := now.UnixMilli()
	s := Summarize(conns, m.prevRetr, m.mainPort(), m.ports, m.rttMs)
	dt := now.Sub(m.prevAt).Seconds()
	first := m.prevRetr == nil
	m.prevRetr, m.prevAt = s.RetransByConn, now
	netlink := m.mode == "netlink"

	var pts []store.Point
	pt := func(name, unit string, v float64, labels map[string]string) {
		pts = append(pts, store.Point{Module: "tcp-stats", Name: name, Unit: unit, Labels: labels, TS: ts, Value: v})
	}
	for _, p := range m.ports {
		pt("tcp.connections", "", float64(s.Established[p]), map[string]string{"port": strconv.Itoa(int(p))})
	}
	pt("tcp.clients", "", float64(len(s.Clients)), nil)
	pt("tcp.sendq_max_bytes", "B", float64(s.SendQMax), nil)
	pt("tcp.recvq_max_bytes", "B", float64(s.RecvQMax), nil)
	if len(m.ports) > 1 {
		pt("tcp.clients_without_events", "", float64(len(s.WithoutEvents)), nil)
	}
	if netlink {
		pt("tcp.unacked_max", "", float64(s.UnackedMax), nil)
		if s.RttMax > 0 {
			pt("tcp.rtt_avg_ms", "ms", s.RttAvg, nil)
			pt("tcp.rtt_max_ms", "ms", s.RttMax, nil)
		}
		for ip, v := range s.ClientRtt {
			pt("tcp.client_rtt_ms", "ms", v, map[string]string{"ip": ip})
		}
		if !first && dt > 0 {
			pt("tcp.retrans_s", "/s", float64(s.Retrans)/dt, nil)
			for ip, v := range s.ClientRetrans {
				pt("tcp.client_retrans", "", float64(v), map[string]string{"ip": ip})
			}
		}
	}

	// light: only connections with something to see; detailed: all of them
	rows := s.NotableConns
	if profile == core.ProfileDetailed {
		rows = conns
	}
	var runID any
	if len(rows) > 0 {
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
		for _, c := range rows {
			var rtt, rttvar, retr, unacked any
			if c.HasInfo {
				rtt, rttvar, retr, unacked = c.RttMs, c.RttvarMs, c.Retrans, c.Unacked
			}
			if _, err := b.Tx().ExecContext(ctx, `INSERT INTO tcp_conn(ts, client_ip, client_port, server_port,
				rtt_ms, rttvar_ms, retrans, unacked, sendq, recvq, state, run_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ts, c.Client.String(), c.ClientPort, c.ServerPort, rtt, rttvar, retr, unacked, c.SendQ, c.RecvQ, c.State, runID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// An empty list too: the clients that left must not be pinged any more.
	m.env.Bus.Publish(core.Event{Topic: "clients.seen", TS: ts, Module: "tcp-stats",
		Data: map[string]any{"ips": s.Clients}})
	if s.Retrans > 0 && !first {
		m.env.Bus.Publish(core.Event{Topic: "tcp.retrans", TS: ts, Module: "tcp-stats",
			Data: map[string]any{"retrans": s.Retrans, "clients": s.ClientRetrans}})
	}
	return nil
}
