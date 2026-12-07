package netlatency

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/net/bpf"
)

// frame builds an Ethernet frame with an IP + TCP header for a segment of
// payload bytes, cut after the TCP header like the kernel filter does.
func frame(src, dst string, sport, dport uint16, seq, ack uint32, flags uint8, payload int) []byte {
	s, d := netip.MustParseAddr(src), netip.MustParseAddr(dst)
	tcp := make([]byte, 20)
	binary.BigEndian.PutUint16(tcp[0:], sport)
	binary.BigEndian.PutUint16(tcp[2:], dport)
	binary.BigEndian.PutUint32(tcp[4:], seq)
	binary.BigEndian.PutUint32(tcp[8:], ack)
	tcp[12] = 5 << 4
	tcp[13] = flags
	eth := make([]byte, 14)
	var ip []byte
	if s.Is4() {
		binary.BigEndian.PutUint16(eth[12:], 0x0800)
		ip = make([]byte, 20)
		ip[0] = 0x45
		binary.BigEndian.PutUint16(ip[2:], uint16(20+20+payload))
		ip[9] = 6
		copy(ip[12:16], s.AsSlice())
		copy(ip[16:20], d.AsSlice())
	} else {
		binary.BigEndian.PutUint16(eth[12:], 0x86dd)
		ip = make([]byte, 40)
		ip[0] = 0x60
		binary.BigEndian.PutUint16(ip[4:], uint16(20+payload))
		ip[6] = 6
		copy(ip[8:24], s.AsSlice())
		copy(ip[24:40], d.AsSlice())
	}
	return append(append(eth, ip...), tcp...)
}

func TestParse(t *testing.T) {
	ts := time.Unix(100, 0)
	p, ok := ParseEthernet(frame("10.0.0.5", "10.0.0.1", 50012, 3050, 1000, 77, flagACK|0x08, 1200), ts)
	want := Packet{TS: ts, Src: netip.MustParseAddr("10.0.0.5"), Dst: netip.MustParseAddr("10.0.0.1"),
		SrcPort: 50012, DstPort: 3050, Seq: 1000, Ack: 77, Flags: flagACK | 0x08, Payload: 1200}
	if !ok || p != want {
		t.Errorf("ipv4\n got %+v\nwant %+v", p, want)
	}
	p, ok = ParseEthernet(frame("fd00::5", "fd00::1", 3050, 40000, 1, 2, flagACK, 33), ts)
	if !ok || p.Src.String() != "fd00::5" || p.SrcPort != 3050 || p.Payload != 33 {
		t.Errorf("ipv6 %+v", p)
	}
	if _, ok := ParseEthernet(frame("10.0.0.5", "10.0.0.1", 1, 2, 0, 0, 0, 0)[:30], ts); ok {
		t.Error("truncated IP header parsed")
	}
	udp := frame("10.0.0.5", "10.0.0.1", 1, 3050, 0, 0, 0, 0)
	udp[14+9] = 17
	if _, ok := ParseEthernet(udp, ts); ok {
		t.Error("UDP parsed as TCP")
	}
}

func TestFilterProgram(t *testing.T) {
	raw, err := FilterProgram([]uint16{3050, 8100})
	if err != nil {
		t.Fatal(err)
	}
	ins, _ := bpf.Disassemble(raw)
	vm, err := bpf.NewVM(ins)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		pkt  []byte
		keep bool
	}{
		"v4 to 3050":   {frame("10.0.0.5", "10.0.0.1", 50000, 3050, 0, 0, 0, 10), true},
		"v4 from 8100": {frame("10.0.0.1", "10.0.0.5", 8100, 50001, 0, 0, 0, 10), true},
		"v4 smb":       {frame("10.0.0.5", "10.0.0.1", 50000, 445, 0, 0, 0, 10), false},
		"v6 to 3050":   {frame("fd00::5", "fd00::1", 50000, 3050, 0, 0, 0, 10), true},
		"v6 ssh":       {frame("fd00::5", "fd00::1", 50000, 22, 0, 0, 0, 10), false},
	} {
		n, err := vm.Run(c.pkt)
		if err != nil {
			t.Fatal(name, err)
		}
		if (n > 0) != c.keep {
			t.Errorf("%s: kept %d bytes, want keep=%v", name, n, c.keep)
		}
		if c.keep && n != Snap {
			t.Errorf("%s: snap %d", name, n)
		}
	}
	// IPv4 with options: the port is found after the longer header.
	opt := frame("10.0.0.5", "10.0.0.1", 50000, 3050, 0, 0, 0, 10)
	withOpt := append(append(append([]byte{}, opt[:34]...), 1, 1, 1, 1), opt[34:]...)
	withOpt[14] = 0x46
	if n, _ := vm.Run(withOpt); n == 0 {
		t.Error("IPv4 with options dropped")
	}
	// later fragments carry no TCP header
	frag := frame("10.0.0.5", "10.0.0.1", 50000, 3050, 0, 0, 0, 10)
	binary.BigEndian.PutUint16(frag[14+6:], 0x0010)
	if n, _ := vm.Run(frag); n != 0 {
		t.Error("fragment kept")
	}
}

type clock struct{ t time.Time }

func (c *clock) at(ms int) time.Time { return c.t.Add(time.Duration(ms) * time.Millisecond) }

const (
	cli = "10.0.0.5"
	srv = "10.0.0.1"
)

func pkt(t time.Time, toServer bool, port uint16, seq uint32, payload int, flags uint8) Packet {
	c, s := netip.MustParseAddr(cli), netip.MustParseAddr(srv)
	if toServer {
		return Packet{TS: t, Src: c, Dst: s, SrcPort: 50000, DstPort: port, Seq: seq, Flags: flags | flagACK, Payload: payload}
	}
	return Packet{TS: t, Src: s, Dst: c, SrcPort: port, DstPort: 50000, Seq: seq, Flags: flags | flagACK, Payload: payload}
}

func newTr() *Tracker {
	return NewTracker(TrackerConfig{Ports: []uint16{3050, 8100}, Stall: time.Second, ClientGap: 5 * time.Second})
}

func TestResponseTime(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	tr := newTr()
	tr.Add(pkt(c.at(0), true, 3050, 100, 60, 0)) // request, 2 segments
	tr.Add(pkt(c.at(1), true, 3050, 160, 40, 0))
	tr.Add(pkt(c.at(2), false, 3050, 900, 0, 0))     // pure ACK: no response
	tr.Add(pkt(c.at(20), false, 3050, 900, 500, 0))  // response
	tr.Add(pkt(c.at(21), false, 3050, 1400, 500, 0)) // rest of it
	st := tr.TakeStats()[StatKey{netip.MustParseAddr(cli), 3050}]
	if st == nil || st.Count != 1 || st.MaxMs != 20 || st.Hist[1] != 1 || st.BytesIn != 100 || st.BytesOut != 1000 {
		t.Fatalf("stats %+v", st)
	}
	if len(tr.TakeStats()) != 0 {
		t.Error("stats not reset")
	}
}

func TestStallAndOpen(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	tr := newTr()
	tr.Add(pkt(c.at(0), true, 3050, 100, 80, 0))
	if o := tr.OpenStalls(c.at(500)); len(o) != 0 {
		t.Fatal("open too early")
	}
	o := tr.OpenStalls(c.at(1500))
	if len(o) != 1 || o[0].Bytes != 80 || !o[0].Start.Equal(c.at(0)) {
		t.Fatalf("open %+v", o)
	}
	if len(tr.OpenStalls(c.at(2500))) != 0 {
		t.Error("open reported again within OpenRepeat")
	}
	if o := tr.OpenStalls(c.at(1500 + 5000)); len(o) != 1 {
		t.Error("still waiting, not reported again after OpenRepeat")
	}
	s := tr.Add(pkt(c.at(5000), false, 3050, 900, 300, 0))
	if len(s) != 1 || s[0].Kind != "server" || s[0].Duration != 5*time.Second || s[0].BytesBefore != 80 || s[0].BytesAfter != 300 {
		t.Fatalf("stall %+v", s)
	}
	if st := tr.TakeStats()[StatKey{netip.MustParseAddr(cli), 3050}]; st.Hist[8] != 1 { // 5000 ms: the 5–30 s bucket
		t.Errorf("hist %v", st.Hist)
	}
}

func TestRetransmitAndDuplicate(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	tr := newTr()
	tr.Add(pkt(c.at(0), true, 3050, 100, 80, 0))
	tr.Add(pkt(c.at(0).Add(500*time.Microsecond), true, 3050, 100, 80, 0)) // same packet seen twice
	tr.Add(pkt(c.at(300), true, 3050, 100, 80, 0))                         // real retransmission
	s := tr.Add(pkt(c.at(310), false, 3050, 900, 10, 0))
	st := tr.TakeStats()[StatKey{netip.MustParseAddr(cli), 3050}]
	if tr.Dups != 1 || st.Retrans != 1 || st.Count != 1 || st.MaxMs != 310 || st.BytesIn != 80 || len(s) != 0 {
		t.Errorf("dups %d retrans %d count %d max %v in %d", tr.Dups, st.Retrans, st.Count, st.MaxMs, st.BytesIn)
	}
}

func TestSeqWrap(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	tr := newTr()
	tr.Add(pkt(c.at(0), true, 3050, 0xffffff00, 0x80, 0))
	tr.Add(pkt(c.at(5), false, 3050, 1, 10, 0))
	tr.Add(pkt(c.at(10), true, 3050, 0xffffff80, 0x100, 0)) // wraps past 0
	tr.Add(pkt(c.at(15), false, 3050, 11, 10, 0))
	if st := tr.TakeStats()[StatKey{netip.MustParseAddr(cli), 3050}]; st.Count != 2 || st.Retrans != 0 {
		t.Errorf("wrap: %+v", st)
	}
}

func TestClientThinkTime(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	tr := newTr()
	tr.Add(pkt(c.at(0), true, 3050, 100, 10, 0))
	tr.Add(pkt(c.at(5), false, 3050, 900, 10, 0))
	s := tr.Add(pkt(c.at(7005), true, 3050, 110, 10, 0))
	if len(s) != 1 || s[0].Kind != "client" || s[0].Duration != 7*time.Second {
		t.Fatalf("think %+v", s)
	}
	// The event port: the server pushes, the client answers late; not a think event.
	tr.Add(pkt(c.at(0), false, 8100, 5000, 40, 0))
	if s := tr.Add(pkt(c.at(9000), true, 8100, 300, 10, 0)); len(s) != 0 {
		t.Errorf("think event on 8100: %+v", s)
	}
}

func TestOtherPortsAndIdle(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	tr := newTr()
	tr.Add(pkt(c.at(0), true, 445, 1, 10, 0))
	if tr.Ignored != 1 || tr.Flows() != 0 {
		t.Error("non-server port tracked")
	}
	tr.Add(pkt(c.at(0), true, 3050, 1, 10, flagRST))
	tr.OpenStalls(c.at(61_000))
	if tr.Flows() != 0 {
		t.Error("closed flow kept")
	}
}

func TestMinuteHists(t *testing.T) {
	k := StatKey{netip.MustParseAddr(cli), 3050}
	one := func(ms float64) map[StatKey]*ClientStats {
		s := &ClientStats{Count: 1, SumMs: ms, MaxMs: ms, Samples: []float64{ms}}
		s.Hist[bucket(ms)]++
		return map[StatKey]*ClientStats{k: s}
	}
	var h minuteHists
	if _, ok := h.add(600_000+5_000, one(3)); ok {
		t.Fatal("finished too early")
	}
	h.add(600_000+55_000, one(700))
	h.add(600_000+58_000, map[StatKey]*ClientStats{k: {}}) // idle interval
	done, ok := h.add(660_000+1_000, one(20))
	if !ok || done.ts != 600_000 || done.rows[k].Count != 2 || done.rows[k].MaxMs != 700 ||
		done.rows[k].Hist[0] != 1 || done.rows[k].Hist[5] != 1 {
		t.Fatalf("minute 10: %+v %+v", done, done.rows[k])
	}
	cur, ok := h.take()
	if !ok || cur.ts != 660_000 || cur.rows[k].Count != 1 {
		t.Fatalf("minute 11: %+v", cur)
	}
	if _, ok := h.take(); ok {
		t.Error("empty minute returned")
	}
}

// A Services API reader (fb-trace) asks for output with a 1 s timeout; the
// idle server answers each small query after 1 s. Not a stall.
func TestServicePoll(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	tr := newTr()
	seqC, seqS := uint32(100), uint32(900)
	at := 0
	poll := func(respMs, respBytes int) []Stall {
		tr.Add(pkt(c.at(at), true, 3050, seqC, 36, 0))
		seqC += 36
		at += respMs
		s := tr.Add(pkt(c.at(at), false, 3050, seqS, respBytes, 0))
		seqS += uint32(respBytes)
		at += 1
		return s
	}
	if s := poll(1001, 40); len(s) != 0 {
		t.Fatalf("first poll answer reported at once: %+v", s)
	}
	if len(tr.OpenStalls(c.at(at))) != 0 {
		t.Error("open")
	}
	for i := 0; i < 5; i++ {
		if s := poll(1000+i*10, 40); len(s) != 0 {
			t.Fatalf("poll %d reported: %+v", i, s)
		}
	}
	poll(300, 2000) // trace output came early: still not measured
	tr.Add(pkt(c.at(at), true, 3050, seqC, 36, 0))
	if len(tr.OpenStalls(c.at(at+5000))) != 0 {
		t.Error("open stall on a poll connection")
	}
	if st := tr.TakeStats()[StatKey{netip.MustParseAddr(cli), 3050}]; st.Count != 0 || tr.PollFlows() != 1 {
		t.Errorf("poll flow measured: count %d, poll flows %d", st.Count, tr.PollFlows())
	}
}

// A single 1 s answer to a small request, then a normal one: both count.
func TestPollLikeOnce(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	tr := NewTracker(TrackerConfig{Ports: []uint16{3050}, Stall: 500 * time.Millisecond})
	tr.Add(pkt(c.at(0), true, 3050, 100, 20, 0))
	if s := tr.Add(pkt(c.at(1010), false, 3050, 900, 20, 0)); len(s) != 0 {
		t.Fatal("held answer reported early")
	}
	tr.Add(pkt(c.at(1100), true, 3050, 120, 20, 0))
	s := tr.Add(pkt(c.at(1105), false, 3050, 920, 20, 0))
	if len(s) != 1 || s[0].Duration != 1010*time.Millisecond {
		t.Fatalf("held stall not released: %+v", s)
	}
	st := tr.TakeStats()[StatKey{netip.MustParseAddr(cli), 3050}]
	if st.Count != 2 || st.MaxMs != 1010 || tr.PollFlows() != 0 {
		t.Errorf("count %d max %v polls %d", st.Count, st.MaxMs, tr.PollFlows())
	}
}

// The packet sizes and times of a real isql session (fb5, wire encryption)
// that updates a row, idles 8.5 s holding the lock, then rolls back. The
// 8-byte packet after the last answer is a deferred operation: it is not
// answered until the rollback, and is neither a stall nor an open request.
func TestDeferredTail(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	tr := NewTracker(TrackerConfig{Ports: []uint16{3050}, Stall: time.Second})
	seq := map[bool]uint32{true: 1, false: 1}
	var stalls []Stall
	send := func(sec float64, toServer bool, n int) {
		at := c.t.Add(time.Duration(sec * float64(time.Second)))
		stalls = append(stalls, tr.Add(pkt(at, toServer, 3050, seq[toServer], n, 0))...)
		seq[toServer] += uint32(n)
	}
	for _, e := range []struct {
		s  float64
		cs bool
		n  int
	}{
		{3.155, true, 592}, {3.157, false, 364}, {3.159, true, 116}, {3.159, false, 112},
		{3.160, true, 128}, {3.163, false, 32}, {3.163, true, 8}, {3.163, true, 28}, {3.163, false, 60},
		{3.173, true, 104}, {3.176, false, 96}, {3.176, true, 36}, {3.177, false, 32},
		{3.177, true, 8}, // deferred; then the session idles
		{11.664, true, 8}, {11.664, true, 12}, {11.664, true, 72}, {11.664, false, 128},
		{11.665, true, 36}, {11.679, false, 32},
	} {
		if e.s == 11.664 && e.n == 8 {
			if o := tr.OpenStalls(c.t.Add(11 * time.Second)); len(o) != 0 {
				t.Fatalf("deferred packet reported open: %+v", o)
			}
		}
		send(e.s, e.cs, e.n)
	}
	st := tr.TakeStats()[StatKey{netip.MustParseAddr(cli), 3050}]
	if len(stalls) != 0 || st.MaxMs > 20 || st.Count != 8 {
		t.Errorf("stalls %+v, %d responses, max %v ms", stalls, st.Count, st.MaxMs)
	}
	// A real request is still open after the stall time.
	send(20, true, 120)
	if o := tr.OpenStalls(c.t.Add(22 * time.Second)); len(o) != 1 {
		t.Errorf("open request not reported: %+v", o)
	}
}
