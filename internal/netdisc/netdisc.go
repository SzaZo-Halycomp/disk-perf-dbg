// Package netdisc finds the path out of the network for network watch
// (ADR 007): the default gateway and this machine's neighbours from the
// host's /proc, and the hops after the router by traceroute. It only reads
// tables the kernel already has and sends TTL-limited echoes to one
// address: no scanning (SPEC §10 rule 8).
package netdisc

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"

	"fbmon/internal/core"
)

// Route is the default route.
type Route struct {
	Iface   string     `json:"iface"`
	Gateway netip.Addr `json:"gateway"`
}

// procNet is /proc/1/net under proc: pid 1's network namespace is the
// host's even when fbmon runs in a container with /proc mounted at
// /host/proc; without it, fbmon's own (host network mode).
func procNet(proc, name string) string {
	if p := filepath.Join(proc, "1", "net", name); fileExists(p) {
		return p
	}
	return filepath.Join(proc, "net", name)
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// DefaultRoute reads the IPv4 default route from <proc>/1/net/route; the
// one with the lowest metric wins.
func DefaultRoute(proc string) (Route, error) {
	path := procNet(proc, "route")
	f, err := os.Open(path)
	if err != nil {
		return Route{}, err
	}
	defer f.Close()
	best, bestMetric := Route{}, -1
	sc := bufio.NewScanner(f)
	for n := 0; sc.Scan(); n++ {
		fl := strings.Fields(sc.Text())
		if n == 0 || len(fl) < 8 || fl[1] != "00000000" || fl[7] != "00000000" {
			continue // header, or not 0.0.0.0/0
		}
		flags, err1 := strconv.ParseUint(fl[3], 16, 32)
		metric, err2 := strconv.Atoi(fl[6])
		gw, err3 := hexAddr(fl[2])
		if err1 != nil || err2 != nil || err3 != nil || flags&0x3 != 0x3 { // RTF_UP|RTF_GATEWAY
			continue
		}
		if bestMetric < 0 || metric < bestMetric {
			best, bestMetric = Route{Iface: fl[0], Gateway: gw}, metric
		}
	}
	if err := sc.Err(); err != nil {
		return Route{}, err
	}
	if bestMetric < 0 {
		return Route{}, fmt.Errorf("%s: no default route", path)
	}
	return best, nil
}

// hexAddr decodes the kernel's little-endian hex IPv4 address.
func hexAddr(s string) (netip.Addr, error) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 4 {
		return netip.Addr{}, fmt.Errorf("bad address %q", s)
	}
	var a [4]byte
	binary.BigEndian.PutUint32(a[:], binary.LittleEndian.Uint32(b))
	return netip.AddrFrom4(a), nil
}

// Neighbour is an entry of the host's neighbour (ARP) table.
type Neighbour struct {
	Addr  netip.Addr `json:"addr"`
	MAC   string     `json:"mac"`
	Iface string     `json:"iface"`
}

// Neighbours reads the complete entries of <proc>/1/net/arp on iface ("" =
// all interfaces).
func Neighbours(proc, iface string) ([]Neighbour, error) {
	f, err := os.Open(procNet(proc, "arp"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Neighbour
	sc := bufio.NewScanner(f)
	for n := 0; sc.Scan(); n++ {
		fl := strings.Fields(sc.Text())
		if n == 0 || len(fl) < 6 {
			continue
		}
		a, err := netip.ParseAddr(fl[0])
		flags, ferr := strconv.ParseUint(strings.TrimPrefix(fl[2], "0x"), 16, 32)
		if err != nil || ferr != nil || flags&0x2 == 0 || fl[3] == "00:00:00:00:00:00" { // ATF_COM: resolved
			continue
		}
		if iface != "" && fl[5] != iface {
			continue
		}
		out = append(out, Neighbour{Addr: a, MAC: fl[3], Iface: fl[5]})
	}
	return out, sc.Err()
}

// Public reports whether an address is outside the home network: not
// private, loopback or link-local. Carrier-grade NAT (100.64.0.0/10) is the
// ISP's side, so it counts as public here.
func Public(a netip.Addr) bool {
	return a.IsValid() && !a.IsPrivate() && !a.IsLoopback() && !a.IsLinkLocalUnicast() && !a.IsUnspecified()
}

// ISPHop is the first public hop of a traceroute: the ISP's side of the
// line. Hops that did not answer are invalid addresses and skipped.
func ISPHop(hops []netip.Addr) (netip.Addr, bool) {
	for _, h := range hops {
		if Public(h) {
			return h, true
		}
	}
	return netip.Addr{}, false
}

// ErrNoRawSocket means the traceroute cannot run: TTL-exceeded replies come
// only to a raw ICMP socket (CAP_NET_RAW).
var ErrNoRawSocket = errors.New("traceroute needs a raw ICMP socket (CAP_NET_RAW)")

// Trace sends one ICMP echo per TTL from 1 to maxHops towards dst and
// returns the address that answered each hop (invalid when none did within
// wait). It stops at dst.
func Trace(ctx context.Context, dst netip.Addr, maxHops int, wait time.Duration) ([]netip.Addr, error) {
	c, err := icmp.ListenPacket("ip4:icmp", "0.0.0.0")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoRawSocket, err)
	}
	defer c.Close()
	pc := c.IPv4PacketConn()
	id := int(rand.Uint32() & 0xffff)
	var hops []netip.Addr
	buf := make([]byte, 1500)
	for ttl := 1; ttl <= maxHops; ttl++ {
		if ctx.Err() != nil {
			return hops, ctx.Err()
		}
		if err := pc.SetTTL(ttl); err != nil {
			return hops, err
		}
		msg := icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{ID: id, Seq: ttl, Data: []byte("fbmon-trace")}}
		b, err := msg.Marshal(nil)
		if err != nil {
			return hops, err
		}
		if _, err := c.WriteTo(b, &net.IPAddr{IP: dst.AsSlice()}); err != nil {
			return hops, err
		}
		hop, reached := netip.Addr{}, false
		deadline := time.Now().Add(wait)
		for time.Now().Before(deadline) {
			if err := c.SetReadDeadline(deadline); err != nil {
				return hops, err
			}
			n, from, err := c.ReadFrom(buf)
			if err != nil {
				break // timeout: no answer from this hop
			}
			at, ok := netip.AddrFromSlice(from.(*net.IPAddr).IP)
			if !ok {
				continue
			}
			if r, ok := matchReply(buf[:n], id, ttl); ok {
				hop, reached = at.Unmap(), r
				break
			}
		}
		hops = append(hops, hop)
		if reached {
			break
		}
	}
	return hops, nil
}

// matchReply reports whether an ICMP message answers our echo with seq:
// an echo reply (reached) or a time-exceeded quoting our echo.
func matchReply(b []byte, id, seq int) (reached, ok bool) {
	m, err := icmp.ParseMessage(1, b)
	if err != nil {
		return false, false
	}
	switch m.Type {
	case ipv4.ICMPTypeEchoReply:
		e, _ := m.Body.(*icmp.Echo)
		return true, e != nil && e.ID == id && e.Seq == seq
	case ipv4.ICMPTypeTimeExceeded:
		te, _ := m.Body.(*icmp.TimeExceeded)
		if te == nil || len(te.Data) < 20 {
			return false, false
		}
		ihl := int(te.Data[0]&0x0f) * 4
		q := te.Data[min(ihl, len(te.Data)):]
		if len(q) < 8 || q[0] != byte(ipv4.ICMPTypeEcho) {
			return false, false
		}
		return false, int(binary.BigEndian.Uint16(q[4:6])) == id && int(binary.BigEndian.Uint16(q[6:8])) == seq
	}
	return false, false
}

// Public targets every network watch starts with: two big anycast resolvers
// on different networks.
var publicTargets = []core.NetTarget{
	{Addr: "1.1.1.1", Name: "Cloudflare 1.1.1.1", Layer: core.LayerInternet},
	{Addr: "8.8.8.8", Name: "Google 8.8.8.8", Layer: core.LayerInternet},
}

// PublicTargets returns the public targets every network watch starts with.
func PublicTargets() []core.NetTarget { return slices.Clone(publicTargets) }

// Found is what discovery saw.
type Found struct {
	At         int64            `json:"at,omitempty"` // epoch ms, set by the caller
	Route      Route            `json:"route"`
	RouteErr   string           `json:"route_err,omitempty"`
	Hops       []netip.Addr     `json:"hops"`
	TraceErr   string           `json:"trace_err,omitempty"`
	Neighbours []Neighbour      `json:"neighbours"`
	Targets    []core.NetTarget `json:"targets"` // the router, the ISP hop and the public targets
}

// Discover finds the router, the ISP hop (a traceroute towards the first
// public target) and the neighbours on the default route's interface.
func Discover(ctx context.Context, proc string) Found {
	var f Found
	rt, err := DefaultRoute(proc)
	if err != nil {
		f.RouteErr = err.Error()
	} else {
		f.Route = rt
		f.Targets = append(f.Targets, core.NetTarget{Addr: rt.Gateway.String(), Name: "router", Layer: core.LayerRouter})
		if nb, err := Neighbours(proc, rt.Iface); err == nil {
			for _, n := range nb {
				if n.Addr != rt.Gateway {
					f.Neighbours = append(f.Neighbours, n)
				}
			}
		}
	}
	hops, err := Trace(ctx, netip.MustParseAddr(publicTargets[0].Addr), 8, time.Second)
	f.Hops = hops
	if err != nil {
		f.TraceErr = err.Error()
	}
	if isp, ok := ISPHop(hops); ok && isp.String() != publicTargets[0].Addr {
		f.Targets = append(f.Targets, core.NetTarget{Addr: isp.String(), Name: "ISP gateway", Layer: core.LayerISP})
	}
	f.Targets = append(f.Targets, publicTargets...)
	return f
}
