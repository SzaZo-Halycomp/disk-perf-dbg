package fbprobe

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/firebird"
	"fbmon/internal/modules/modtest"
)

func TestDefaultPathAndSafety(t *testing.T) {
	cfg := modtest.Config(t, "firebird:\n  host: h\n  database: /Optopol/perimeter.fdb\n")
	m := New(cfg, firebird.NewClient(cfg))
	if m.dbPath != "/Optopol/fbmon_probe.fdb" {
		t.Errorf("default path %q", m.dbPath)
	}
	if r := m.Check(context.Background()); !r.Available {
		t.Errorf("check: %+v", r)
	}
	cfg = modtest.Config(t, "firebird:\n  host: h\n  database: /Optopol/perimeter.fdb\nmodules:\n  fb-probe:\n    db_path: /Optopol//PERIMETER.fdb\n")
	r := New(cfg, firebird.NewClient(cfg)).Check(context.Background())
	if r.Available || !strings.Contains(r.Reason, "monitored database") {
		t.Errorf("probe on the app database allowed: %+v", r)
	}
}

func TestLiveProbe(t *testing.T) {
	// make test-fb deletes this file first, so creation is tested too; the
	// driver cannot drop a database.
	path := "/var/lib/firebird/data/fbmon_probe_test.fdb"
	cfg := modtest.LiveFirebird(t, "modules:\n  fb-probe:\n    db_path: "+path+"\nincidents:\n  thresholds:\n    probe_commit_ms: 1\n")
	fb := firebird.NewClient(cfg)
	defer fb.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	m := New(cfg, fb)
	env := modtest.Env(t, m, cfg, modtest.NewClock(time.Unix(1_700_000_000, 0)))
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // the first cycle creates the database
		if err := m.Collect(ctx, core.ProfileDetailed); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"fbprobe.connect_ms", "fbprobe.select_ms", "fbprobe.insert_ms", "fbprobe.commit_ms"} {
		v, ok := modtest.Latest(t, env.Store, name)["{}"]
		if !ok || v <= 0 {
			t.Errorf("%s = %v, %v", name, v, ok)
		}
	}
	var slow int
	env.Store.DB().QueryRow("SELECT COUNT(*) FROM fb_probe_slow WHERE step = 'commit'").Scan(&slow)
	t.Logf("commit_ms=%v, slow rows=%d", modtest.Latest(t, env.Store, "fbprobe.commit_ms")["{}"], slow)
	// Forced writes copied from the monitored database (on in the dev image).
	db, _ := fb.OpenOther(path)
	defer db.Close()
	var fw int
	if err := db.QueryRowContext(ctx, "SELECT MON$FORCED_WRITES FROM MON$DATABASE").Scan(&fw); err != nil || fw != 1 {
		t.Errorf("probe forced writes %d, %v", fw, err)
	}
}

// TestTimedOutStepKeepsItsTime: a server that accepts but never answers (a
// stuck disk) gives a connect time of at least the limit, not "no value".
func TestTimedOutStepKeepsItsTime(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // held open, silent
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	cfg := modtest.Config(t, "firebird:\n  host: 127.0.0.1\n  port: "+strconv.Itoa(port)+"\n  database: /db/app.fdb\n")
	m := New(cfg, firebird.NewClient(cfg))
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	r := m.probe(ctx)
	if r.failedStep != "connect" || !r.timedOut || r.connectMs < 250 {
		t.Fatalf("result %+v", r)
	}

	env := modtest.Env(t, m, cfg, modtest.NewClock(time.Unix(1_700_000_000, 0)))
	if err := m.Start(context.Background(), env); err != nil {
		t.Fatal(err)
	}
	if err := m.store(context.Background(), 1, r); err != nil {
		t.Fatal(err)
	}
	if v, ok := modtest.Latest(t, env.Store, "fbprobe.connect_ms")["{}"]; !ok || v < 250 {
		t.Errorf("connect_ms %v, %v", v, ok)
	}
	var n int
	var ms float64
	env.Store.DB().QueryRow("SELECT COUNT(*), MAX(ms) FROM fb_probe_slow WHERE step = 'connect' AND error IS NOT NULL").Scan(&n, &ms)
	if n != 1 || ms < 250 {
		t.Errorf("slow rows %d, ms %v", n, ms)
	}
}
