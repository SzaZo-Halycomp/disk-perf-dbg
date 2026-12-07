package host

import (
	"context"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/modules/modtest"
)

const fixtures = "../../../testdata/proc"

func TestParsersOnFixtures(t *testing.T) {
	cpu, err := readCPU(fixtures)
	if err != nil || cpu.user != 14640789 || cpu.iowait != 1113336 || cpu.steal != 0 {
		t.Errorf("cpu %+v %v", cpu, err)
	}
	if _, err := readLoad(fixtures); err != nil {
		t.Error(err)
	}
	mem, err := readMem(fixtures)
	if err != nil || mem.totalKB == 0 || mem.availableKB == 0 || mem.availableKB > mem.totalKB {
		t.Errorf("mem %+v %v", mem, err)
	}
	p, err := readPSI(fixtures + "/pressure/cpu")
	if err != nil || p.some.avg10 != 0.22 || p.some.total != 1946924488 || !p.hasFull {
		t.Errorf("psi %+v %v", p, err)
	}
	if _, err := readPSI(fixtures + "/stat"); err == nil {
		t.Error("non-PSI file parsed as PSI")
	}
}

func TestCollectDeltas(t *testing.T) {
	ctx := context.Background()
	proc := t.TempDir()
	modtest.CopyDir(t, fixtures, proc)
	cfg := modtest.Config(t, "host:\n  proc: "+proc+"\n")
	m := New(cfg)
	if r := m.Check(ctx); !r.Available {
		t.Fatalf("check: %s", r.Reason)
	}
	clock := modtest.NewClock(time.UnixMilli(1_000_000))
	env := modtest.Env(t, m, cfg, clock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}
	if got := modtest.Latest(t, env.Store, "cpu.user_pct"); len(got) != 0 {
		t.Error("cpu % written after the first sample: it needs two")
	}

	// 10 s later: 1000 jiffies passed, 200 user, 100 system, 50 iowait,
	// 650 idle; io PSI "some" total grew by 2 s of the 10 s.
	modtest.WriteFile(t, proc, "stat", "cpu  14640989 2839 5805095 2449304050 1113386 0 310961 0 0 0\n")
	modtest.WriteFile(t, proc, "pressure/io",
		"some avg10=20.00 avg60=1.00 avg300=1.00 total=2391707043\nfull avg10=10.00 avg60=1.00 avg300=1.00 total=2360812702\n")
	clock.Advance(10 * time.Second)
	// First sample's io totals came from the fixture; make them known.
	m.prevPSI["io"] = psiTotals{some: 2389707043, full: 2359812702}
	if err := m.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}

	checks := map[string]float64{"cpu.user_pct": 20, "cpu.system_pct": 10, "cpu.iowait_pct": 5, "cpu.steal_pct": 0}
	for name, want := range checks {
		if got := modtest.Latest(t, env.Store, name)["{}"]; !modtest.Near(got, want, 1e-9) {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	io := `{"resource":"io"}`
	if got := modtest.Latest(t, env.Store, "psi.some_pct")[io]; !modtest.Near(got, 20, 1e-9) {
		t.Errorf("psi.some_pct io = %v, want 20", got)
	}
	if got := modtest.Latest(t, env.Store, "psi.full_pct")[io]; !modtest.Near(got, 10, 1e-9) {
		t.Errorf("psi.full_pct io = %v, want 10", got)
	}
	if got := modtest.Latest(t, env.Store, "psi.some_avg10")[io]; got != 20 {
		t.Errorf("psi.some_avg10 io = %v", got)
	}
	if got := modtest.Latest(t, env.Store, "mem.used_pct")["{}"]; got <= 0 || got >= 100 {
		t.Errorf("mem.used_pct = %v", got)
	}
}

func TestCheckWithoutProc(t *testing.T) {
	cfg := modtest.Config(t, "host:\n  proc: /nonexistent/proc\n")
	if r := New(cfg).Check(context.Background()); r.Available || r.Reason == "" {
		t.Errorf("check without proc: %+v", r)
	}
}
