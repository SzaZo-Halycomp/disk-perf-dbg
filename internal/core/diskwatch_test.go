package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiskWatchInFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fbmon.yaml")
	if err := os.WriteFile(path, []byte("# mine\nserver:\n  listen: \"0.0.0.0:8080\"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if l, saved := cfg.Watch.List(); saved || len(l) != 0 || cfg.Disks.DevDir != "/host/dev" {
		t.Fatalf("fresh config: %v %v %q", l, saved, cfg.Disks.DevDir)
	}
	cfg.Watch.SetPersist(func(l []WatchedDisk) error { return SetDiskWatchInFile(path, l) })
	first := []WatchedDisk{{ID: "ata-ST8000VX0022-2EJ112_ZA19MEDL", Name: "ST8000VX0022 …MEDL"}, {ID: "ata-X_1", Name: `a "quoted": name`}}
	if ok, err := cfg.Watch.SaveFirst(first); !ok || err != nil {
		t.Fatalf("first save %v %v", ok, err)
	}
	if ok, _ := cfg.Watch.SaveFirst(first[:1]); ok {
		t.Error("saved again over a saved choice")
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "# mine") {
		t.Errorf("comment lost:\n%s", data)
	}
	again, err := ParseConfig(data)
	if err != nil {
		t.Fatal(err)
	}
	l, saved := again.Watch.List()
	if !saved || len(l) != 2 || l[1].Name != `a "quoted": name` {
		t.Errorf("reloaded %v %v\n%s", l, saved, data)
	}
	// an empty choice is a choice: watch nothing
	if err := cfg.Watch.Set(nil); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	again, _ = ParseConfig(data)
	if l, saved := again.Watch.List(); !saved || len(l) != 0 {
		t.Errorf("empty list reloaded %v %v\n%s", l, saved, data)
	}
	// a failing save changes nothing
	cfg.Watch.SetPersist(func([]WatchedDisk) error { return errors.New("read-only") })
	if err := cfg.Watch.Set(first); err == nil {
		t.Error("no error")
	}
	if l, _ := cfg.Watch.List(); len(l) != 0 {
		t.Errorf("list changed on a failed save: %v", l)
	}
}
