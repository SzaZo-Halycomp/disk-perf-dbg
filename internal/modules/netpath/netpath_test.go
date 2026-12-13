package netpath

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"fbmon/internal/modules/modtest"
)

// fakeDNS answers A queries on 127.0.0.1: example.com with an address,
// every other name with NXDOMAIN.
func fakeDNS(t *testing.T) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var q dnsmessage.Message
			if q.Unpack(buf[:n]) != nil || len(q.Questions) != 1 {
				continue
			}
			r := dnsmessage.Message{Header: dnsmessage.Header{ID: q.ID, Response: true, RCode: dnsmessage.RCodeNameError},
				Questions: q.Questions}
			if q.Questions[0].Name.String() == "example.com." {
				r.RCode = dnsmessage.RCodeSuccess
				r.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
					Body:   &dnsmessage.AResource{A: [4]byte{192, 0, 2, 10}},
				}}
			}
			out, _ := r.Pack()
			pc.WriteTo(out, from)
		}
	}()
	return pc.LocalAddr().String()
}

func TestResolve(t *testing.T) {
	srv := fakeDNS(t)
	ctx := context.Background()
	if _, err := Resolve(ctx, srv, "example.com", time.Second); err != nil {
		t.Errorf("example.com: %v", err)
	}
	if _, err := Resolve(ctx, srv, "nothing.example", time.Second); err == nil {
		t.Error("NXDOMAIN resolved")
	}
	// a server that does not answer: the timeout
	pc, _ := net.ListenPacket("udp", "127.0.0.1:0")
	defer pc.Close()
	start := time.Now()
	if _, err := Resolve(ctx, pc.LocalAddr().String(), "example.com", 200*time.Millisecond); err == nil || time.Since(start) > time.Second {
		t.Errorf("silent server: %v after %v", err, time.Since(start))
	}
}

func TestConnect(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if _, err := Connect(context.Background(), addr, time.Second); err != nil {
		t.Errorf("open port: %v", err)
	}
	ln.Close()
	if _, err := Connect(context.Background(), addr, time.Second); err == nil {
		t.Error("closed port connected")
	}
}

const routeHeader = "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n"

// writeLink sets the interface's carrier, operstate and speed in a sysfs copy.
func writeLink(t *testing.T, sys, iface, carrier, oper, speed string) {
	modtest.WriteFile(t, sys, "class/net/"+iface+"/carrier", carrier+"\n")
	modtest.WriteFile(t, sys, "class/net/"+iface+"/operstate", oper+"\n")
	modtest.WriteFile(t, sys, "class/net/"+iface+"/speed", speed+"\n")
}

// The link and the default route come from /proc and /sys; pulling the
// cable (carrier 0, DHCP drops the route) is a link and a gateway change.
func TestCollectLink(t *testing.T) {
	proc, sys := t.TempDir(), t.TempDir()
	// gateway 127.0.0.1: nothing answers DNS there, whatever network the test runs on
	modtest.WriteFile(t, proc, "1/net/route", routeHeader+"eno1\t00000000\t0100007F\t0003\t0\t0\t100\t00000000\t0\t0\t0\n")
	writeLink(t, sys, "eno1", "1", "up", "1000")
	dns := fakeDNS(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg := modtest.Config(t, fmt.Sprintf(`host: {proc: %q, sys: %q}
modules:
  net-path: {connect: [%q, "127.0.0.1:1"], dns: {names: [example.com], servers: [%q, gateway]}}
`, proc, sys, ln.Addr().String(), dns))
	m := New(cfg)
	m.ifaceAddrs = func(string) []string { return []string{"192.168.1.20/24"} }
	clock := modtest.NewClock(time.Unix(1000, 0))
	m.env = modtest.Env(t, m, cfg, clock)
	ctx := context.Background()
	if err := m.Collect(ctx, ""); err != nil {
		t.Fatal(err)
	}
	st := m.env.Store
	up := modtest.Latest(t, st, "link.up")
	if up[`{"iface":"eno1"}`] != 1 {
		t.Errorf("link.up %v", up)
	}
	fails := modtest.Latest(t, st, "dns.fail")
	if fails[fmt.Sprintf(`{"name":"example.com","server":%q}`, dns)] != 0 {
		t.Errorf("dns.fail %v", fails)
	}
	if fails[`{"name":"example.com","server":"gateway"}`] != 1 {
		t.Errorf("dns via gateway %v", fails)
	}
	cf := modtest.Latest(t, st, "connect.fail")
	if cf[fmt.Sprintf(`{"target":%q}`, ln.Addr().String())] != 0 || cf[`{"target":"127.0.0.1:1"}`] != 1 {
		t.Errorf("connect.fail %v", cf)
	}

	// cable out: carrier 0, no default route
	writeLink(t, sys, "eno1", "0", "down", "-1")
	if err := os.WriteFile(filepath.Join(proc, "1/net/route"), []byte(routeHeader), 0o644); err != nil {
		t.Fatal(err)
	}
	clock.Advance(10 * time.Second)
	if err := m.Collect(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if up := modtest.Latest(t, st, "link.up"); up[`{"iface":"eno1"}`] != 0 {
		t.Errorf("link.up after unplug %v", up)
	}
	rows, err := st.DB().Query(`SELECT kind, iface, old, new FROM net_path_change ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var k, i, o, n string
		rows.Scan(&k, &i, &o, &n)
		got = append(got, k+" "+i+": "+o+" → "+n)
	}
	if len(got) != 2 || got[0] != "link eno1: up 1000 Mbit/s → down (down)" || got[1] != "gateway eno1: 127.0.0.1 → no default route" {
		t.Errorf("changes %q", got)
	}
}

// The traceroute's hops are saved at the first trace and when they change;
// a trace with no answer (line down) is not a change.
func TestTraceHops(t *testing.T) {
	cfg := modtest.Config(t, "")
	m := New(cfg)
	m.env = modtest.Env(t, m, cfg, modtest.NewClock(time.Unix(1000, 0)))
	var hops []netip.Addr
	m.trace = func(context.Context, netip.Addr) ([]netip.Addr, error) { return hops, nil }
	a := netip.MustParseAddr
	ctx := context.Background()
	steps := [][]netip.Addr{
		{a("192.168.1.1"), a("100.64.0.1"), {}, a("1.1.1.1")},
		{a("192.168.1.1"), a("100.64.0.1"), {}, a("1.1.1.1")},
		{{}, {}, {}},
		{a("192.168.1.1"), a("100.64.9.9"), a("1.1.1.1")},
	}
	for _, h := range steps {
		hops = h
		m.traceOnce(ctx)
	}
	rows, err := m.env.Store.DB().Query(`SELECT old, new FROM net_path_change WHERE kind = 'hops' ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got [][2]string
	for rows.Next() {
		var o, n string
		rows.Scan(&o, &n)
		got = append(got, [2]string{o, n})
	}
	want := [][2]string{
		{"", "192.168.1.1 100.64.0.1 * 1.1.1.1"},
		{"192.168.1.1 100.64.0.1 * 1.1.1.1", "192.168.1.1 100.64.9.9 1.1.1.1"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("hops %q", got)
	}
}

// TestLive runs on this host's real link, router and internet (make test-net:
// host network, CAP_NET_RAW).
func TestLive(t *testing.T) {
	if os.Getenv("FBMON_TEST_NET_IFACE") == "" {
		t.Skip("make test-net")
	}
	cfg := modtest.Config(t, "host: {proc: /proc, sys: /sys}\n")
	m := New(cfg)
	ctx := context.Background()
	if r := m.Check(ctx); !r.Available || !m.raw {
		t.Fatalf("check %+v raw %v", r, m.raw)
	}
	m.env = modtest.Env(t, m, cfg, modtest.NewClock(time.Now()))
	if err := m.Collect(ctx, ""); err != nil {
		t.Fatal(err)
	}
	st := m.env.Store
	for name, want := range map[string]map[string]float64{
		"path.route":   {"{}": 1},
		"dns.fail":     {`{"name":"example.com","server":"1.1.1.1"}`: 0},
		"connect.fail": {`{"target":"1.1.1.1:443"}`: 0},
	} {
		got := modtest.Latest(t, st, name)
		for k, v := range want {
			if g, ok := got[k]; !ok || g != v {
				t.Errorf("%s %s = %v (have %v)", name, k, g, got)
			}
		}
	}
	up := modtest.Latest(t, st, "link.up")
	t.Logf("link.up %v, dns.ms %v, connect.ms %v", up, modtest.Latest(t, st, "dns.ms"), modtest.Latest(t, st, "connect.ms"))
	m.traceOnce(ctx)
	var hops string
	if err := st.DB().QueryRow(`SELECT new FROM net_path_change WHERE kind = 'hops'`).Scan(&hops); err != nil {
		t.Fatal(err)
	}
	t.Logf("hops %s", hops)
}
