package firebird

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"fbmon/internal/core"
)

func testClient(t *testing.T, yml string) *Client {
	t.Helper()
	cfg, err := core.ParseConfig([]byte(yml))
	if err != nil {
		t.Fatal(err)
	}
	return NewClient(cfg)
}

func TestDSN(t *testing.T) {
	t.Setenv("FB_PASSWORD", "p@ss/word")
	c := testClient(t, "firebird:\n  host: db.lan\n  database: /data/my db.fdb\n  role: RDB$ADMIN\n")
	got := c.DSN(c.Config().Database)
	for _, want := range []string{"SYSDBA:p%40ss%2Fword@db.lan:3050//data/my%20db.fdb?",
		"wire_crypt=enabled", "auth_plugin_name=Srp256", "role=RDB%24ADMIN"} {
		if !strings.Contains(got, want) {
			t.Errorf("DSN %q lacks %q", got, want)
		}
	}
	if a := c.DSN("employee"); !strings.Contains(a, "@db.lan:3050/employee?") {
		t.Errorf("alias DSN %q", a)
	}
}

func TestProblemAndPaths(t *testing.T) {
	if NewClient(&core.Config{}).Problem() != "no firebird configured" {
		t.Error("nil client problem")
	}
	if p := testClient(t, "firebird:\n  host: h\n").Problem(); p != "firebird.database not set" {
		t.Errorf("problem %q", p)
	}
	if got := SiblingPath("/Optopol/perimeter.fdb", "fbmon_probe.fdb"); got != "/Optopol/fbmon_probe.fdb" {
		t.Errorf("sibling %q", got)
	}
	if got := SiblingPath(`C:\db\x.fdb`, "p.fdb"); got != `C:\db\p.fdb` {
		t.Errorf("windows sibling %q", got)
	}
	if !SamePath("/Optopol//PERIMETER.fdb", "/Optopol/perimeter.fdb") || SamePath("/a/x.fdb", "/a/y.fdb") {
		t.Error("SamePath")
	}
}

// liveClient returns a client for the dev server named by FBMON_TEST_FB_HOST
// (database FBMON_TEST_FB_DB, password FB_PASSWORD), or skips.
func liveClient(t *testing.T) *Client {
	t.Helper()
	host := os.Getenv("FBMON_TEST_FB_HOST")
	if host == "" {
		t.Skip("no live Firebird: set FBMON_TEST_FB_HOST (and FB_PASSWORD, FBMON_TEST_FB_DB)")
	}
	db := os.Getenv("FBMON_TEST_FB_DB")
	if db == "" {
		db = "/var/lib/firebird/data/test.fdb"
	}
	return testClient(t, "firebird:\n  host: "+host+"\n  database: "+db+"\n")
}

func TestLiveConnection(t *testing.T) {
	c := liveClient(t)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info, err := c.Test(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("server: %+v", info)
	if !strings.HasPrefix(info.EngineVersion, "5.") || info.AuthMethod != "Srp256" || !info.WireEncrypted {
		t.Errorf("want Firebird 5 with Srp256 and wire encryption, got %+v", info)
	}

	before := c.OwnTransactions()
	var next int64
	err = c.ReadOnly(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT MON$NEXT_TRANSACTION FROM MON$DATABASE").Scan(&next)
	})
	if err != nil || next == 0 {
		t.Fatalf("read-only query: next=%d err=%v", next, err)
	}
	if c.OwnTransactions() != before+1 {
		t.Error("own transaction not counted")
	}
	// Read-only really is read-only.
	err = c.ReadOnly(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "CREATE TABLE FBMON_MUST_FAIL (X INT)")
		return err
	})
	if err == nil {
		t.Fatal("DDL succeeded in a read-only transaction")
	}
}

// TestSharedPoolUnreachable: modules polling at once against a dead server
// must each get the connection error, never "database is closed".
func TestSharedPoolUnreachable(t *testing.T) {
	c := testClient(t, "firebird:\n  host: 127.0.0.1\n  port: 1\n  database: /x.fdb\n")
	defer c.Close()
	ctx := context.Background()
	errs := make(chan error, 8)
	for i := 0; i < cap(errs); i++ {
		go func() { errs <- c.ReadOnly(ctx, func(*sql.Tx) error { return nil }) }()
	}
	for i := 0; i < cap(errs); i++ {
		err := <-errs
		if err == nil || strings.Contains(err.Error(), "database is closed") {
			t.Errorf("err = %v, want a connection error", err)
		}
	}
}

func TestParseTraceList(t *testing.T) {
	out := "Session ID: 1\n  name:  fbmon-capture\n  user:  SYSDBA\n  date:  2026-12-07 12:31:46\n  flags: active, admin, trace\n\n" +
		"Session ID: 4\n  name:  fbmon-k3s-1\n  user:  SYSDBA\n"
	got := parseTraceList(out)
	if len(got) != 2 || got[0] != (TraceInfo{1, "fbmon-capture"}) || got[1] != (TraceInfo{4, "fbmon-k3s-1"}) {
		t.Errorf("%+v", got)
	}
}

// TestLiveTrace: start a session, see an own statement in it, stop a
// leftover session by id.
func TestLiveTrace(t *testing.T) {
	c := liveClient(t)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conf := "database = %test.fdb\n{\n enabled = true\n log_statement_finish = true\n time_threshold = 0\n max_arg_count = 0\n}\n"
	stale, err := c.StartTrace(ctx, "fbmon-test-stale", conf)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.StopTrace(ctx, stale.ID()); err != nil {
		t.Fatalf("stop by id: %v", err)
	}
	stale.Close(ctx) // its own stop now fails or is a no-op; the session is gone either way
	for _, s := range mustList(t, c, ctx) {
		if s.ID == stale.ID() {
			t.Fatalf("session %d still listed", s.ID)
		}
	}

	tr, err := c.StartTrace(ctx, "fbmon-test-live", conf)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range mustList(t, c, ctx) {
		found = found || (s.ID == tr.ID() && s.Name == "fbmon-test-live")
	}
	if !found {
		t.Error("own session not listed")
	}
	out := make(chan string, 1024)
	rctx, rcancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- tr.Read(rctx, out) }()
	time.Sleep(500 * time.Millisecond)
	_ = c.ReadOnly(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "SELECT 'fbmon-trace-marker' FROM RDB$DATABASE")
		return err
	})
	var buf strings.Builder
	timeout := time.After(10 * time.Second)
	for !strings.Contains(buf.String(), "fbmon-trace-marker") {
		select {
		case s := <-out:
			buf.WriteString(s)
		case <-timeout:
			t.Fatalf("marker not seen in %d bytes", buf.Len())
		}
	}
	rcancel()
	<-done
	if err := tr.Close(ctx); err != nil {
		t.Logf("close: %v", err)
	}
	for _, s := range mustList(t, c, ctx) {
		if s.ID == tr.ID() {
			t.Errorf("session %d still running after Close", s.ID)
		}
	}
}

func mustList(t *testing.T, c *Client, ctx context.Context) []TraceInfo {
	t.Helper()
	l, err := c.ListTraces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return l
}
