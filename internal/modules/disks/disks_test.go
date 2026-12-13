package disks

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/modules/modtest"
)

const fixtures = "../../../testdata/proc"

func TestReadDiskstats(t *testing.T) {
	all, err := readDiskstats(fixtures + "/diskstats")
	if err != nil {
		t.Fatal(err)
	}
	sda := all["sda"]
	if sda.reads != 359986 || sda.writes != 11825760 || !sda.hasFlush || sda.flushes != 4489052 || sda.flushMs != 8922529 {
		t.Errorf("sda %+v", sda)
	}
	if sdc := all["sdc"]; sdc.hasFlush || sdc.writes != 200 || sdc.weightedMs != 450 {
		t.Errorf("sdc (11 fields) %+v", sdc)
	}
	if _, ok := all["sda1"]; !ok {
		t.Error("partition line not parsed")
	}
}

// compute must follow iostat -x: values checked by hand.
func TestComputeLikeIostat(t *testing.T) {
	p := counters{reads: 100, readSectors: 1000, readMs: 50, writes: 1000, writeSectors: 20000, writeMs: 3000,
		ioMs: 1000, weightedMs: 5000, flushes: 10, flushMs: 200, hasFlush: true}
	c := counters{reads: 300, readSectors: 5000, readMs: 450, writes: 1500, writeSectors: 40480, writeMs: 4000,
		ioMs: 1500, weightedMs: 7000, flushes: 30, flushMs: 1200, hasFlush: true}
	s, ok := compute(p, c, 2000) // 2 s
	if !ok {
		t.Fatal("not ok")
	}
	want := stats{rS: 100, wS: 250, rkBs: 1000, wkBs: 5120, rAwait: 2, wAwait: 2, fS: 10, fAwait: 50, aquSz: 1, util: 25}
	if s != want {
		t.Errorf("got  %+v\nwant %+v", s, want)
	}
	idle, _ := compute(c, c, 1000)
	if idle.rAwait != -1 || idle.wAwait != -1 || idle.fAwait != -1 || idle.util != 0 {
		t.Errorf("idle device: %+v", idle)
	}
	back := c
	back.writes = 1
	if _, ok := compute(c, back, 1000); ok {
		t.Error("counter going back not detected")
	}
}

func TestCollectFiltersAndRecordsInfo(t *testing.T) {
	ctx := context.Background()
	proc, sys := t.TempDir(), t.TempDir()
	modtest.CopyDir(t, fixtures, proc)
	modtest.WriteFile(t, proc, "diskstats", ""+
		"   8 0 sda 100 0 1000 50 1000 0 20000 3000 0 1000 5000 0 0 0 0 10 200\n"+
		"   8 1 sda1 100 0 1000 50 1000 0 20000 3000 0 1000 5000 0 0 0 0 10 200\n"+
		"   7 0 loop0 1 0 8 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n")
	modtest.WriteFile(t, sys, "block/sda/device/model", "Samsung SSD 870\n")
	modtest.WriteFile(t, sys, "block/sda/queue/rotational", "0\n")
	modtest.WriteFile(t, sys, "block/sda/size", "1953525168\n")
	modtest.WriteFile(t, sys, "block/loop0/size", "0\n")

	cfg := modtest.Config(t, "host:\n  proc: "+proc+"\n  sys: "+sys+"\ndisks:\n  dev_dir: "+t.TempDir()+"\n")
	m := New(cfg)
	if r := m.Check(ctx); !r.Available {
		t.Fatalf("check: %s", r.Reason)
	}
	clock := modtest.NewClock(time.UnixMilli(5_000_000))
	env := modtest.Env(t, m, cfg, clock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}
	clock.Advance(2 * time.Second)
	modtest.WriteFile(t, proc, "diskstats", ""+
		"   8 0 sda 300 0 5000 450 1500 0 40480 4000 0 1500 7000 0 0 0 0 30 1200\n"+
		"   8 1 sda1 300 0 5000 450 1500 0 40480 4000 0 1500 7000 0 0 0 0 30 1200\n"+
		"   7 0 loop0 9 0 80 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n")
	if err := m.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}

	// sda has no by-id link here: its ID is dev-sda, its default name model + dev
	lbl := `{"disk":"Samsung SSD 870 sda"}`
	faw := modtest.Latest(t, env.Store, "disk.f_await_ms")
	if len(faw) != 1 || faw[lbl] != 50 {
		t.Errorf("f_await %v: want only sda (no partition, loop filtered by include) = 50", faw)
	}
	if u := modtest.Latest(t, env.Store, "disk.util_pct")[lbl]; u != 25 {
		t.Errorf("util %v", u)
	}

	var n int
	var model string
	var rot int
	var size float64
	row := env.Store.DB().QueryRow("SELECT COUNT(*), MAX(model), MAX(rotational), MAX(size_gb) FROM disk_info")
	if err := row.Scan(&n, &model, &rot, &size); err != nil {
		t.Fatal(err)
	}
	if n != 1 || model != "Samsung SSD 870" || rot != 0 || size != 1000.2 {
		t.Errorf("disk_info: %d rows, %q rot=%d size=%v (want one row: info is written only on change)", n, model, rot, size)
	}
}

func TestBadIncludeRegexp(t *testing.T) {
	cfg := modtest.Config(t, "modules:\n  disks: { include: \"(\" }\n")
	if r := New(cfg).Check(context.Background()); r.Available {
		t.Error("bad regexp accepted")
	}
}

// Only watched disks are read; a disk keeps its series when its sdX changes.
func TestCollectFollowsWatchedDisks(t *testing.T) {
	ctx := context.Background()
	proc, sys, dev := t.TempDir(), t.TempDir(), t.TempDir()
	modtest.CopyDir(t, fixtures, proc)
	link := func(id, to string) {
		t.Helper()
		_ = os.Remove(filepath.Join(dev, "disk/by-id", id))
		if err := os.MkdirAll(filepath.Join(dev, "disk/by-id"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../"+to, filepath.Join(dev, "disk/by-id", id)); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"sdc", "sdd"} {
		modtest.WriteFile(t, sys, "block/"+d+"/size", "100\n")
	}
	link("ata-DB_DISK_A1", "sdc")
	link("ata-OTHER_B2", "sdd")
	cfg := modtest.Config(t, "host:\n  proc: "+proc+"\n  sys: "+sys+"\ndisks:\n  dev_dir: "+dev+
		"\n  watch:\n    - { id: ata-DB_DISK_A1, name: db }\n")
	m := New(cfg)
	if r := m.Check(ctx); !r.Available {
		t.Fatal(r.Reason)
	}
	clock := modtest.NewClock(time.UnixMilli(5_000_000))
	env := modtest.Env(t, m, cfg, clock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	stats := func(c, d string) string {
		return "   8 32 sdc " + c + " 0 1000 50 1000 0 20000 3000 0 1000 5000 0 0 0 0 10 200\n" +
			"   8 48 sdd " + d + " 0 1000 50 1000 0 20000 3000 0 1000 5000 0 0 0 0 10 200\n"
	}
	modtest.WriteFile(t, proc, "diskstats", stats("100", "100"))
	if err := m.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}
	// the db disk is now sdd (the other one took sdc): counters continue under sdd
	link("ata-DB_DISK_A1", "sdd")
	link("ata-OTHER_B2", "sdc")
	clock.Advance(2 * time.Second)
	modtest.WriteFile(t, proc, "diskstats", stats("5", "300"))
	if err := m.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}
	rs := modtest.Latest(t, env.Store, "disk.r_s")
	if len(rs) != 1 || rs[`{"disk":"db"}`] != 100 {
		t.Errorf("r/s %v: want only the db disk, 200 reads in 2 s", rs)
	}
	var devs string
	_ = env.Store.DB().QueryRow(`SELECT GROUP_CONCAT(dev) FROM (SELECT dev FROM disk_info WHERE name = 'db' ORDER BY ts)`).Scan(&devs)
	if devs != "sdc,sdd" {
		t.Errorf("disk_info rows of db: %q (want its move recorded)", devs)
	}
}
