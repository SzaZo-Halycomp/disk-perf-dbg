package netdisc

import (
	"net/netip"
	"testing"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

const proc = "../../testdata/proc"

func TestDefaultRoute(t *testing.T) {
	rt, err := DefaultRoute(proc)
	if err != nil {
		t.Fatal(err)
	}
	// two default routes: eno1 (metric 100) beats wlan0 (600)
	if rt.Iface != "eno1" || rt.Gateway != netip.MustParseAddr("192.168.201.1") {
		t.Errorf("route = %+v", rt)
	}
}

func TestNeighbours(t *testing.T) {
	nb, err := Neighbours(proc, "eno1")
	if err != nil {
		t.Fatal(err)
	}
	// incomplete (flags 0x0), zero MAC and other interfaces are left out
	if len(nb) != 2 || nb[0].Addr.String() != "192.168.201.1" || nb[1].Addr.String() != "192.168.201.40" {
		t.Errorf("neighbours = %+v", nb)
	}
}

func TestISPHop(t *testing.T) {
	a := netip.MustParseAddr
	hops := []netip.Addr{a("192.168.201.1"), {}, a("10.0.0.1"), a("100.64.3.1"), a("84.1.2.3")}
	if h, ok := ISPHop(hops); !ok || h != a("100.64.3.1") {
		t.Errorf("ISP hop = %v %v (CGNAT is the ISP's side)", h, ok)
	}
	if _, ok := ISPHop([]netip.Addr{a("192.168.1.1"), {}}); ok {
		t.Error("ISP hop found in a private-only path")
	}
}

func TestMatchReply(t *testing.T) {
	echo := func(id, seq int) []byte {
		b, _ := (&icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{ID: id, Seq: seq}}).Marshal(nil)
		return b
	}
	quote := func(id, seq int) []byte { // a time-exceeded quotes the IP header + 8 bytes
		ip := make([]byte, 20)
		ip[0] = 0x45
		return append(ip, echo(id, seq)[:8]...)
	}
	te, _ := (&icmp.Message{Type: ipv4.ICMPTypeTimeExceeded, Body: &icmp.TimeExceeded{Data: quote(7, 3)}}).Marshal(nil)
	if r, ok := matchReply(te, 7, 3); !ok || r {
		t.Errorf("time exceeded: reached=%v ok=%v", r, ok)
	}
	if _, ok := matchReply(te, 8, 3); ok {
		t.Error("another trace's time exceeded matched")
	}
	rep, _ := (&icmp.Message{Type: ipv4.ICMPTypeEchoReply, Body: &icmp.Echo{ID: 7, Seq: 5}}).Marshal(nil)
	if r, ok := matchReply(rep, 7, 5); !ok || !r {
		t.Errorf("echo reply: reached=%v ok=%v", r, ok)
	}
	if _, ok := matchReply(rep, 7, 4); ok {
		t.Error("an older reply matched")
	}
}
