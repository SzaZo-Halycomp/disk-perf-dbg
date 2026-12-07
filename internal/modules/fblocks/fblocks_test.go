package fblocks

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"

	"fbmon/internal/modules/modtest"
)

func fixture(t *testing.T, name string) Print {
	t.Helper()
	b, err := os.ReadFile("../../../testdata/firebird/" + name)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := Parse(string(b))
	if !ok {
		t.Fatal("no lock header")
	}
	return p
}

func TestParseIdle(t *testing.T) {
	p := fixture(t, "lock_print_idle.txt")
	want := Header{Created: "2026-12-07 12:22:05", Enqs: 74445, Converts: 1025, Rejects: 1547, Blocks: 90,
		Acquires: 169775, AcquireBlocks: 112, MutexWaitPct: 0.1, Owners: 4}
	if p.Header != want {
		t.Errorf("header\n got %+v\nwant %+v", p.Header, want)
	}
	if len(p.Owners) != 4 || len(p.PendingOwners()) != 0 {
		t.Errorf("owners %d, pending %d", len(p.Owners), len(p.PendingOwners()))
	}
	if o := p.Owners[0]; o.ID != "171798693004" || o.Type != 1 || o.PID != 40 || !o.Alive || o.ThreadID != 1178 || o.Requests != 6 {
		t.Errorf("first owner %+v", o)
	}
}

func TestParsePending(t *testing.T) {
	p := fixture(t, "lock_print_pending.txt")
	if p.Header.Owners != 6 || len(p.Owners) != 6 {
		t.Fatalf("owners %d / %d", p.Header.Owners, len(p.Owners))
	}
	pend := p.PendingOwners()
	want := []Owner{{ID: "171798718855", Type: 2, PID: 40, Alive: true, ThreadID: 1178, Flags: "0x00", Requests: 98, Pending: 1}}
	if !reflect.DeepEqual(pend, want) {
		t.Errorf("pending\n got %+v\nwant %+v", pend, want)
	}
	if p.Owners[3].Flags != "0x02 wake" {
		t.Errorf("flags %q", p.Owners[3].Flags)
	}
}

func TestRates(t *testing.T) {
	a, b := fixture(t, "lock_print_idle.txt").Header, fixture(t, "lock_print_pending.txt").Header
	got := map[string]float64{}
	for _, p := range Rates(a, b, 10*time.Second, 1) {
		got[p.Name] = p.Value
	}
	// 74682-74445 = 237 enqs, 170077-169775 = 302 acquires, 1 acquire block, in 10 s
	if !modtest.Near(got["fblock.enqs_s"], 23.7, 1e-9) || !modtest.Near(got["fblock.acquires_s"], 30.2, 1e-9) ||
		!modtest.Near(got["fblock.mutex_wait_pct"], 100.0/302, 1e-9) || got["fblock.rejects_s"] != 1.4 {
		t.Errorf("rates %v", got)
	}
	b.Created = "2026-12-07 13:00:00" // re-created lock table
	if Rates(a, b, time.Second, 1) != nil {
		t.Error("rates across a lock table re-creation")
	}
}

func TestParseGarbage(t *testing.T) {
	if _, ok := Parse("Please specify either -d <database name> or -f <lock file name>\n"); ok {
		t.Error("usage text parsed as a lock print")
	}
}

func TestCheck(t *testing.T) {
	cfg := modtest.Config(t, "firebird:\n  host: h\n  database: employee\n")
	if r := New(cfg, nil).Check(context.Background()); r.Available {
		t.Error("alias accepted")
	}
	cfg = modtest.Config(t, "firebird:\n  host: h\n  database: /db/x.fdb\n")
	if r := New(cfg, nil).Check(context.Background()); r.Available || r.Reason != "firebird.container not set" {
		t.Errorf("%+v", r)
	}
}
