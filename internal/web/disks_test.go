package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fbmon/internal/core"
)

func TestDisksAPI(t *testing.T) {
	e := newAPIEnv(t)
	sys, dev := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(dev, "disk/by-id"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{"sda": "ata-TOSHIBA_DT01ACA050_26DP10TAS", "sdb": "ata-NEW_DISK_X1"} {
		if err := os.MkdirAll(filepath.Join(sys, "block", name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../"+name, filepath.Join(dev, "disk/by-id", id)); err != nil {
			t.Fatal(err)
		}
	}
	// watched: sda, and one that was unplugged
	w := core.NewDiskWatch(&[]core.WatchedDisk{{ID: "ata-TOSHIBA_DT01ACA050_26DP10TAS", Name: "system"},
		{ID: "ata-GONE_Y2", Name: "old"}})
	var saved []core.WatchedDisk
	w.SetPersist(func(l []core.WatchedDisk) error { saved = l; return nil })
	e.srv.deps.Disks = &DisksDeps{Watch: w, Sys: sys, DevDir: dev}

	var got disksAnswer
	e.do("GET", "/api/disks", "", 200, &got)
	if !got.Saved || len(got.Disks) != 3 {
		t.Fatalf("%+v", got)
	}
	byName := map[string]DiskRow{}
	for _, d := range got.Disks {
		byName[d.Name] = d
	}
	if d := byName["system"]; !d.Watched || !d.Present || d.Dev != "sda" {
		t.Errorf("system %+v", d)
	}
	if d := byName["old"]; !d.Watched || d.Present || d.ID != "ata-GONE_Y2" {
		t.Errorf("unplugged %+v", d)
	}
	if d := byName["NEW DISK X1"]; d.Watched || !d.Present || d.Dev != "sdb" {
		t.Errorf("new disk %+v (all: %+v)", d, got.Disks)
	}
	e.do("PUT", "/api/disks", `{"watch":[{"id":"ata-NEW_DISK_X1","name":"db"},{"id":"ata-TOSHIBA_DT01ACA050_26DP10TAS","name":"system"}]}`, 200, &got)
	if len(saved) != 2 || saved[0].Name != "db" {
		t.Errorf("saved %v", saved)
	}
	var bad apiError
	e.do("PUT", "/api/disks", `{"watch":[{"id":"a","name":"x"},{"id":"b","name":"x"}]}`, 400, &bad)
	if !strings.Contains(bad.Error, "two disks named") {
		t.Errorf("%v", bad)
	}
	e.do("PUT", "/api/disks", `{}`, 400, nil)
}
