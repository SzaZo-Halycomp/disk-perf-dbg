package fsyncprobe

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/modules/modtest"
)

func TestSummarize(t *testing.T) {
	s := summarize([]float64{5, 1, 3, 2, 4})
	if s.min != 1 || s.max != 5 || s.avg != 3 || s.p95 != 5 {
		t.Errorf("%+v", s)
	}
	v := make([]float64, 100)
	for i := range v {
		v[i] = float64(i + 1)
	}
	if s := summarize(v); s.p95 != 95 {
		t.Errorf("p95 of 1..100 = %v", s.p95)
	}
}

func TestProbe(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	// A tiny threshold makes every fsync "slow", to test the events.
	cfg := modtest.Config(t, "incidents:\n  thresholds:\n    fsync_ms: 0\nmodules:\n  fsync-probe: { dir: "+dir+", count: 3 }\n")
	m := New(cfg)
	m.thresholdMs = func() float64 { return 0.000001 }
	m.needMount = false // the test may itself run in a container
	if r := m.Check(ctx); !r.Available {
		t.Fatalf("check: %s", r.Reason)
	}
	env := modtest.Env(t, m, cfg, modtest.NewClock(time.UnixMilli(9_000_000)))
	events, cancel := env.Bus.Subscribe("probe.", 10)
	defer cancel()
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fsync.min_ms", "fsync.avg_ms", "fsync.p95_ms", "fsync.max_ms"} {
		if v, ok := modtest.Latest(t, env.Store, name)["{}"]; !ok || v <= 0 {
			t.Errorf("%s = %v", name, v)
		}
	}
	var n int
	if err := env.Store.DB().QueryRow("SELECT COUNT(*) FROM fsync_slow").Scan(&n); err != nil || n != 3 {
		t.Errorf("fsync_slow rows %d %v, want 3", n, err)
	}
	if len(events) != 3 {
		t.Errorf("%d probe.fsync_slow events, want 3", len(events))
	}
	fi, err := os.Stat(filepath.Join(dir, fileName))
	if err != nil || fi.Size() != 3*blockSize {
		t.Errorf("probe file %v %v", fi, err)
	}
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, fileName)); !os.IsNotExist(err) {
		t.Error("probe file left after Stop")
	}
}

func TestCheckUnavailable(t *testing.T) {
	cfg := modtest.Config(t, "modules:\n  fsync-probe: { dir: /nonexistent/probe }\n")
	if r := New(cfg).Check(context.Background()); r.Available || r.Reason == "" {
		t.Errorf("missing dir: %+v", r)
	}
	ro := t.TempDir()
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(ro, 0o700)
	if os.Getuid() != 0 { // root may write anyway
		cfg = modtest.Config(t, "modules:\n  fsync-probe: { dir: "+ro+" }\n")
		m := New(cfg)
		m.needMount = false
		if r := m.Check(context.Background()); r.Available {
			t.Error("read-only dir accepted")
		}
	}
}

func TestUnescapeMount(t *testing.T) {
	if got := unescapeMount(`/mnt/my\040pool`); got != "/mnt/my pool" {
		t.Errorf("got %q", got)
	}
}

func TestNotAMountInContainer(t *testing.T) {
	cfg := modtest.Config(t, "modules:\n  fsync-probe: { dir: "+t.TempDir()+" }\n")
	m := New(cfg)
	m.needMount = true
	if r := m.Check(context.Background()); r.Available {
		t.Error("a plain folder inside a container was accepted as probe dir")
	}
}

// When the fsyncs overrun the cycle's budget, what was measured is still stored.
func TestOverBudgetStillRecords(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cfg := modtest.Config(t, "modules:\n  fsync-probe: { dir: "+t.TempDir()+", count: 3 }\n")
	m := New(cfg)
	m.needMount = false
	env := modtest.Env(t, m, cfg, modtest.NewClock(time.UnixMilli(1_000)))
	if err := m.Start(context.Background(), env); err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background())
	// Expire the budget during the first fsync.
	m.afterSync = func() { cancel() }
	err := m.Collect(ctx, core.ProfileLight)
	if err == nil {
		t.Error("over-budget cycle reported no error")
	}
	if _, ok := modtest.Latest(t, env.Store, "fsync.max_ms")["{}"]; !ok {
		t.Fatal("measurement lost when the budget expired")
	}
}
