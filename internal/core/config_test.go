package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultsMatchSpec(t *testing.T) {
	cfg, err := ParseConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Listen != "0.0.0.0:8080" || cfg.Storage.Path != "/data/fbmon.db" {
		t.Errorf("server/storage defaults: %+v %+v", cfg.Server, cfg.Storage)
	}
	if cfg.Report.SQLDetail != SQLDetailNone {
		t.Errorf("sql_detail default = %q", cfg.Report.SQLDetail)
	}
	if cfg.Firebird != nil {
		t.Error("firebird must be nil when the file has no firebird section")
	}
	host, ok := cfg.Module("host")
	if !ok || !host.IsEnabled() || host.Light != 30*time.Second || host.Detailed != 5*time.Second {
		t.Errorf("host module default: %+v", host)
	}
	if smart, _ := cfg.Module("smart"); smart.Light != time.Hour {
		t.Errorf("smart light = %v, want 1h", smart.Light)
	}
	if tj, _ := cfg.Module("truenas-jobs"); tj.IsEnabled() {
		t.Error("truenas-jobs must be disabled by default")
	}
	if nl, _ := cfg.Module("net-latency"); nl.Light != 0 || nl.Extra["stall_ms"] != 1000 {
		t.Errorf("net-latency default: %+v", nl)
	}
	if len(cfg.Modules) != 18 {
		t.Errorf("got %d default modules, want 18 (17 from SPEC §8 + demo)", len(cfg.Modules))
	}
	if np, _ := cfg.Module("net-path"); np.IsEnabled() {
		t.Error("net-path must be disabled by default (network watch turns it on)")
	}
}

func TestPartialModuleEntryKeepsDefaults(t *testing.T) {
	cfg, err := ParseConfig([]byte(`
modules:
  fsync-probe: { enabled: true, dir: /elsewhere }
  disks: { enabled: false }
  host: { light: 10s, detailed: 1s }
`))
	if err != nil {
		t.Fatal(err)
	}
	fp, _ := cfg.Module("fsync-probe")
	if fp.Light != 30*time.Second || fp.Extra["dir"] != "/elsewhere" || fp.Extra["count"] != 5 {
		t.Errorf("fsync-probe merged wrong: %+v", fp)
	}
	if d, _ := cfg.Module("disks"); d.IsEnabled() || d.Extra["include"] != "^(sd|nvme|zd)" {
		t.Errorf("disks merged wrong: %+v", d)
	}
	if h, _ := cfg.Module("host"); h.Light != 10*time.Second || h.Detailed != time.Second {
		t.Errorf("host intervals: %+v", h)
	}
	if _, ok := cfg.Module("zfs"); !ok {
		t.Error("modules not named in the file must keep their defaults")
	}
}

func TestPartialSectionKeepsDefaults(t *testing.T) {
	cfg, err := ParseConfig([]byte("incidents:\n  thresholds:\n    fsync_ms: 900\n"))
	if err != nil {
		t.Fatal(err)
	}
	th := cfg.Incidents.Thresholds
	if th.FsyncMs != 900 || th.ProbeCommitMs != 2000 || cfg.Incidents.BurstMinutes != 10 {
		t.Errorf("incidents merged wrong: %+v", cfg.Incidents)
	}
}

func TestFirebirdSectionAndSecret(t *testing.T) {
	t.Setenv("MY_FB_PW", "s3cret")
	cfg, err := ParseConfig([]byte("firebird:\n  host: firebird\n  database: /db/x.fdb\n  password_env: MY_FB_PW\n"))
	if err != nil {
		t.Fatal(err)
	}
	fb := cfg.Firebird
	if fb == nil || fb.Host != "firebird" || fb.Port != 3050 || fb.User != "SYSDBA" {
		t.Fatalf("firebird defaults: %+v", fb)
	}
	if fb.Password != "s3cret" {
		t.Error("password not read from password_env")
	}
}

func TestEnvOverrides(t *testing.T) {
	t.Setenv(EnvListen, "127.0.0.1:9999")
	t.Setenv(EnvDBPath, "/tmp/x.db")
	cfg, err := ParseConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Listen != "127.0.0.1:9999" || cfg.Storage.Path != "/tmp/x.db" {
		t.Errorf("env overrides not applied: %+v %+v", cfg.Server, cfg.Storage)
	}
}

func TestValidation(t *testing.T) {
	cases := map[string]string{
		"sql_detail later level": "report:\n  sql_detail: full\n",
		"sql_detail unknown":     "report:\n  sql_detail: all\n",
		"bad duration":           "modules:\n  host: { light: soon }\n",
		"bad timezone":           "server:\n  timezone: Mars/Olympus\n",
		"bad log level":          "server:\n  log_level: loud\n",
		"retention order":        "storage:\n  raw_retention_days: 30\n  rollup_retention_days: 7\n",
		"one interval only":      "modules:\n  newmod: { light: 5s }\n",
		"firebird port":          "firebird:\n  host: h\n  database: d\n  port: 70000\n",
		"firebird wire crypt":    "firebird:\n  host: h\n  database: d\n  wire_crypt: maybe\n",
	}
	for name, yml := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseConfig([]byte(yml)); err == nil {
				t.Errorf("no error for %q", yml)
			}
		})
	}
}

func TestLoadConfigMissingFile(t *testing.T) {
	cfg, found, err := LoadConfig(filepath.Join(t.TempDir(), "none.yaml"))
	if err != nil || found || cfg == nil {
		t.Fatalf("missing file: cfg=%v found=%v err=%v", cfg != nil, found, err)
	}
}

func TestLoadConfigReportsPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fbmon.yaml")
	if err := os.WriteFile(path, []byte("server: [not, a, map]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, found, err := LoadConfig(path)
	if err == nil || !found || !strings.Contains(err.Error(), path) {
		t.Fatalf("want an error naming %s, got found=%v err=%v", path, found, err)
	}
}

// The example file shipped in deploy/ must load as it is.
func TestExampleConfigLoads(t *testing.T) {
	data, err := os.ReadFile("../../deploy/fbmon.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseConfig(data)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Firebird == nil || cfg.Firebird.Container == "" {
		t.Error("example config should have a firebird section")
	}
}

// The fbmon.yaml excerpts next to the compose examples (SPEC §11) must load.
func TestExampleExcerptsLoad(t *testing.T) {
	files, err := filepath.Glob("../../deploy/examples/*.fbmon.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no excerpts found: %v", err)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseConfig(data); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// The network watch excerpt runs only what it needs (ADR 007): every module
// the defaults switch on is listed and off, except host, ping and net-path.
func TestNetworkWatchExcerpt(t *testing.T) {
	data, err := os.ReadFile("../../deploy/examples/network-watch.fbmon.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseConfig(data)
	if err != nil {
		t.Fatal(err)
	}
	on := map[string]bool{}
	for name, m := range cfg.Modules {
		if m.IsEnabled() {
			on[name] = true
		}
	}
	if len(on) != 3 || !on["host"] || !on["ping"] || !on["net-path"] {
		t.Errorf("enabled modules %v", on)
	}
	if p, _ := cfg.Module("ping"); p.Light != 2*time.Second || p.Int("count", 0) != 1 || !p.Bool("discover", false) {
		t.Errorf("ping %+v", p)
	}
}
