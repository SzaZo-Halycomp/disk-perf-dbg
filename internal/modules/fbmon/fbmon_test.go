package fbmon

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/firebird"
	"fbmon/internal/modules/modtest"
	"fbmon/internal/store"
)

func TestAggregates(t *testing.T) {
	s := snapshot{
		atts: []attachment{
			{id: 1, user: "PTS", ip: "10.0.0.5/50012"}, {id: 2, user: "PTS", ip: "10.0.0.5/50013"},
			{id: 3, user: "SYSDBA", ip: "10.0.0.9"}, {id: 4, system: true},
		},
		txs:   []transaction{{id: 10, attID: 1, ageS: 5}, {id: 11, attID: 2, ageS: 90}, {id: 12, attID: 4, ageS: 9999}},
		stmts: []statement{{id: 7, attID: 1, durationMs: 1200}, {id: 8, attID: 3, durationMs: 30}},
	}
	byAtt := map[int64]attachment{}
	for _, a := range s.atts {
		byAtt[a.id] = a
	}
	got := map[string]float64{}
	for _, p := range aggregates(s, byAtt, 1) {
		got[p.Name+p.Labels["ip"]] = p.Value
	}
	want := map[string]float64{"fb.attachments": 3, "fb.transactions": 3, "fb.oldest_tx_age_s": 90,
		"fb.statements_running": 2, "fb.longest_statement_ms": 1200,
		"fb.client_attachments10.0.0.5": 2, "fb.client_attachments10.0.0.9": 1}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	if old := oldestPerClient(s.txs, byAtt); len(old) != 1 || old[0].id != 11 {
		t.Errorf("oldest per client: %+v", old)
	}
}

func TestRates(t *testing.T) {
	d := dbStats{fetches: 1000, reads: 50, writes: 20, inserts: 10}
	got := map[string]float64{}
	for _, p := range rates(d, 10*time.Second, 1) {
		got[p.Name] = p.Value
	}
	if got["fb.fetches_s"] != 100 || got["fb.reads_s"] != 5 || got["fb.inserts_s"] != 1 || got["fb.cache_hit_pct"] != 95 {
		t.Errorf("rates %v", got)
	}
	if _, ok := got["fb.cache_hit_pct"]; !ok {
		t.Error("no hit ratio")
	}
	if !(dbStats{reads: 1}).sub(dbStats{reads: 2}).anyNegative() {
		t.Error("reset not detected")
	}
}

func TestSQLMaxLen(t *testing.T) {
	if m := New(modtest.Config(t, "modules:\n  fb-mon:\n    sql_max_len: 500\n"), nil); m.sqlMax != 500 {
		t.Errorf("sqlMax %d", m.sqlMax)
	}
	if m := New(modtest.Config(t, "modules:\n  fb-mon:\n    sql_max_len: 99999999\n"), nil); m.sqlMax != 2000 {
		t.Errorf("out-of-range sqlMax %d", m.sqlMax)
	}
}

func countRows(t *testing.T, st *store.Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestLiveCollect opens a second "application" attachment with an open
// transaction and a slow running statement, and checks fb-mon sees it and
// leaves its own attachment out.
func TestLiveCollect(t *testing.T) {
	cfg := modtest.LiveFirebird(t, "")
	fb := firebird.NewClient(cfg)
	defer fb.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	app, err := fb.OpenOther(cfg.Firebird.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	appTx, err := app.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer appTx.Rollback()
	var appAtt int64
	if err := appTx.QueryRowContext(ctx, "SELECT CURRENT_CONNECTION FROM RDB$DATABASE").Scan(&appAtt); err != nil {
		t.Fatal(err)
	}
	// A slow statement in the app's transaction, running while we poll.
	slowCtx, stopSlow := context.WithCancel(ctx)
	slowDone := make(chan struct{})
	go func() {
		defer close(slowDone)
		var n int64
		_ = appTx.QueryRowContext(slowCtx, `SELECT COUNT(*) FROM RDB$FIELDS a, RDB$FIELDS b, RDB$FIELDS c`).Scan(&n)
	}()
	defer func() { stopSlow(); <-slowDone }()

	clock := modtest.NewClock(time.Unix(1_700_000_000, 0))
	m := New(cfg, fb)
	env := modtest.Env(t, m, cfg, clock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	var sawStmt bool
	for i := 0; i < 10 && !sawStmt; i++ {
		time.Sleep(300 * time.Millisecond)
		clock.Advance(time.Second)
		if err := m.Collect(ctx, core.ProfileDetailed); err != nil {
			t.Fatal(err)
		}
		sawStmt = countRows(t, env.Store, "SELECT COUNT(*) FROM fb_statement WHERE att_id = ?", appAtt) > 0
	}
	clock.Advance(time.Second) // one more poll, so the counters have a delta
	if err := m.Collect(ctx, core.ProfileDetailed); err != nil {
		t.Fatal(err)
	}
	if !sawStmt {
		t.Error("the app's running statement was not recorded")
	} else {
		var sqlText, state string
		env.Store.DB().QueryRow("SELECT sql, state FROM fb_statement WHERE att_id = ? LIMIT 1", appAtt).Scan(&sqlText, &state)
		if !strings.Contains(sqlText, "RDB$FIELDS") || state != "active" {
			t.Errorf("statement row sql=%q state=%q", sqlText, state)
		}
	}
	if countRows(t, env.Store, "SELECT COUNT(*) FROM fb_attachment WHERE att_id = ?", appAtt) == 0 {
		t.Error("the app's attachment was not recorded")
	}
	if countRows(t, env.Store, "SELECT COUNT(*) FROM fb_transaction WHERE att_id = ?", appAtt) == 0 {
		t.Error("the app's transaction was not recorded")
	}
	// fbmon's own attachment never shows up.
	var own int64
	err = fb.ReadOnly(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT CURRENT_CONNECTION FROM RDB$DATABASE").Scan(&own)
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, env.Store, "SELECT COUNT(*) FROM fb_attachment WHERE att_id = ?", own); n != 0 {
		t.Errorf("own attachment recorded %d times", n)
	}
	for _, name := range []string{"fb.attachments", "fb.transactions", "fb.fetches_s", "fb.oldest_tx_age_s"} {
		if len(modtest.Latest(t, env.Store, name)) == 0 {
			t.Errorf("no %s", name)
		}
	}
}
