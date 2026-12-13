package core

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fbmon/internal/store"
)

type manualClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *manualClock) Now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *manualClock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type fakeSched struct {
	mu     sync.Mutex
	bursts []time.Duration
	kicks  int
}

func (f *fakeSched) Burst(d time.Duration) {
	f.mu.Lock()
	f.bursts = append(f.bursts, d)
	f.mu.Unlock()
}
func (f *fakeSched) Kick() { f.mu.Lock(); f.kicks++; f.mu.Unlock() }

var testTh = Thresholds{NetServerResponseMs: 3000, ProbeCommitMs: 2000, ProbeConnectMs: 2000, FsyncMs: 500, StatementRunningS: 10}

func TestClassify(t *testing.T) {
	cases := []struct {
		ev   Event
		name string
		fire bool
		open bool
	}{
		{Event{Topic: "net.stall", Data: map[string]any{"duration_ms": int64(5200), "client_ip": "10.0.0.5", "server_port": uint16(3050)}}, "net_server_response", true, false},
		{Event{Topic: "net.stall", Data: map[string]any{"duration_ms": int64(1500)}}, "net_server_response", false, false},
		{Event{Topic: "net.stall_open", Data: map[string]any{"waiting_ms": int64(3100), "client_ip": "10.0.0.5", "client_port": uint16(50000), "server_port": uint16(3050)}}, "net_server_response", true, true},
		{Event{Topic: "probe.commit_slow", Data: map[string]any{"ms": 2400.5}}, "probe_commit", true, false},
		{Event{Topic: "probe.commit_slow", Data: map[string]any{"ms": 2000.0, "open": true}}, "probe_commit", true, true},
		{Event{Topic: "probe.connect_slow", Data: map[string]any{"ms": 1999.0}}, "probe_connect", false, false},
		{Event{Topic: "probe.fsync_slow", Data: map[string]any{"latency_ms": 640.0}}, "fsync", true, false},
		{Event{Topic: "fb.long_statement", Data: map[string]any{"duration_ms": int64(12000), "ip": "10.0.0.5"}}, "statement_running", true, true},
		{Event{Topic: "locks.pending", Data: map[string]any{"owners": 1, "samples": 1}}, "lock_pending", false, false},
		{Event{Topic: "locks.pending", Data: map[string]any{"owners": 2, "samples": 2}}, "lock_pending", true, true},
		{Event{Topic: "mark.keyword", Data: map[string]any{"note": "hang at reception"}}, "mark", true, false},
		{Event{Topic: "net.outage", Data: map[string]any{"rounds": 3, "down_after": 3, "layer": "router", "target": "router", "open": true}}, "net_outage", true, true},
		{Event{Topic: "net.outage", Data: map[string]any{"rounds": 7, "down_after": 3, "layer": "isp", "open": false}}, "net_outage", true, false},
		{Event{Topic: "net.outage", Data: map[string]any{"rounds": 5, "down_after": 3, "layer": "", "open": true}}, "", false, false},
		{Event{Topic: "mark.added", Data: map[string]any{"note": "x"}}, "", false, false},
		{Event{Topic: "net.client_gap", Data: map[string]any{"duration_ms": int64(60000)}}, "", false, false},
	}
	for _, c := range cases {
		f, ok := Classify(c.ev, testTh)
		if ok != c.fire || (ok && (f.Name != c.name || f.Open != c.open)) {
			t.Errorf("%s %v: got %+v %v", c.ev.Topic, c.ev.Data, f, ok)
		}
	}
	f, _ := Classify(Event{Topic: "net.stall_open", Data: map[string]any{"waiting_ms": int64(3100), "client_ip": "10.0.0.5", "client_port": uint16(50000), "server_port": uint16(3050)}}, testTh)
	if f.Detail != "10.0.0.5:50000 → 3050" {
		t.Errorf("detail %q", f.Detail)
	}
}

func newDetector(t *testing.T) (*Detector, *manualClock, *fakeSched, *store.Store, *Bus, chan int64) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	clk := &manualClock{t: time.Unix(1_800_000_000, 0)}
	fs := &fakeSched{}
	bus := NewBus()
	snaps := make(chan int64, 4)
	d := NewDetector(st, bus, fs, clk, quietLog(), IncidentsConfig{BurstMinutes: 10, Thresholds: testTh},
		func(_ context.Context, id int64) { snaps <- id })
	return d, clk, fs, st, bus, snaps
}

func TestDetectorLifecycle(t *testing.T) {
	ctx := context.Background()
	d, clk, fs, st, bus, snaps := newDetector(t)
	events, unsub := bus.Subscribe("incident.", 8)
	defer unsub()
	t0 := clk.Now()

	// A request that started 3.1 s ago is still waiting: the incident opens
	// at the request's start.
	f, _ := Classify(Event{Topic: "net.stall_open", TS: t0.Add(-3100 * time.Millisecond).UnixMilli(),
		Data: map[string]any{"waiting_ms": int64(3100), "client_ip": "10.0.0.5", "client_port": uint16(50000), "server_port": uint16(3050)}}, testTh)
	d.Fire(ctx, f)
	in, ok := d.Current()
	if !ok || in.ID == 0 || in.OpenedAt != t0.Add(-3100*time.Millisecond).UnixMilli() {
		t.Fatalf("not opened: %+v", in)
	}
	if fs.kicks != 1 || len(fs.bursts) != 1 || fs.bursts[0] != 10*time.Minute {
		t.Errorf("kicks %d bursts %v", fs.kicks, fs.bursts)
	}
	if id := <-snaps; id != in.ID {
		t.Errorf("snapshot for %d", id)
	}
	if ev := <-events; ev.Topic != "incident.opened" || ev.Data["incident_id"] != in.ID {
		t.Errorf("event %+v", ev)
	}

	// More triggers within 30 s keep it open; a second kind is added.
	clk.Advance(10 * time.Second)
	f, _ = Classify(Event{Topic: "probe.commit_slow", TS: clk.Now().UnixMilli(), Data: map[string]any{"ms": 4200.0}}, testTh)
	d.Fire(ctx, f)
	clk.Advance(20 * time.Second)
	f, _ = Classify(Event{Topic: "net.stall", TS: t0.Add(-3100 * time.Millisecond).UnixMilli(),
		Data: map[string]any{"duration_ms": int64(33100), "client_ip": "10.0.0.5", "server_port": uint16(3050)}}, testTh)
	d.Fire(ctx, f)
	lastFire := clk.Now()
	clk.Advance(29 * time.Second)
	d.Tick(ctx)
	if _, ok := d.Current(); !ok {
		t.Fatal("closed before 30 s without a trigger")
	}
	if fs.kicks != 1 {
		t.Errorf("kicked again while open: %d", fs.kicks)
	}
	clk.Advance(2 * time.Second)
	d.Tick(ctx)
	if _, ok := d.Current(); ok {
		t.Fatal("still open 31 s after the last trigger")
	}
	got, err := st.GetIncident(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClosedAt != lastFire.UnixMilli() || len(got.Triggers) != 2 {
		t.Fatalf("stored %+v", got)
	}
	net := got.Triggers[0]
	if net.Name != "net_server_response" || net.Count != 2 || net.Max != 33100 || net.OpenNow {
		t.Errorf("net trigger %+v", net)
	}
	if !strings.HasPrefix(got.Summary, "server response time (network) 33.1 s (limit 3.0 s); fb-probe commit 4.2 s") {
		t.Errorf("summary %q", got.Summary)
	}
	if ev := <-events; ev.Topic != "incident.closed" {
		t.Errorf("event %+v", ev)
	}

	// The next trigger opens a new incident.
	clk.Advance(time.Minute)
	f, _ = Classify(Event{Topic: "mark.keyword", TS: clk.Now().UnixMilli(), Data: map[string]any{"note": "hang"}}, testTh)
	d.Fire(ctx, f)
	in2, _ := d.Current()
	if in2.ID == in.ID || in2.Summary != "mark “hang”" {
		t.Errorf("second incident %+v", in2)
	}
	list, _ := st.ListIncidents(ctx, 0, clk.Now().UnixMilli()+1, 0)
	if len(list) != 2 || list[0].ID != in2.ID || !list[0].Open() {
		t.Errorf("list %+v", list)
	}
}

func TestDetectorRecover(t *testing.T) {
	ctx := context.Background()
	d, _, _, st, _, _ := newDetector(t)
	left, err := st.SaveIncident(ctx, store.Incident{OpenedAt: 1000, Triggers: []store.Trigger{
		{Name: "fsync", Title: "fsync-probe single fsync", Unit: "ms", Count: 3, First: 1000, Last: 9000, Max: 800, Threshold: 500, OpenNow: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetIncident(ctx, left.ID)
	if got.ClosedAt != 9000 || got.Triggers[0].OpenNow || !strings.HasSuffix(got.Summary, "(closed at restart)") {
		t.Errorf("recovered %+v", got)
	}
}

// Run picks triggers off the bus.
func TestDetectorRun(t *testing.T) {
	d, _, _, _, bus, _ := newDetector(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.Run(ctx); close(done) }()
	time.Sleep(20 * time.Millisecond) // subscribed
	bus.Publish(Event{Topic: "probe.fsync_slow", TS: 1, Data: map[string]any{"latency_ms": 900.0}})
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := d.Current(); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no incident from the bus")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}
