package ping

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/modules/modtest"
)

func TestTargets(t *testing.T) {
	cfg := modtest.Config(t, "modules:\n  ping:\n    targets: [\"10.0.0.1\", \"router.lan\"]\n    max_targets: 4\n")
	m := New(cfg)
	t0 := time.Unix(1000, 0)
	ev := func(mod string, at time.Time, ips ...string) {
		m.seen(core.Event{Module: mod, TS: at.UnixMilli(), Data: map[string]any{"ips": ips}})
	}
	ev("tcp-stats", t0, "10.0.0.5", "127.0.0.1", "10.0.0.1", "::ffff:10.0.0.6")
	ev("fb-mon", t0, "10.0.0.7")
	// configured first, then the connected clients sorted; loopback dropped,
	// a configured address not repeated, capped at max_targets
	if got, want := addrs(m.Targets(t0)), []string{"10.0.0.1", "router.lan", "10.0.0.5", "10.0.0.6"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
	// 10.0.0.5 and .6 disconnected: tcp-stats' next list replaces the old one
	ev("tcp-stats", t0.Add(30*time.Second))
	if got, want := addrs(m.Targets(t0.Add(30*time.Second))), []string{"10.0.0.1", "router.lan", "10.0.0.7"}; !reflect.DeepEqual(got, want) {
		t.Errorf("after disconnect: got %v want %v", got, want)
	}
	// fb-mon stopped publishing: its list expires
	if got := addrs(m.Targets(t0.Add(11 * time.Minute))); !reflect.DeepEqual(got, []string{"10.0.0.1", "router.lan"}) {
		t.Errorf("after ttl: %v", got)
	}
}

func addrs(ts []core.NetTarget) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Addr)
	}
	return out
}

// The Network page changes the list while the module runs: the next round
// uses it.
func TestTargetsFollowNetworkPage(t *testing.T) {
	cfg := modtest.Config(t, "modules:\n  ping:\n    targets: [\"10.0.0.1\"]\n    auto_clients: false\n")
	m := New(cfg)
	if err := cfg.Targets.Set([]core.NetTarget{{Addr: "192.168.1.1", Name: "router", Layer: core.LayerRouter}}); err != nil {
		t.Fatal(err)
	}
	got := m.Targets(time.Now())
	if len(got) != 1 || got[0].Name != "router" || got[0].Layer != core.LayerRouter {
		t.Errorf("targets %+v", got)
	}
	if r := New(modtest.Config(t, "modules:\n  ping:\n    auto_clients: false\n")).Check(context.Background()); r.Available {
		t.Error("available with nothing to ping")
	}
}

// TestLive pings FBMON_TEST_PING_TARGET and one address that does not
// answer (make test-net: CAP_NET_RAW).
func TestLive(t *testing.T) {
	target := os.Getenv("FBMON_TEST_PING_TARGET")
	if target == "" {
		t.Skip("set FBMON_TEST_PING_TARGET (make test-net)")
	}
	// 192.0.2.1 is TEST-NET-1: nothing answers.
	cfg := modtest.Config(t, "modules:\n  ping:\n    targets: [\""+target+"\", \"192.0.2.1\"]\n    auto_clients: true\n    count: 3\n")
	m := New(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if r := m.Check(ctx); !r.Available {
		t.Fatalf("check %+v", r)
	}
	if !m.privileged {
		t.Error("CAP_NET_RAW given but not used")
	}
	env := modtest.Env(t, m, cfg, core.SystemClock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	defer m.Stop(ctx)
	env.Bus.Publish(core.Event{Topic: "clients.seen", Module: "tcp-stats", TS: time.Now().UnixMilli(), Data: map[string]any{"ips": []string{"127.0.0.1"}}})
	lost, unsub := env.Bus.Subscribe("ping.loss", 4)
	defer unsub()
	if err := m.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}
	loss := modtest.Latest(t, env.Store, "ping.loss_pct")
	rtt := modtest.Latest(t, env.Store, "ping.rtt_ms")
	if loss[`{"ip":"`+target+`"}`] != 0 || rtt[`{"ip":"`+target+`"}`] <= 0 {
		t.Errorf("target: loss %v rtt %v", loss, rtt)
	}
	if loss[`{"ip":"192.0.2.1"}`] != 100 {
		t.Errorf("TEST-NET: loss %v", loss)
	}
	if n := modtest.Latest(t, env.Store, "ping.targets")["{}"]; n != 2 {
		t.Errorf("targets %v (loopback client must be skipped)", n)
	}
	select {
	case ev := <-lost:
		if ev.Data["ip"] != "192.0.2.1" {
			t.Errorf("loss event %+v", ev)
		}
	default:
		t.Error("no ping.loss event")
	}
	t.Logf("rtt %v", rtt)

	// A 1.5 s budget (detailed profile, short interval) is shorter than the
	// unanswered target's timeout: it still counts as loss, the cycle passes.
	bctx, bcancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer bcancel()
	start := time.Now()
	if err := m.Collect(bctx, core.ProfileDetailed); err != nil {
		t.Fatalf("collect within a short budget: %v", err)
	}
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Errorf("took %v", took)
	}
}
