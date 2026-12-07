package tcpstats

import (
	"context"
	"net/netip"
	"os"
	"reflect"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/docker"
	"fbmon/internal/firebird"
	"fbmon/internal/modules/modtest"
)

var ports = map[uint16]bool{3050: true, 8100: true}

// The real /proc/<pid>/net/tcp of the dev Firebird 5 container with two
// client connections (fbmon's pool and its trace service connection).
func TestParseProcNetTCP(t *testing.T) {
	b, err := os.ReadFile("../../../testdata/firebird/proc_net_tcp.txt")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseProcNetTCP(string(b), ports)
	if err != nil {
		t.Fatal(err)
	}
	gw := netip.MustParseAddr("192.168.0.1")
	want := []Conn{
		{Client: gw, ClientPort: 38084, ServerPort: 3050, State: "ESTABLISHED"},
		{Client: gw, ClientPort: 38056, ServerPort: 3050, State: "ESTABLISHED"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("\n got %+v\nwant %+v", got, want)
	}
	b6, _ := os.ReadFile("../../../testdata/firebird/proc_net_tcp6.txt")
	if c, err := ParseProcNetTCP(string(b6), ports); err != nil || len(c) != 0 {
		t.Errorf("tcp6 (header only): %v %v", c, err)
	}
}

func TestParseProcNetTCPQueuesAndV6(t *testing.T) {
	text := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 0200A8C0:0BEA 0500000A:C350 01 00001F40:00000010 01:00000014 00000003     0        0 1 1\n" +
		"   1: 0200A8C0:1FA4 0500000A:C351 08 00000000:00000000 00:00000000 00000000     0        0 2 1\n" +
		"   2: 0200A8C0:01BB 0500000A:C352 01 00000000:00000000 00:00000000 00000000     0        0 3 1\n"
	got, err := ParseProcNetTCP(text, ports)
	if err != nil {
		t.Fatal(err)
	}
	cli := netip.MustParseAddr("10.0.0.5")
	want := []Conn{
		{Client: cli, ClientPort: 50000, ServerPort: 3050, State: "ESTABLISHED", SendQ: 8000, RecvQ: 16},
		{Client: cli, ClientPort: 50001, ServerPort: 8100, State: "CLOSE_WAIT"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("\n got %+v\nwant %+v", got, want)
	}
	// IPv6 ::ffff:10.0.0.5 and fd00::5, words in little-endian order
	v6 := "  sl  local_address rem_address st\n" +
		"   0: 0000000000000000FFFF00000200A8C0:0BEA 0000000000000000FFFF00000500000A:C350 01 00000000:00000000 00:0 0\n" +
		"   1: 000000FD000000000000000001000000:0BEA 000000FD000000000000000005000000:C351 01 00000000:00000000 00:0 0\n"
	got, err = ParseProcNetTCP(v6, ports)
	if err != nil || len(got) != 2 || got[0].Client != cli || got[1].Client.String() != "fd00::5" {
		t.Errorf("v6: %+v %v", got, err)
	}
	if _, err := ParseProcNetTCP("   0: zz:0BEA 0500000A:C350 01 0:0\n", ports); err == nil {
		t.Error("garbage parsed")
	}
}

func conn(ip string, cport, sport uint16, rtt float64, retrans, unacked, sendq uint32) Conn {
	return Conn{Client: netip.MustParseAddr(ip), ClientPort: cport, ServerPort: sport, State: "ESTABLISHED",
		HasInfo: true, RttMs: rtt, Retrans: retrans, Unacked: unacked, SendQ: sendq}
}

func TestSummarize(t *testing.T) {
	first := []Conn{
		conn("10.0.0.5", 50000, 3050, 0.4, 2, 0, 0),
		conn("10.0.0.5", 50001, 8100, 0.5, 0, 0, 0),
		conn("10.0.0.6", 50002, 3050, 1.0, 0, 0, 0), // no event connection
		{Client: netip.MustParseAddr("10.0.0.7"), ClientPort: 1, ServerPort: 3050, State: "TIME_WAIT"},
	}
	s := Summarize(first, nil, 3050, []uint16{3050, 8100}, 50)
	if s.Retrans != 0 || len(s.NotableConns) != 0 {
		t.Errorf("first sample: retrans %d notable %d", s.Retrans, len(s.NotableConns))
	}
	if !reflect.DeepEqual(s.Clients, []string{"10.0.0.5", "10.0.0.6"}) || !reflect.DeepEqual(s.WithoutEvents, []string{"10.0.0.6"}) ||
		s.Established[3050] != 2 || s.Established[8100] != 1 || s.RttMax != 1.0 || !modtest.Near(s.RttAvg, 0.633, 0.001) {
		t.Errorf("summary %+v", s)
	}
	second := []Conn{
		conn("10.0.0.5", 50000, 3050, 0.4, 5, 0, 0), // +3 retransmits
		conn("10.0.0.5", 50001, 8100, 0.5, 0, 0, 0),
		conn("10.0.0.6", 50002, 3050, 180, 0, 4, 12000), // slow, data stuck
		conn("10.0.0.8", 50010, 3050, 0.3, 1, 0, 0),     // new, retransmitted once
	}
	s = Summarize(second, s.RetransByConn, 3050, []uint16{3050, 8100}, 50)
	if s.Retrans != 4 || s.ClientRetrans["10.0.0.5"] != 3 || s.ClientRetrans["10.0.0.8"] != 1 ||
		s.UnackedMax != 4 || s.SendQMax != 12000 || s.ClientRtt["10.0.0.6"] != 180 || len(s.NotableConns) != 3 {
		t.Errorf("second sample %+v", s)
	}
	// A connection whose counter went back (re-used port) does not go negative.
	third := []Conn{conn("10.0.0.5", 50000, 3050, 0.4, 1, 0, 0)}
	if s = Summarize(third, s.RetransByConn, 3050, []uint16{3050, 8100}, 50); s.Retrans != 0 {
		t.Errorf("counter reset: %d", s.Retrans)
	}
	// with one port there is no event check
	if s = Summarize(first, nil, 3050, []uint16{3050}, 50); s.WithoutEvents != nil {
		t.Errorf("events check with one port: %v", s.WithoutEvents)
	}
}

// TestLive reads the dev Firebird container's connections through netlink
// (make test-net: pid host, CAP_SYS_ADMIN, CAP_NET_ADMIN, docker.sock).
func TestLive(t *testing.T) {
	container := os.Getenv("FBMON_TEST_DOCKER_CONTAINER")
	if container == "" || os.Getenv("FBMON_TEST_NET_IFACE") == "" {
		t.Skip("set FBMON_TEST_DOCKER_CONTAINER and FBMON_TEST_NET_IFACE (make test-net)")
	}
	cfg := modtest.LiveFirebird(t, "host:\n  proc: /proc\n")
	cfg.Firebird.Container = container
	dk := docker.New("/var/run/docker.sock")
	m := New(cfg, dk)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if r := m.Check(ctx); !r.Available || r.Reason != "" {
		t.Fatalf("check: %+v", r)
	}
	fb := firebird.NewClient(cfg)
	defer fb.Close()
	app, err := fb.OpenOther(cfg.Firebird.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	env := modtest.Env(t, m, cfg, core.SystemClock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	ch, unsub := env.Bus.Subscribe("clients.", 4)
	defer unsub()
	if err := m.Collect(ctx, core.ProfileDetailed); err != nil {
		t.Fatal(err)
	}
	if m.mode != "netlink" {
		t.Fatalf("mode %q", m.mode)
	}
	var n, withRtt int
	env.Store.DB().QueryRow(`SELECT COUNT(*), COUNT(rtt_ms) FROM tcp_conn WHERE state = 'ESTABLISHED' AND server_port = 3050`).Scan(&n, &withRtt)
	if n < 1 || withRtt != n {
		t.Errorf("%d connections, %d with RTT", n, withRtt)
	}
	latest := modtest.Latest(t, env.Store, "tcp.rtt_max_ms")
	if latest["{}"] <= 0 || latest["{}"] > 50 {
		t.Errorf("rtt on a local bridge: %v", latest)
	}
	select {
	case ev := <-ch:
		if ips, _ := ev.Data["ips"].([]string); len(ips) == 0 {
			t.Errorf("clients.seen %+v", ev)
		}
	default:
		t.Error("no clients.seen event")
	}
	t.Logf("%d connections, rtt max %.3f ms", n, latest["{}"])
}
