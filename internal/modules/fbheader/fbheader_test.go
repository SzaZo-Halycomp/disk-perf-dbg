package fbheader

import (
	"context"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/firebird"
	"fbmon/internal/modules/modtest"
)

func TestTPS(t *testing.T) {
	cases := []struct {
		name           string
		prevNext, next int64
		prevOwn, own   uint64
		dt             time.Duration
		want           float64
		ok             bool
	}{
		{"plain", 100, 150, 0, 0, 10 * time.Second, 5, true},
		{"own subtracted", 100, 150, 3, 13, 10 * time.Second, 4, true},
		{"only own", 100, 102, 0, 2, time.Second, 0, true},
		{"never negative", 100, 101, 0, 5, time.Second, 0, true},
		{"counter reset", 500, 10, 0, 1, time.Second, 0, false},
		{"no time", 1, 2, 0, 0, 0, 0, false},
	}
	for _, c := range cases {
		got, ok := TPS(c.prevNext, c.next, c.prevOwn, c.own, c.dt)
		if ok != c.ok || got != c.want {
			t.Errorf("%s: got %v,%v want %v,%v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestDiffSettings(t *testing.T) {
	m := &Module{settings: map[string]string{}}
	h := header{forcedWrites: 1, pageSize: 8192, sweepInterval: 20000, pageBuffers: 2048, odsMajor: 13, odsMinor: 1}
	if got := m.diffSettings(h.settings()); len(got) != 7 {
		t.Fatalf("first sighting: %d changes, want all 7", len(got))
	}
	for k, v := range h.settings() {
		m.settings[k] = v
	}
	if got := m.diffSettings(h.settings()); len(got) != 0 {
		t.Fatalf("no change: got %v", got)
	}
	h.forcedWrites = 0
	h.backupState = 1
	got := m.diffSettings(h.settings())
	if len(got) != 2 || got[0] != (change{"forced_writes", "on", "off"}) || got[1] != (change{"backup_state", "normal", "stalled"}) {
		t.Fatalf("changes %v", got)
	}
}

func TestUnavailableWithoutFirebird(t *testing.T) {
	if r := New(nil).Check(context.Background()); r.Available {
		t.Fatal("available without firebird config")
	}
}

func TestLiveCollect(t *testing.T) {
	cfg := modtest.LiveFirebird(t, "")
	fb := firebird.NewClient(cfg)
	defer fb.Close()
	clock := modtest.NewClock(time.Unix(1_700_000_000, 0))
	m := New(fb)
	env := modtest.Env(t, m, cfg, clock)
	ctx := context.Background()
	if r := m.Check(ctx); !r.Available {
		t.Fatalf("check: %+v", r)
	}
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := m.Collect(ctx, core.ProfileDetailed); err != nil {
			t.Fatal(err)
		}
		clock.Advance(2 * time.Second)
	}
	for _, name := range []string{"fb.gap", "fb.next_tx", "fb.oat", "fb.db_size_mb", "fb.tps"} {
		if len(modtest.Latest(t, env.Store, name)) == 0 {
			t.Errorf("no %s", name)
		}
	}
	// Only fbmon is working: its own transactions are not counted. (Another
	// fbmon, such as make test-up, may poll the same server: a few per second.)
	if tps := modtest.Latest(t, env.Store, "fb.tps")["{}"]; tps > 3 {
		t.Errorf("tps %v on an idle server, want about 0", tps)
	}
	count := func() (n int) {
		env.Store.DB().QueryRow("SELECT COUNT(*) FROM config_change").Scan(&n)
		return
	}
	if n := count(); n != 7 {
		t.Fatalf("baseline config_change rows %d, want 7", n)
	}
	// A restart does not record the settings again.
	m2 := New(fb)
	if err := m2.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m2.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 7 {
		t.Fatalf("after restart %d rows, want 7", n)
	}
}
