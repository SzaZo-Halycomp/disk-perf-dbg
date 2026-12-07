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
