package netlatency

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/docker"
	"fbmon/internal/firebird"
	"fbmon/internal/modules/modtest"
)

// TestLiveCapture captures the traffic of real Firebird requests on
// FBMON_TEST_NET_IFACE (make test-net: host network, CAP_NET_RAW). A slow
// query must show up as one server stall about as long as the client waited.
func TestLiveCapture(t *testing.T) {
	iface := os.Getenv("FBMON_TEST_NET_IFACE")
	if iface == "" {
		t.Skip("no capture interface: set FBMON_TEST_NET_IFACE (make test-net)")
	}
	cfg := modtest.LiveFirebird(t, "modules:\n  net-latency:\n    interface: "+iface+
		"\n    ports: [3050]\n    stall_ms: 500\n")
	m := New(cfg, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if ct := os.Getenv("FBMON_TEST_DOCKER_CONTAINER"); ct != "" {
		acfg := modtest.LiveFirebird(t, "")
		acfg.Firebird.Container = ct
		auto := New(acfg, docker.New("/var/run/docker.sock"))
		got, note, err := auto.resolveInterface(ctx)
		if err != nil || note != "" || !strings.HasPrefix(got, "veth") {
			t.Errorf("interface auto: %q (%s) %v, want the container's veth", got, note, err)
		}
		t.Logf("auto: %s", got)
	}
	if r := m.Check(ctx); !r.Available {
		t.Fatalf("check: %+v", r)
	}
	env := modtest.Env(t, m, cfg, core.SystemClock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // the ring is open

	fb := firebird.NewClient(cfg)
	defer fb.Close()
	app, err := fb.OpenOther(cfg.Firebird.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	const quick = 20
	for i := 0; i < quick; i++ {
		var one int
		if err := app.QueryRowContext(ctx, "SELECT 1 FROM RDB$DATABASE").Scan(&one); err != nil {
			t.Fatal(err)
		}
	}
	// A CPU-bound query: the server answers only when it is done.
	start := time.Now()
	var n int64
	if err := app.QueryRowContext(ctx, `SELECT COUNT(*) FROM RDB$TYPES a, RDB$TYPES b, RDB$TYPES c`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	waited := time.Since(start)
	t.Logf("slow query: %d rows in %v", n, waited)
	if waited < time.Second {
		t.Skipf("query too fast (%v) to make a stall on this machine", waited)
	}
	time.Sleep(300 * time.Millisecond)
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}

	db := env.Store.DB()
	// Our query's stall starts after we sent it and lasts about as long as
	// we waited. Other clients' requests (the test environment's fbmon, if
	// it runs) are slow too while the server is busy: those are real stalls.
	ms := float64(waited) / float64(time.Millisecond)
	var stalls int
	var dur float64
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(MAX(duration_ms), 0) FROM net_stall
		WHERE kind = 'server' AND ts >= ? AND duration_ms >= ?`, start.UnixMilli()-50, ms*0.8).Scan(&stalls, &dur); err != nil {
		t.Fatal(err)
	}
	if stalls != 1 || dur > ms+1 {
		t.Errorf("want 1 server stall of about %.0f ms, got %d, longest %v ms", ms, stalls, dur)
	}
	var count, b0 int
	if err := db.QueryRow(`SELECT COALESCE(SUM(count), 0), COALESCE(SUM(b0), 0) FROM net_hist_1m WHERE server_port = 3050`).Scan(&count, &b0); err != nil {
		t.Fatal(err)
	}
	// Connecting adds its own request/response pairs (attach, auth, ...).
	if count < quick+1 || b0 < quick/2 {
		t.Errorf("histogram: %d answered requests, %d under 10 ms", count, b0)
	}
	var dups float64
	if err := db.QueryRow(`SELECT COALESCE(SUM(p.value), 0) FROM point p JOIN metric m ON m.id = p.metric_id
		WHERE m.name = 'net.capture_dups'`).Scan(&dups); err != nil {
		t.Fatal(err)
	}
	if dups != 0 {
		t.Errorf("%v duplicate packets: is the interface seeing traffic twice?", dups)
	}
	t.Logf("requests %d (b0 %d), stall %v ms of %v ms waited", count, b0, dur, ms)
}
