package smart

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"fbmon/internal/modules/modtest"
)

const fixtures = "../../../testdata/smart"

func load(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtures, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParse(t *testing.T) {
	hdd := Parse(load(t, "sdb.json"))
	if hdd.State != "ok" || hdd.Model != "TOSHIBA DT01ACA050" || *hdd.Rotation != 7200 || *hdd.Temp != 28 ||
		*hdd.POH != 15348 || *hdd.LoadCycles != 1296 || *hdd.Realloc != 0 || *hdd.Pending != 0 || *hdd.CRC != 0 ||
		hdd.APM != "off" {
		t.Errorf("hdd %+v", hdd)
	}
	ssd := Parse(load(t, "sda.json"))
	if ssd.State != "ok" || *ssd.Rotation != 0 || ssd.LoadCycles != nil || ssd.APM != "" || *ssd.Temp != 21 {
		t.Errorf("ssd %+v", ssd)
	}
	if sb := Parse(load(t, "sdc.json")); sb.State != "standby" || !strings.Contains(sb.Message, "STANDBY") {
		t.Errorf("standby %+v", sb)
	}
	denied := `{"smartctl":{"exit_status":2,"messages":[{"string":"Smartctl open device: /dev/sdz failed: Permission denied","severity":"error"}]}}`
	if e := Parse([]byte(denied)); e.State != "error" || !strings.Contains(e.Message, "Permission denied") {
		t.Errorf("denied %+v", e)
	}
	if rawCount("0 (Average 0)", 99) != 0 || rawCount("", 1<<40|7) != 7 {
		t.Error("rawCount")
	}
}

func TestSMR(t *testing.T) {
	for _, c := range []struct {
		family, model, zoned string
		want                 bool
	}{
		{"", "WDC WD40EFAX-68JH4N0", "none", true},
		{"", "WDC WD40EFRX-68N32N0", "none", false}, // CMR Red
		{"", "WDC WD40EFZX-68AWUN0", "none", false}, // Red Plus (CMR)
		{"", "ST8000DM004-2CX188", "", true},
		{"", "ST8000VN004-2M2101", "", false}, // IronWolf (CMR)
		{"", "TOSHIBA HDWD260", "", true},
		{"", "TOSHIBA DT01ACA050", "none", false},
		{"Western Digital Blue (SMR)", "WDC WD20EZAZ-00GGJB0", "", true},
		{"", "SAMSUNG MZ7PD128HCFV-000H1", "host-managed\n", true},
	} {
		if got, why := SMR(c.family, c.model, c.zoned); got != c.want {
			t.Errorf("%s/%s: %v (%s)", c.family, c.model, got, why)
		}
	}
}

func TestCollect(t *testing.T) {
	sys, dev := t.TempDir(), t.TempDir()
	for _, d := range []string{"sda", "sdb", "sdc", "loop0"} {
		modtest.WriteFile(t, sys, "block/"+d+"/queue/zoned", "none\n")
		modtest.WriteFile(t, dev, d, "")
	}
	// no udev links here: the disks' IDs are dev-<name>
	cfg := modtest.Config(t, "host: { sys: "+sys+" }\ndisks:\n  dev_dir: "+dev+"\n  watch:\n"+
		"    - { id: dev-sda, name: sda }\n    - { id: dev-sdb, name: sdb }\n    - { id: dev-sdc, name: sdc }\n")
	m := New(cfg)
	sdb := string(load(t, "sdb.json"))
	m.run = func(_ context.Context, path, kind string) ([]byte, error) {
		if kind != "sat" {
			return nil, errors.New("kind " + kind)
		}
		switch filepath.Base(path) {
		case "sda":
			return load(t, "sda.json"), nil
		case "sdb":
			return []byte(sdb), nil
		case "sdc":
			return load(t, "sdc.json"), nil
		}
		return nil, errors.New("unexpected " + path)
	}
	ctx := context.Background()
	clock := modtest.NewClock(time.Unix(1_800_000_000, 0))
	env := modtest.Env(t, m, cfg, clock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	// an hour later sdb parked its heads 30 more times and got a pending sector
	sdb = setRaw(t, sdb, map[string]int64{"Load_Cycle_Count": 1326, "Current_Pending_Sector": 1})
	clock.Advance(time.Hour)
	// a restart in between: the rate comes from the stored snapshot
	m2 := New(cfg)
	m2.run = m.run
	if err := m2.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m2.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	if v := modtest.Latest(t, env.Store, "smart.load_cycles_per_h")[`{"disk":"sdb"}`]; v != 30 {
		t.Errorf("load cycles/h %v", v)
	}
	var alert string
	var n int
	_ = env.Store.DB().QueryRow(`SELECT alert FROM smart_snapshot WHERE dev = 'sdb' ORDER BY ts DESC LIMIT 1`).Scan(&alert)
	if !strings.Contains(alert, "30 load cycles/h") || !strings.Contains(alert, "pending sectors 0 → 1") {
		t.Errorf("alert %q", alert)
	}
	_ = env.Store.DB().QueryRow(`SELECT COUNT(*) FROM smart_snapshot WHERE dev = 'sdc' AND state = 'standby'`).Scan(&n)
	if n != 2 {
		t.Errorf("standby rows %d", n)
	}
	_ = env.Store.DB().QueryRow(`SELECT COUNT(*) FROM smart_snapshot WHERE dev = 'loop0'`).Scan(&n)
	if n != 0 {
		t.Error("loop device read")
	}
}

func TestCheck(t *testing.T) {
	cfg := modtest.Config(t, "host: { sys: "+t.TempDir()+" }\nmodules:\n  smart: { smartctl: /nonexistent/smartctl }\n")
	if r := New(cfg).Check(context.Background()); r.Available || !strings.Contains(r.Reason, "smartctl") {
		t.Errorf("%+v", r)
	}
}

// setRaw sets attributes' raw values in smartctl JSON.
func setRaw(t *testing.T, js string, set map[string]int64) string {
	t.Helper()
	var j map[string]any
	if err := json.Unmarshal([]byte(js), &j); err != nil {
		t.Fatal(err)
	}
	for _, a := range j["ata_smart_attributes"].(map[string]any)["table"].([]any) {
		a := a.(map[string]any)
		if v, ok := set[a["name"].(string)]; ok {
			a["raw"] = map[string]any{"value": v, "string": strconv.FormatInt(v, 10)}
		}
	}
	b, _ := json.Marshal(j)
	return string(b)
}
