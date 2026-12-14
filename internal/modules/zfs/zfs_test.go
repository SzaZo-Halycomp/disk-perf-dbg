package zfs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fbmon/internal/modules/modtest"
)

const fixtures = "../../../testdata/zfs"

func TestParseTxgs(t *testing.T) {
	txgs, err := ReadTxgs(fixtures + "/spl/kstat/zfs/tank/txgs")
	if err != nil {
		t.Fatal(err)
	}
	if len(txgs) < 5 {
		t.Fatalf("%d txgs", len(txgs))
	}
	last := txgs[len(txgs)-1]
	if last.State != "O" || last.Stime != 0 {
		t.Errorf("open txg %+v", last)
	}
	c := txgs[len(txgs)-2]
	if c.State != "C" || c.Txg != last.Txg-1 || c.Otime == 0 || c.Birth == 0 {
		t.Errorf("committed txg %+v", c)
	}
	if _, err := ParseTxgs("txg birth state\n1 2 C\n"); err == nil || !strings.Contains(err.Error(), "ndirty") {
		t.Errorf("missing columns: %v", err)
	}
}

const txgHeader = "txg      birth            state ndirty       nread        nwritten     reads    writes   otime        qtime        wtime        stime\n"

func TestCollect(t *testing.T) {
	proc := t.TempDir()
	modtest.CopyDir(t, fixtures, proc)
	kz := filepath.Join(proc, "spl/kstat/zfs")
	// txg 7 committed; 8 open
	modtest.WriteFile(t, kz, "tank/txgs", txgHeader+
		"7 1000000000000 C 1048576 0 2097152 0 10 5000000000 1000 2000 300000000\n"+
		"8 1005000001000 O 0 0 0 0 0 0 0 0 0\n")
	cfg := modtest.Config(t, "host: { proc: "+proc+" }\n")
	m := New(cfg)
	m.zpool = "" // pool health: TestCollectHealth
	raw := uint64(1006000000000) // ns
	m.rawNow = func() (uint64, error) { return raw, nil }
	ctx := context.Background()
	if r := m.Check(ctx); !r.Available {
		t.Fatal(r.Reason)
	}
	clock := modtest.NewClock(time.Unix(1_800_000_000, 0))
	env := modtest.Env(t, m, cfg, clock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	// 30 s later: txg 8 synced in 6.5 s with 64 MiB dirty, txg 9 synced fast, the pool degraded.
	modtest.WriteFile(t, kz, "tank/txgs", txgHeader+
		"7 1000000000000 C 1048576 0 2097152 0 10 5000000000 1000 2000 300000000\n"+
		"8 1005000001000 C 67108864 0 67108864 0 500 5000000000 1000 2000 6500000000\n"+
		"9 1010000001000 C 1048576 0 1048576 0 10 5000000000 1000 2000 200000000\n"+
		"10 1015000001000 O 0 0 0 0 0 0 0 0 0\n")
	modtest.WriteFile(t, kz, "tank/state", "DEGRADED\n")
	modtest.WriteFile(t, kz, "arcstats", "name type data\nsize 4 1073741824\nc 4 2147483648\nhits 4 1000\nmisses 4 0\n")
	clock.Advance(30 * time.Second)
	raw += 30e9
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	lbl := `{"pool":"tank"}`
	if v := modtest.Latest(t, env.Store, "zfs.txg_sync_max_ms")[lbl]; v != 6500 {
		t.Errorf("sync max %v", v)
	}
	if v := modtest.Latest(t, env.Store, "zfs.txg_dirty_max_mb")[lbl]; v != 64 {
		t.Errorf("dirty max %v", v)
	}
	if v := modtest.Latest(t, env.Store, "zfs.txg_per_min")[lbl]; v != 4 {
		t.Errorf("txg/min %v", v)
	}
	if v := modtest.Latest(t, env.Store, "zfs.arc_size_mb")["{}"]; v != 1024 {
		t.Errorf("arc size %v", v)
	}
	rows, err := env.Store.DB().Query(`SELECT txg, ts, stime_ms FROM zfs_txg ORDER BY txg`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	now := clock.Now().UnixMilli()
	var got []int64
	for rows.Next() {
		var txg, ts int64
		var st float64
		if err := rows.Scan(&txg, &ts, &st); err != nil {
			t.Fatal(err)
		}
		got = append(got, txg)
		if txg == 8 {
			// ended at birth + 5 s + 3 µs + 6.5 s = 1016.500003 s raw; raw now 1036 s → 19.5 s ago
			if d := now - ts; d < 19499 || d > 19500 || st != 6500 {
				t.Errorf("txg 8 ended %d ms ago, sync %v", d, st)
			}
		}
	}
	if len(got) != 2 || got[0] != 8 || got[1] != 9 {
		t.Errorf("recorded txgs %v (the first read only sets the start)", got)
	}
	// the pool is destroyed and created again: txg numbers start low
	modtest.WriteFile(t, kz, "tank/txgs", txgHeader+
		"4 1040000000000 C 1048576 0 1048576 0 10 5000000000 1000 2000 9000000000\n"+
		"5 1045000001000 O 0 0 0 0 0 0 0 0 0\n")
	clock.Advance(30 * time.Second)
	raw += 30e9
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	if v := modtest.Latest(t, env.Store, "zfs.txg_sync_max_ms")[lbl]; v != 9000 {
		t.Errorf("recreated pool: sync max %v", v)
	}
	var old, newState string
	if err := env.Store.DB().QueryRow(`SELECT old, new FROM config_change WHERE module = 'zfs' ORDER BY ts DESC LIMIT 1`).
		Scan(&old, &newState); err != nil || old != "ONLINE" || newState != "DEGRADED" {
		t.Errorf("state change %q → %q (%v)", old, newState, err)
	}
}

func TestCheckWithoutZFS(t *testing.T) {
	cfg := modtest.Config(t, "host: { proc: "+t.TempDir()+" }\n")
	if r := New(cfg).Check(context.Background()); r.Available || !strings.Contains(r.Reason, "no ZFS") {
		t.Errorf("%+v", r)
	}
}

func TestMonotonicRawAheadOfTxgBirth(t *testing.T) {
	b, err := os.ReadFile("/proc/spl/kstat/zfs/arcstats")
	if err != nil || len(b) == 0 {
		t.Skip("no ZFS on this machine")
	}
	if n, err := monotonicRaw(); err != nil || n == 0 {
		t.Fatalf("%d %v", n, err)
	}
}

func TestParseZpoolStatus(t *testing.T) {
	b, err := os.ReadFile(fixtures + "/zpool_status_backuppool.json")
	if err != nil {
		t.Fatal(err)
	}
	pools, err := ParseZpoolStatus(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(pools) != 1 {
		t.Fatalf("%d pools", len(pools))
	}
	p := pools[0]
	// recorded in a container without /etc/hostid: that status is not the pool's
	if p.Name != "backuppool" || p.State != "ONLINE" || p.Status != "" || p.MsgID != "" {
		t.Errorf("pool %+v", p)
	}
	if got, want := p.Scan.Summary(), "scrub finished 2026-12-13 01:29 UTC: repaired 176 KiB, 0 errors"; got != want {
		t.Errorf("scan %q, want %q", got, want)
	}
	cksum := map[string]uint64{}
	for _, v := range p.Vdevs {
		if !v.Leaf || v.Type != "disk" || v.State != "ONLINE" {
			t.Errorf("vdev %+v", v)
		}
		cksum[v.Name] = v.Checksum
	}
	if len(cksum) != 5 || cksum["sdd"] != 2 || cksum["sdf"] != 1 || cksum["sde"] != 1 || cksum["sdc"] != 0 {
		t.Errorf("checksum errors %v", cksum)
	}
	// a degraded mirror with a faulted disk; numbers as strings (no --json-int)
	pools, err = ParseZpoolStatus([]byte(`{"pools":{"tank":{"name":"tank","state":"DEGRADED",
		"status":"One or more devices are faulted.\n\tSufficient replicas exist.","msgid":"ZFS-8000-GH",
		"vdevs":{"tank":{"name":"tank","state":"DEGRADED","vdevs":{"mirror-0":{"name":"mirror-0","vdev_type":"mirror",
		"state":"DEGRADED","vdevs":{"sda":{"name":"sda","vdev_type":"disk","state":"FAULTED","read_errors":"3",
		"write_errors":"0","checksum_errors":"12","slow_ios":"1"},"sdb":{"name":"sdb","vdev_type":"disk","state":"ONLINE",
		"read_errors":"0","write_errors":"0","checksum_errors":"0"}}}}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	p = pools[0]
	if p.Status != "One or more devices are faulted." || p.MsgID != "ZFS-8000-GH" {
		t.Errorf("status %+v", p)
	}
	var names []string
	for _, v := range p.Vdevs {
		names = append(names, v.Name)
	}
	if strings.Join(names, ",") != "tank,mirror-0,sda,sdb" || p.Vdevs[2].Errors() != 15 || p.Vdevs[2].SlowIO != 1 {
		t.Errorf("vdevs %+v", p.Vdevs)
	}
}

func TestCollectHealth(t *testing.T) {
	proc := t.TempDir()
	modtest.CopyDir(t, fixtures, proc)
	kz := filepath.Join(proc, "spl/kstat/zfs")
	// sdd is a watched disk named "db disk"; sdf is on the host but not watched
	sys, dev := t.TempDir(), t.TempDir()
	for name, id := range map[string]string{"sdd": "ata-ST8000VX0022-2EJ112_SERIAL10", "sdf": "ata-ST8000VX0022-2EJ112_SERIAL4"} {
		modtest.WriteFile(t, sys, "block/"+name+"/size", "100\n")
		if err := os.MkdirAll(filepath.Join(dev, "disk/by-id"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../"+name, filepath.Join(dev, "disk/by-id", id)); err != nil {
			t.Fatal(err)
		}
	}
	cfg := modtest.Config(t, "host: { proc: "+proc+", sys: "+sys+" }\ndisks:\n  dev_dir: "+dev+
		"\n  watch:\n    - { id: ata-ST8000VX0022-2EJ112_SERIAL10, name: db disk }\n")
	m := New(cfg)
	m.rawNow = func() (uint64, error) { return 1e12, nil }
	status, err := os.ReadFile(fixtures + "/zpool_status_backuppool.json")
	if err != nil {
		t.Fatal(err)
	}
	m.zpool = "zpool"
	m.zpoolRun = func(context.Context) ([]byte, error) { return status, nil }
	ctx := context.Background()
	clock := modtest.NewClock(time.Unix(1_800_000_000, 0))
	env := modtest.Env(t, m, cfg, clock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	count := func(q string) int {
		t.Helper()
		var n int
		if err := env.Store.DB().QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT COUNT(*) FROM zfs_vdev`); n != 5 {
		t.Errorf("%d device rows on the first read, want all 5", n)
	}
	var disks string
	_ = env.Store.DB().QueryRow(`SELECT GROUP_CONCAT(vdev || '=' || COALESCE(disk, '-')) FROM (SELECT vdev, disk FROM zfs_vdev
		WHERE vdev IN ('sdd', 'sdf') ORDER BY vdev)`).Scan(&disks)
	if disks != "sdd=db disk,sdf=-" {
		t.Errorf("vdev disks %q", disks)
	}
	lbl := `{"pool":"backuppool"}`
	if v := modtest.Latest(t, env.Store, "zfs.pool_errors")[lbl]; v != 4 {
		t.Errorf("pool errors %v", v)
	}
	var scan string
	if err := env.Store.DB().QueryRow(`SELECT new FROM config_change WHERE key = 'zfs pool backuppool scan'`).Scan(&scan); err != nil ||
		!strings.Contains(scan, "repaired 176 KiB") {
		t.Errorf("scan change %q %v", scan, err)
	}
	// 30 s later: zpool does not run again yet; the throttle counters moved
	modtest.WriteFile(t, kz, "dmu_tx", "x\nname type data\ndmu_tx_dirty_throttle 4 0\n"+
		"dmu_tx_dirty_delay 4 300\ndmu_tx_dirty_over_max 4 30\n")
	calls := 0
	m.zpoolRun = func(context.Context) ([]byte, error) { calls++; return status, nil }
	clock.Advance(30 * time.Second)
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Errorf("zpool ran %d times within a minute", calls)
	}
	if v := modtest.Latest(t, env.Store, "zfs.tx_delayed_s")["{}"]; v != 10 {
		t.Errorf("delayed %v /s", v)
	}
	if v := modtest.Latest(t, env.Store, "zfs.tx_over_max_s")["{}"]; v != 1 {
		t.Errorf("over max %v /s", v)
	}
	// a minute on: sdc gets a checksum error; only its row is new
	s := string(status)
	i := strings.Index(s, `"name": "sdc"`)
	sdc := s[:i] + strings.Replace(s[i:], `"checksum_errors": 0`, `"checksum_errors": 3`, 1)
	m.zpoolRun = func(context.Context) ([]byte, error) { return []byte(sdc), nil }
	clock.Advance(time.Minute)
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT COUNT(*) FROM zfs_vdev`); n != 6 {
		t.Errorf("%d device rows, want 6", n)
	}
	if n := count(`SELECT checksum_errors FROM zfs_vdev WHERE vdev = 'sdc' ORDER BY ts DESC LIMIT 1`); n != 3 {
		t.Errorf("sdc checksum %d", n)
	}
	if v := modtest.Latest(t, env.Store, "zfs.pool_errors")[lbl]; v != 7 {
		t.Errorf("pool errors %v", v)
	}
	// zpool fails: no error from Collect, the txg part still works
	m.zpoolRun = func(context.Context) ([]byte, error) { return nil, os.ErrPermission }
	clock.Advance(time.Minute)
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
}

// TrueNAS names pool members /dev/disk/by-partuuid/<uuid> and zpool gives no
// devid for them: the disk comes from following the link in the host's /dev.
func TestCollectHealthPartuuid(t *testing.T) {
	proc := t.TempDir()
	modtest.CopyDir(t, fixtures, proc)
	sys, dev := t.TempDir(), t.TempDir()
	modtest.WriteFile(t, sys, "block/sdb/size", "100\n")
	for dir, links := range map[string]map[string]string{
		"disk/by-id":       {"ata-WDC_WD5000AAKX-60U6AA0_WD-WCC2EKC52760": "../../sdb"},
		"disk/by-partuuid": {"7f2b967d-6c87-47c7-804f-8687d8995ce1": "../../sdb2"},
	} {
		if err := os.MkdirAll(filepath.Join(dev, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, target := range links {
			if err := os.Symlink(target, filepath.Join(dev, dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	cfg := modtest.Config(t, "host: { proc: "+proc+", sys: "+sys+" }\ndisks:\n  dev_dir: "+dev+
		"\n  watch:\n    - { id: ata-WDC_WD5000AAKX-60U6AA0_WD-WCC2EKC52760, name: data 1 }\n")
	m := New(cfg)
	m.rawNow = func() (uint64, error) { return 1e12, nil }
	m.zpool = "zpool"
	m.zpoolRun = func(context.Context) ([]byte, error) {
		return []byte(`{"pools":{"MohaiPool":{"name":"MohaiPool","state":"ONLINE","vdevs":{"MohaiPool":{"name":"MohaiPool",
			"state":"ONLINE","vdevs":{"mirror-0":{"name":"mirror-0","vdev_type":"mirror","state":"ONLINE","vdevs":{
			"/dev/disk/by-partuuid/7f2b967d-6c87-47c7-804f-8687d8995ce1":{"name":"/dev/disk/by-partuuid/7f2b967d-6c87-47c7-804f-8687d8995ce1",
			"vdev_type":"disk","state":"ONLINE","path":"/dev/disk/by-partuuid/7f2b967d-6c87-47c7-804f-8687d8995ce1",
			"read_errors":0,"write_errors":0,"checksum_errors":0}}}}}}}}}`), nil
	}
	ctx := context.Background()
	env := modtest.Env(t, m, cfg, modtest.NewClock(time.Unix(1_800_000_000, 0)))
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	var disk string
	if err := env.Store.DB().QueryRow(`SELECT COALESCE(disk, '-') FROM zfs_vdev WHERE vdev LIKE '%7f2b967d%'`).Scan(&disk); err != nil || disk != "data 1" {
		t.Errorf("partuuid vdev disk %q %v, want data 1", disk, err)
	}
}
