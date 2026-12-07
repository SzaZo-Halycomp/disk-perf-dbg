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
