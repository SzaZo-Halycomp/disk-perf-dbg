package fbtrace

import (
	"bufio"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/firebird"
	"fbmon/internal/modules/modtest"
	"fbmon/internal/store"
)

// replay feeds the real trace fixture through a handler, like a session.
func replay(t *testing.T, profile core.Profile) (*Module, core.ModuleEnv, []core.Event) {
	t.Helper()
	cfg := modtest.Config(t, "firebird:\n  host: h\n  database: /var/lib/firebird/data/test.fdb\n")
	m := New(cfg, firebird.NewClient(cfg))
	// the fixture's own clock: offsets round to zero
	env := modtest.Env(t, m, cfg, modtest.NewClock(time.Date(2026, 12, 7, 12, 32, 30, 0, time.UTC)))
	m.env = env
	sub, unsub := env.Bus.Subscribe("", 256)
	defer unsub()
	h := newHandler(m, profile)
	f, err := os.Open("../../../testdata/firebird/trace_fb5.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		h.line(sc.Text())
	}
	h.flush(true)
	h.start = time.Now().Add(-10 * time.Second)
	h.writeMetrics()
	var evs []core.Event
	for len(sub) > 0 {
		evs = append(evs, <-sub)
	}
	return m, env, evs
}

func count(t *testing.T, st *store.Store, where string) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM fb_trace_event WHERE " + where).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestReplayLight(t *testing.T) {
	_, env, evs := replay(t, core.ProfileLight)
	st := env.Store
	if n := count(t, st, "process LIKE '%fbmon'"); n != 0 {
		t.Errorf("%d rows of fbmon's own polling", n)
	}
	if n := count(t, st, "event IN ('attach', 'detach')"); n != 0 {
		t.Errorf("light profile stored %d attach/detach rows", n)
	}
	// Each ERROR AT joined its failed statement: no separate error rows.
	if n := count(t, st, "event = 'error'"); n != 0 {
		t.Errorf("%d unjoined error rows", n)
	}
	if n := count(t, st, "failed = 1 AND error IS NOT NULL"); n != 3 {
		t.Errorf("failed statements with error: %d, want 3", n)
	}
	var sqlText, errText string
	var dur int64
	err := st.DB().QueryRow(`SELECT sql, error, duration_ms FROM fb_trace_event
		WHERE failed = 1 AND att_id = 531`).Scan(&sqlText, &errText, &dur)
	if err != nil || sqlText != "UPDATE TRC SET QTY = 9 WHERE ID = 7" || dur != 3329 ||
		!strings.Contains(errText, "update conflicts with concurrent update") {
		t.Errorf("lock conflict row: %q %q %d %v", sqlText, errText, dur, err)
	}
	// Commits are stored only from 100 ms; the fixture has none that slow.
	if n := count(t, st, "event = 'commit'"); n != 0 {
		t.Errorf("%d fast commits stored", n)
	}
	if n := count(t, st, "event = 'procedure' AND object = 'TRC_FILL' AND params IS NULL"); n != 1 {
		t.Errorf("procedure rows %d", n)
	}
	if n := count(t, st, "sql LIKE '%param0%' OR params IS NOT NULL"); n != 0 {
		t.Errorf("parameters stored: %d", n)
	}

	got := map[string]float64{}
	for _, name := range []string{"fbtrace.lock_conflicts", "fbtrace.errors_s", "fbtrace.commits_s", "fbtrace.attaches_s"} {
		got[name] = modtest.Latest(t, st, name)["{}"]
	}
	if got["fbtrace.lock_conflicts"] != 2 { // two update conflicts; the duplicate key is not a lock
		t.Errorf("lock conflicts %v, want 2", got["fbtrace.lock_conflicts"])
	}
	if got["fbtrace.commits_s"] <= 0 || got["fbtrace.attaches_s"] <= 0 || got["fbtrace.errors_s"] <= 0 {
		t.Errorf("rates %v", got)
	}
	locks := 0
	for _, e := range evs {
		if e.Topic == "trace.lock_conflict" {
			locks++
		}
	}
	if locks != 2 {
		t.Errorf("%d trace.lock_conflict bus events, want 2", locks)
	}
}

func TestReplayDetailedStoresConnections(t *testing.T) {
	_, env, _ := replay(t, core.ProfileDetailed)
	// The capture has 5 isql attaches; fbmon's own attachment predates it.
	if n := count(t, env.Store, "event = 'attach'"); n != 5 {
		t.Errorf("attach rows %d, want 5", n)
	}
}

func TestTimestampOffset(t *testing.T) {
	cfg := modtest.Config(t, "firebird:\n  host: h\n  database: /db/x.fdb\n")
	m := New(cfg, firebird.NewClient(cfg))
	// fbmon in UTC, server writing Budapest time (UTC+1), event 2 s old
	m.env = core.ModuleEnv{Clock: modtest.NewClock(time.Date(2026, 12, 7, 11, 0, 2, 0, time.UTC))}
	h := newHandler(m, core.ProfileLight)
	ev := &Event{TS: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	if got := time.UnixMilli(h.ts(ev)).UTC(); !got.Equal(time.Date(2026, 12, 7, 11, 0, 0, 0, time.UTC)) {
		t.Errorf("ts %v", got)
	}
}

func TestConfig(t *testing.T) {
	cfg := modtest.Config(t, "firebird:\n  host: h\n  database: /Optopol/perimeter.fdb\nmodules:\n  fb-trace:\n    db_pattern: \"\"\n")
	m := New(cfg, firebird.NewClient(cfg))
	c := m.Config(1000)
	for _, want := range []string{"database = %perimeter.fdb", "time_threshold = 1000", "max_arg_count = 0", "log_transactions = true"} {
		if !strings.Contains(c, want) {
			t.Errorf("config lacks %q:\n%s", want, c)
		}
	}
	cfg = modtest.Config(t, "firebird:\n  host: h\n  database: /x.fdb\nmodules:\n  fb-trace:\n    log_params: true\n")
	if c := New(cfg, firebird.NewClient(cfg)).Config(200); !strings.Contains(c, "max_arg_count = 30") || !strings.Contains(c, "%perimeter%") {
		t.Errorf("log_params config:\n%s", c)
	}
	if New(cfg, firebird.NewClient(cfg)).Check(context.Background()).Available != true {
		t.Error("check")
	}
	if n := New(cfg, firebird.NewClient(cfg)).name; n != "fbmon-main" {
		t.Errorf("session name %q", n)
	}
	cfg = modtest.Config(t, "firebird:\n  host: h\n  database: /x.fdb\nmodules:\n  fb-trace:\n    instance: nas2\n")
	if n := New(cfg, firebird.NewClient(cfg)).name; n != "fbmon-nas2" {
		t.Errorf("session name %q", n)
	}
}

// TestLiveSession runs the module's own session loop against the dev
// server: a failed statement on another attachment must arrive as a row
// with its error, and the session must be gone after Stop.
func TestLiveSession(t *testing.T) {
	cfg := modtest.LiveFirebird(t, "modules:\n  fb-trace:\n    instance: livetest\n    db_pattern: \"%test.fdb\"\n    threshold_light_ms: 0\n")
	fb := firebird.NewClient(cfg)
	defer fb.Close()
	m := New(cfg, fb)
	env := modtest.Env(t, m, cfg, core.SystemClock)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	stopped := false
	defer func() {
		if !stopped {
			m.Stop(context.Background())
		}
	}()
	// wait until the session runs
	deadline := time.Now().Add(15 * time.Second)
	for !sessionListed(t, fb, ctx, m.name) {
		if time.Now().After(deadline) {
			t.Fatal("session did not start")
		}
		time.Sleep(200 * time.Millisecond)
	}
	app, err := fb.OpenOther(cfg.Firebird.Database)
	if err != nil {
		t.Fatal(err)
	}
	_, qerr := app.ExecContext(ctx, "SELECT * FROM FBMON_NO_SUCH_TABLE")
	app.Close()
	if qerr == nil {
		t.Fatal("query on a missing table succeeded")
	}
	deadline = time.Now().Add(15 * time.Second)
	for count(t, env.Store, "error LIKE '%FBMON_NO_SUCH_TABLE%'") == 0 {
		if time.Now().After(deadline) {
			var n int
			env.Store.DB().QueryRow("SELECT COUNT(*) FROM fb_trace_event").Scan(&n)
			t.Fatalf("the error was not stored (%d trace rows)", n)
		}
		time.Sleep(300 * time.Millisecond)
	}
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	stopped = true
	if sessionListed(t, fb, ctx, m.name) {
		t.Error("session still running after Stop")
	}
}

func sessionListed(t *testing.T, fb *firebird.Client, ctx context.Context, name string) bool {
	t.Helper()
	l, err := fb.ListTraces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range l {
		if s.Name == name {
			return true
		}
	}
	return false
}
