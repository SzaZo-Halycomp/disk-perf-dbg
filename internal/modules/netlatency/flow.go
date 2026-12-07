package netlatency

import (
	"net/netip"
	"sort"
	"time"
)

// Buckets are the upper bounds (ms) of the response-time histogram
// (b0..b8); b9 counts everything above the last bound (SPEC §6.3 net_hist_1m).
var Buckets = [9]float64{10, 50, 100, 250, 500, 1000, 2500, 5000, 30000}

// bucket returns the histogram slot of ms.
func bucket(ms float64) int {
	for i, b := range Buckets {
		if ms < b {
			return i
		}
	}
	return len(Buckets)
}

// FlowKey names a TCP connection from the server's view.
type FlowKey struct {
	Client     netip.Addr
	ClientPort uint16
	ServerPort uint16
}

// Stall is a long server response (Kind "server") or a long client think
// time (Kind "client").
type Stall struct {
	Key         FlowKey
	Kind        string
	Start       time.Time // when the waiting began
	Duration    time.Duration
	BytesBefore int // what the waiting side last sent: request or response bytes
	BytesAfter  int // what ended the wait: first response or next request segment
}

// Open is a request still waiting for its response longer than the stall
// threshold: reported when it passes the threshold and then every
// OpenRepeat while it is still waiting, so an ongoing hang stays visible.
type Open struct {
	Key   FlowKey
	Start time.Time
	Bytes int
}

// TrackerConfig sets the ports and thresholds.
type TrackerConfig struct {
	Ports       []uint16      // server ports; the first is the main (request/response) port
	Stall       time.Duration // server response over this is a stall
	ClientGap   time.Duration // client think time over this is an event (main port only)
	DupWindow   time.Duration // identical segment within this = a capture duplicate
	IdleTimeout time.Duration // flows without packets are dropped after this
	MaxFlows    int
}

type dirState struct {
	seqEnd  uint32 // highest sequence end seen
	haveSeq bool
	last    Packet // for duplicate detection
}

type flow struct {
	key        FlowKey
	c2s, s2c   dirState
	lastSeen   time.Time
	reqAt      time.Time // first unanswered client payload; zero when none
	reqBytes   int
	reportedAt time.Time // when the open request was last reported as Open
	lastC2S    time.Time // last client payload
	respAt     time.Time // last server payload while the client has not spoken since
	respBytes  int
	closed     bool
	poll       bool      // a Services API long-poll connection (see isPollResponse)
	held       *heldResp // a poll-like response waiting for the next one to decide
}

// heldResp is a response that looked like a service poll answer: counted
// only if the next response on the connection does not.
type heldResp struct {
	ms    float64
	stall *Stall
}

// A Services API client (fb-trace, gbak or nbackup through the service
// manager, other monitors) reads with isc_info_svc_timeout: the server keeps
// each small query until it has output or the timeout (1 s for the Go
// driver) runs out. On an idle service that is a "1 s response" every
// second, which is not a stall. Two such answers in a row on one connection
// mark it as a poll connection, and its responses are not measured.
const (
	pollTimeout  = time.Second
	pollTol      = 60 * time.Millisecond
	pollMaxBytes = 64
)

// Firebird clients also send small packets the server does not answer
// (deferred operations such as freeing a statement, "lazy send"): normally
// the next request follows at once, but when the client goes idle after
// one, it stays unanswered until the client's next request, maybe minutes
// later. A pending request of at most deferredMaxBytes is therefore not
// reported as open, and when the client sends more data after deferredGap
// the timing restarts there: a client that waits for an answer does not
// send anything else on the connection.
const (
	deferredMaxBytes = 16
	deferredGap      = 200 * time.Millisecond
)

func isPollResponse(resp time.Duration, reqBytes int) bool {
	return reqBytes <= pollMaxBytes && resp >= pollTimeout-pollTol && resp <= pollTimeout+pollTol
}

// ClientStats are one client's numbers for one server port and interval.
type ClientStats struct {
	Count    int
	SumMs    float64
	MaxMs    float64
	Hist     [len(Buckets) + 1]int
	Samples  []float64 // response times for percentiles (capped)
	Retrans  int
	Resets   int
	BytesIn  int64 // client → server
	BytesOut int64 // server → client
}

const maxSamples = 5000

// StatKey is a (client, server port) pair.
type StatKey struct {
	Client     netip.Addr
	ServerPort uint16
}

// Tracker follows TCP flows on the server ports. It is not safe for
// concurrent use: one capture goroutine owns it.
type Tracker struct {
	cfg   TrackerConfig
	ports map[uint16]bool
	flows map[FlowKey]*flow
	stats map[StatKey]*ClientStats

	Dups    int64 // capture duplicates dropped
	Ignored int64 // packets not on a server port
	Dropped int64 // flows not tracked because of MaxFlows
}

// NewTracker returns a tracker for cfg.
func NewTracker(cfg TrackerConfig) *Tracker {
	if cfg.DupWindow == 0 {
		cfg.DupWindow = 2 * time.Millisecond
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = 10 * time.Minute
	}
	if cfg.MaxFlows == 0 {
		cfg.MaxFlows = 20000
	}
	t := &Tracker{cfg: cfg, ports: map[uint16]bool{}, flows: map[FlowKey]*flow{}, stats: map[StatKey]*ClientStats{}}
	for _, p := range cfg.Ports {
		t.ports[p] = true
	}
	return t
}

func seqAfter(a, b uint32) bool { return int32(a-b) > 0 }

func (t *Tracker) statsFor(k FlowKey) *ClientStats {
	sk := StatKey{k.Client, k.ServerPort}
	s := t.stats[sk]
	if s == nil {
		s = &ClientStats{}
		t.stats[sk] = s
	}
	return s
}

// Add processes one packet and returns the stalls it completed.
func (t *Tracker) Add(p Packet) []Stall {
	var key FlowKey
	var toServer bool
	switch {
	case t.ports[p.DstPort]:
		key, toServer = FlowKey{p.Src, p.SrcPort, p.DstPort}, true
	case t.ports[p.SrcPort]:
		key = FlowKey{p.Dst, p.DstPort, p.SrcPort}
	default:
		t.Ignored++
		return nil
	}
	f := t.flows[key]
	if f == nil {
		if len(t.flows) >= t.cfg.MaxFlows {
			t.Dropped++
			return nil
		}
		f = &flow{key: key}
		t.flows[key] = f
	}
	d := &f.s2c
	if toServer {
		d = &f.c2s
	}

	// The same segment twice within a moment is one packet seen twice
	// (for example the outgoing and incoming copy on lo), not a retransmit.
	if d.last.Seq == p.Seq && d.last.Ack == p.Ack && d.last.Flags == p.Flags && d.last.Payload == p.Payload &&
		!d.last.TS.IsZero() && p.TS.Sub(d.last.TS) < t.cfg.DupWindow {
		t.Dups++
		return nil
	}
	d.last = p
	f.lastSeen = p.TS
	st := t.statsFor(key)
	if p.Flags&flagRST != 0 {
		st.Resets++
		f.closed = true
	}
	if p.Flags&flagFIN != 0 {
		f.closed = true
	}
	if p.Payload == 0 {
		return nil // pure ACK, SYN, FIN: no request or response
	}

	end := p.Seq + uint32(p.Payload)
	if d.haveSeq && !seqAfter(end, d.seqEnd) {
		st.Retrans++
		return nil // already seen: a retransmission
	}
	d.seqEnd, d.haveSeq = end, true
	if toServer {
		st.BytesIn += int64(p.Payload)
	} else {
		st.BytesOut += int64(p.Payload)
	}

	var out []Stall
	if toServer {
		if !f.respAt.IsZero() && key.ServerPort == t.cfg.Ports[0] && !f.poll {
			if think := p.TS.Sub(f.respAt); t.cfg.ClientGap > 0 && think > t.cfg.ClientGap {
				out = append(out, Stall{Key: key, Kind: "client", Start: f.respAt, Duration: think,
					BytesBefore: f.respBytes, BytesAfter: p.Payload})
			}
		}
		f.respAt = time.Time{}
		if !f.reqAt.IsZero() && f.reqBytes <= deferredMaxBytes && p.TS.Sub(f.lastC2S) > deferredGap {
			f.reqAt = time.Time{} // the small one was not awaited
		}
		if f.reqAt.IsZero() {
			f.reqAt, f.reqBytes, f.reportedAt = p.TS, 0, time.Time{}
		}
		f.reqBytes += p.Payload
		f.lastC2S = p.TS
		return out
	}

	// server → client
	if !f.reqAt.IsZero() && !f.poll {
		resp := p.TS.Sub(f.reqAt)
		ms := float64(resp) / float64(time.Millisecond)
		var stall *Stall
		if t.cfg.Stall > 0 && resp > t.cfg.Stall {
			stall = &Stall{Key: key, Kind: "server", Start: f.reqAt, Duration: resp,
				BytesBefore: f.reqBytes, BytesAfter: p.Payload}
		}
		switch {
		case isPollResponse(resp, f.reqBytes) && f.held != nil:
			f.poll, f.held = true, nil // the second in a row: a poll connection
		case isPollResponse(resp, f.reqBytes):
			f.held = &heldResp{ms: ms, stall: stall}
		default:
			if f.held != nil {
				out = t.measure(st, f.held.ms, f.held.stall, out)
				f.held = nil
			}
			out = t.measure(st, ms, stall, out)
		}
	}
	if !f.reqAt.IsZero() {
		f.reqAt = time.Time{}
		f.respBytes = 0
	}
	if f.respAt.IsZero() {
		f.respAt = p.TS
	}
	f.respBytes += p.Payload
	return out
}

// measure counts one server response (and its stall, if any).
func (t *Tracker) measure(st *ClientStats, ms float64, stall *Stall, out []Stall) []Stall {
	st.Count++
	st.SumMs += ms
	if ms > st.MaxMs {
		st.MaxMs = ms
	}
	st.Hist[bucket(ms)]++
	if len(st.Samples) < maxSamples {
		st.Samples = append(st.Samples, ms)
	}
	if stall != nil {
		out = append(out, *stall)
	}
	return out
}

// OpenStalls returns requests that have waited longer than the stall
// threshold at now (first at the threshold, then every OpenRepeat while
// they still wait), and drops idle flows.
func (t *Tracker) OpenStalls(now time.Time) []Open {
	var out []Open
	for k, f := range t.flows {
		if now.Sub(f.lastSeen) > t.cfg.IdleTimeout || (f.closed && now.Sub(f.lastSeen) > time.Minute) {
			delete(t.flows, k)
			continue
		}
		wait := t.cfg.Stall
		if f.reqBytes <= pollMaxBytes && wait < pollTimeout+pollTol {
			wait = pollTimeout + pollTol // could be a poll about to be answered
		}
		if !f.reqAt.IsZero() && !f.poll && f.reqBytes > deferredMaxBytes && t.cfg.Stall > 0 && now.Sub(f.reqAt) > wait &&
			(f.reportedAt.IsZero() || now.Sub(f.reportedAt) >= OpenRepeat) {
			f.reportedAt = now
			out = append(out, Open{Key: k, Start: f.reqAt, Bytes: f.reqBytes})
		}
	}
	return out
}

// OpenRepeat is how often a request still waiting is reported again.
const OpenRepeat = 5 * time.Second

// Flows is the number of tracked flows.
func (t *Tracker) Flows() int { return len(t.flows) }

// PollFlows is the number of tracked flows marked as service polls.
func (t *Tracker) PollFlows() int {
	n := 0
	for _, f := range t.flows {
		if f.poll {
			n++
		}
	}
	return n
}

// TakeStats returns the per-client numbers since the last call and resets them.
func (t *Tracker) TakeStats() map[StatKey]*ClientStats {
	s := t.stats
	t.stats = map[StatKey]*ClientStats{}
	return s
}

// Percentile returns the q-quantile (0..1) of sorted values.
func Percentile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	i := int(q*float64(len(sorted)-1) + 0.5)
	return sorted[i]
}

// Merge adds o into s (for aggregates over clients or a minute).
func (s *ClientStats) Merge(o *ClientStats) {
	s.Count += o.Count
	s.SumMs += o.SumMs
	if o.MaxMs > s.MaxMs {
		s.MaxMs = o.MaxMs
	}
	for i := range s.Hist {
		s.Hist[i] += o.Hist[i]
	}
	if room := maxSamples - len(s.Samples); room > 0 {
		if len(o.Samples) < room {
			room = len(o.Samples)
		}
		s.Samples = append(s.Samples, o.Samples[:room]...)
	}
	s.Retrans += o.Retrans
	s.Resets += o.Resets
	s.BytesIn += o.BytesIn
	s.BytesOut += o.BytesOut
}

// histMinute is one minute's per-client numbers for net_hist_1m.
type histMinute struct {
	ts   int64 // start of the minute, epoch ms
	rows map[StatKey]*ClientStats
}

// minuteHists sums interval stats into the minute they were taken in.
type minuteHists struct{ cur histMinute }

// add merges stats taken at ts (epoch ms). When ts is in a later minute
// than the open one, the open minute is returned finished (if it has data).
func (h *minuteHists) add(ts int64, stats map[StatKey]*ClientStats) (done histMinute, ok bool) {
	minute := ts - ts%60000
	if h.cur.rows != nil && minute != h.cur.ts {
		done, ok = h.take()
	}
	for k, s := range stats {
		if s.Count == 0 && s.Retrans == 0 {
			continue
		}
		if h.cur.rows == nil {
			h.cur = histMinute{ts: minute, rows: map[StatKey]*ClientStats{}}
		}
		r := h.cur.rows[k]
		if r == nil {
			r = &ClientStats{}
			h.cur.rows[k] = r
		}
		r.Merge(s)
	}
	return done, ok
}

// take returns the open minute and starts a new one.
func (h *minuteHists) take() (histMinute, bool) {
	m := h.cur
	h.cur = histMinute{}
	return m, m.rows != nil
}

// Sorted returns the samples sorted (a copy).
func (s *ClientStats) Sorted() []float64 {
	out := append([]float64(nil), s.Samples...)
	sort.Float64s(out)
	return out
}
