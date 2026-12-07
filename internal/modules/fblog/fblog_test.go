package fblog

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/docker"
	"fbmon/internal/modules/modtest"
)

func TestParseRealLog(t *testing.T) {
	b, err := os.ReadFile("../../../testdata/firebird/firebird.log")
	if err != nil {
		t.Fatal(err)
	}
	es := ParseLog(string(b), time.UTC)
	if len(es) != 6 {
		t.Fatalf("%d entries, want 6", len(es))
	}
	last := es[5]
	if last.Host != "82bf096b0016" || !last.TS.Equal(time.Date(2026, 12, 7, 12, 32, 59, 0, time.UTC)) ||
		!strings.HasPrefix(last.Message, "Sweep is finished\nDatabase \"/var/lib/firebird/data/test.fdb\"") ||
		!strings.HasSuffix(last.Message, "OIT 10298, OAT 10298, OST 10298, Next 10299") {
		t.Errorf("sweep entry %+v", last)
	}
	for _, e := range es {
		if e.Severity != "info" { // guardian start, IPv6 notice, sweep: nothing wrong
			t.Errorf("%q: severity %s", e.Message, e.Severity)
		}
	}
	// The server's local time zone.
	bud, _ := time.LoadLocation("Europe/Budapest")
	if got := ParseLog(string(b), bud)[5].TS.UTC(); got.Hour() != 11 {
		t.Errorf("Budapest time read as %v", got)
	}
}

// Severity of common messages. These texts are written from memory of
// production logs, not captured here (the dev server did not log them).
func TestSeveritySynthetic(t *testing.T) {
	for msg, want := range map[string]string{
		"INET/inet_error: read errno = 104, client host = PC1, address = 10.0.0.5/49812, user = user1": "error",
		"Database: /db/x.fdb\nError while trying to read from file\nInput/output error":                "error",
		"internal Firebird consistency check (wrong record version (185), file: vio.cpp line: 4009)":   "error",
		"Shutting down the server with 1 active connection(s) to 1 database(s), 0 active service(s)":   "warning",
		"Sweep is started by SYSDBA\nDatabase \"/db/x.fdb\"\nOIT 1, OAT 2, OST 2, Next 3":              "info",
		"/opt/firebird/bin/fbguard: guardian starting /opt/firebird/bin/firebird":                      "info",
	} {
		if got := Severity(msg); got != want {
			t.Errorf("Severity(%q) = %s, want %s", msg, got, want)
		}
	}
}

func TestNewData(t *testing.T) {
	first := []byte("aaa\nbbb\nccc\n")
	a := Anchor(first)
	grown := []byte("bbb\nccc\nddd\n") // window moved: the start fell off
	if d, ok := NewData(grown, a); ok || string(d) != string(grown) {
		// the whole first read is the anchor here, and it no longer fits
		t.Errorf("short anchor: %q %v", d, ok)
	}
	big := []byte(strings.Repeat("x", 600) + "END1\n")
	a = Anchor(big)
	next := append(append([]byte{}, big[50:]...), "new line\n"...) // still holds the 512-byte anchor
	if d, ok := NewData(next, a); !ok || string(d) != "new line\n" {
		t.Errorf("continuation: %q %v", d, ok)
	}
	if d, ok := NewData([]byte("rotated\n"), a); ok || string(d) != "rotated\n" {
		t.Errorf("rotation: %q %v", d, ok)
	}
	if d, ok := NewData(big, nil); !ok || len(d) != len(big) {
		t.Error("first read")
	}
}

func TestConf(t *testing.T) {
	got := ConfSettings("#DefaultDbCachePages = 2048\n  DefaultDbCachePages = 50000 # big\nWireCrypt = Enabled\nbad line\n")
	if !reflect.DeepEqual(got, map[string]string{"DefaultDbCachePages": "50000", "WireCrypt": "Enabled"}) {
		t.Errorf("%v", got)
	}
	prev := map[string]string{"firebird.conf:A": "1", "firebird.conf:B": "x"}
	cur := map[string]string{"firebird.conf:A": "2", "firebird.conf:C": "y"}
	want := []confChange{{"firebird.conf:A", "1", "2"}, {"firebird.conf:B", "x", "(default)"}, {"firebird.conf:C", "(default)", "y"}}
	if d := diffConf(prev, cur); !reflect.DeepEqual(d, want) {
		t.Errorf("diff %+v", d)
	}
	// The very first read is a baseline: no old values.
	if d := diffConf(map[string]string{}, map[string]string{"firebird.conf:A": "1"}); len(d) != 1 || d[0].old != "" {
		t.Errorf("baseline %+v", d)
	}
}

// TestMountPath reads through a "bind mount" (a local file): backfill,
// then only what was appended, also after a restart.
func TestMountPath(t *testing.T) {
	dir := t.TempDir()
	logf := dir + "/firebird.log"
	b, _ := os.ReadFile("../../../testdata/firebird/firebird.log")
	os.WriteFile(logf, b, 0o644)
	cfg := modtest.Config(t, "modules:\n  fb-log:\n    mount_path: "+logf+"\n")
	m := New(cfg, nil)
	env := modtest.Env(t, m, cfg, modtest.NewClock(time.Unix(1_800_000_000, 0)))
	ctx := context.Background()
	if r := m.Check(ctx); !r.Available {
		t.Fatal(r.Reason)
	}
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(logf, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("\nfbhost\tMon Dec  7 13:00:00 2026\n\tINET/inet_error: read errno = 104, client host = PC1\n\n")
	f.Close()
	m2 := New(cfg, nil) // a restart
	if err := m2.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m2.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}
	var n, errs int
	env.Store.DB().QueryRow("SELECT COUNT(*), SUM(severity = 'error') FROM fb_log").Scan(&n, &errs)
	if n != 7 || errs != 1 {
		t.Errorf("rows %d, errors %d; want 7 and 1", n, errs)
	}
	if v := modtest.Latest(t, env.Store, "fblog.errors")["{}"]; v != 1 {
		t.Errorf("fblog.errors %v", v)
	}
}

// TestLiveDocker reads the dev server's log and firebird.conf through
// docker exec.
func TestLiveDocker(t *testing.T) {
	name := os.Getenv("FBMON_TEST_DOCKER_CONTAINER")
	if name == "" {
		t.Skip("set FBMON_TEST_DOCKER_CONTAINER (and mount /var/run/docker.sock)")
	}
	cfg := modtest.Config(t, "firebird:\n  host: h\n  database: /var/lib/firebird/data/test.fdb\n  container: "+name+"\n")
	m := New(cfg, docker.New("/var/run/docker.sock"))
	env := modtest.Env(t, m, cfg, modtest.NewClock(time.Now()))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if r := m.Check(ctx); !r.Available {
		t.Fatal(r.Reason)
	}
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := m.Collect(ctx, core.ProfileLight); err != nil {
			t.Fatal(err)
		}
	}
	var logs, conf int
	env.Store.DB().QueryRow("SELECT COUNT(*) FROM fb_log").Scan(&logs)
	env.Store.DB().QueryRow("SELECT COUNT(*) FROM config_change WHERE module = 'fb-log' AND key = 'firebird.conf:WireCrypt'").Scan(&conf)
	if logs == 0 || conf != 1 {
		t.Errorf("log rows %d, WireCrypt baseline rows %d (want >0 and 1: the second read adds nothing)", logs, conf)
	}
}
