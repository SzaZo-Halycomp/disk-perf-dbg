package host

import (
	"context"
	"fmt"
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

func TestNICThroughput(t *testing.T) {
	devs, err := readNetDev(fixtures + "/1/net/dev")
	if err != nil || devs["eno1"].rxBytes == 0 || devs["lo"].rxBytes == 0 {
		t.Fatalf("net/dev fixture %+v %v", devs["eno1"], err)
	}
	ctx := context.Background()
	proc, sys := t.TempDir(), t.TempDir()
	modtest.CopyDir(t, fixtures, proc)
	const head = "Inter-|   Receive |  Transmit\n face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop fifo colls carrier compressed\n"
	netdev := func(eno1Rx, eno1Tx, bondTx, drops uint64) string {
		return head +
			fmt.Sprintf("  eno1: %d 0 0 %d 0 0 0 0 %d 0 0 0 0 0 0 0\n", eno1Rx, drops, eno1Tx) +
			fmt.Sprintf(" bond0: 0 0 0 0 0 0 0 0 %d 0 0 0 0 0 0 0\n", bondTx) +
			"veth1a: 9000000000 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n" +
			"    lo: 9000000000 0 0 0 0 0 0 0 9000000000 0 0 0 0 0 0 0\n"
	}
	modtest.WriteFile(t, proc, "1/net/dev", netdev(1000, 0, 0, 0))
	modtest.WriteFile(t, sys, "class/net/eno1/speed", "1000\n")
	modtest.WriteFile(t, sys, "class/net/eno1/device/vendor", "0x8086\n")
	modtest.WriteFile(t, sys, "class/net/bond0/speed", "2000\n")
	modtest.WriteFile(t, sys, "class/net/bond0/bonding/mode", "802.3ad 4\n")
	modtest.WriteFile(t, sys, "class/net/veth1a/speed", "10000\n")
	modtest.WriteFile(t, sys, "class/net/lo/speed", "-1\n")
	cfg := modtest.Config(t, "host:\n  proc: "+proc+"\n  sys: "+sys+"\n")
	m := New(cfg)
	clock := modtest.NewClock(time.UnixMilli(1_000_000))
	env := modtest.Env(t, m, cfg, clock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}
	// 10 s later: eno1 received 1.2 GB (960 Mbit/s of 1000), sent 10 MB, 50 drops;
	// bond0 sent 250 MB (200 of 2000 Mbit/s)
	modtest.WriteFile(t, proc, "1/net/dev", netdev(1000+1_200_000_000, 10_000_000, 250_000_000, 50))
	clock.Advance(10 * time.Second)
	if err := m.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}
	eno1, bond := `{"iface":"eno1"}`, `{"iface":"bond0"}`
	for name, want := range map[string]map[string]float64{
		"nic.rx_mbit_s": {eno1: 960, bond: 0},
		"nic.tx_mbit_s": {eno1: 8, bond: 200},
		"nic.util_pct":  {eno1: 96, bond: 10},
		"nic.drops_s":   {eno1: 5, bond: 0},
	} {
		got := modtest.Latest(t, env.Store, name)
		if len(got) != 2 {
			t.Errorf("%s: %v (only eno1 and bond0: no veth, no lo)", name, got)
		}
		for lbl, w := range want {
			if !modtest.Near(got[lbl], w, 1e-6) {
				t.Errorf("%s%s = %v, want %v", name, lbl, got[lbl], w)
			}
		}
	}
}
