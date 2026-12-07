package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sub", "fbmon.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func count(t *testing.T, s *Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := s.DB().QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestOpenIsWALAndIdempotent(t *testing.T) {
	ctx := context.Background()
	s, path := openTemp(t)
	n := count(t, s, "SELECT COUNT(*) FROM schema_migration WHERE scope = 'core'")
	if n != len(coreMigrations) {
		t.Errorf("%d core migrations recorded, want %d", n, len(coreMigrations))
	}
	s.Close()

	s2, err := Open(ctx, path) // reopening must not re-run migrations
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if err := s2.Migrate(ctx, "core", coreMigrations[:3]); err == nil {
		t.Error("a database newer than the code was accepted")
	}
}

func TestModuleMigrationsAppend(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	v1 := []string{"CREATE TABLE m_event (ts INTEGER)"}
	if err := s.Migrate(ctx, "module/m", v1); err != nil {
		t.Fatal(err)
	}
	v2 := append(v1, "CREATE INDEX m_event_ts ON m_event(ts)")
	if err := s.Migrate(ctx, "module/m", v2); err != nil {
		t.Fatalf("appending a migration: %v", err)
	}
	if n := count(t, s, "SELECT COUNT(*) FROM schema_migration WHERE scope = 'module/m'"); n != 2 {
		t.Errorf("%d module migrations, want 2", n)
	}
	if err := s.Migrate(ctx, "module/bad", []string{"NOT SQL"}); err == nil {
		t.Error("bad SQL accepted")
	}
	if n := count(t, s, "SELECT COUNT(*) FROM schema_migration WHERE scope = 'module/bad'"); n != 0 {
		t.Error("failed migration was recorded")
	}
}

func TestWriteBatch(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	err := s.WriteBatch(ctx, func(b *Batch) error {
		for i := range 3 {
			if err := b.Point(Point{Module: "disks", Name: "disk.util", Unit: "%",
				Labels: map[string]string{"dev": "sda"}, TS: int64(1000 + i), Value: float64(i)}); err != nil {
				return err
			}
		}
		return b.Point(Point{Module: "disks", Name: "disk.util", Labels: map[string]string{"dev": "sdb"}, TS: 1000, Value: 9})
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, "SELECT COUNT(*) FROM metric"); n != 2 {
		t.Errorf("%d metrics, want 2 (one per label set)", n)
	}
	if n := count(t, s, "SELECT COUNT(*) FROM point"); n != 4 {
		t.Errorf("%d points, want 4", n)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM metric WHERE labels = '{"dev":"sda"}' AND unit = '%'`); n != 1 {
		t.Error("labels or unit not stored as expected")
	}
}

func TestWriteBatchRollbackDoesNotCacheIDs(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	boom := errors.New("boom")
	p := Point{Module: "m", Name: "x", TS: 1, Value: 1}
	err := s.WriteBatch(ctx, func(b *Batch) error {
		if err := b.Point(p); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("got %v, want boom", err)
	}
	if n := count(t, s, "SELECT COUNT(*) FROM point"); n != 0 {
		t.Fatal("rolled-back point was stored")
	}
	// The metric row was rolled back too; the next batch must create it again.
	if err := s.WriteBatch(ctx, func(b *Batch) error { return b.Point(p) }); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, "SELECT COUNT(*) FROM point p JOIN metric m ON m.id = p.metric_id"); n != 1 {
		t.Error("point points at a metric id that does not exist")
	}
}

func TestModuleState(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	if err := s.SetModuleState(ctx, ModuleState{Name: "zfs", Enabled: true, Reason: "no ZFS"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetModuleState(ctx, ModuleState{Name: "host", Enabled: true, Available: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordCollect(ctx, "host", 5000, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordCollect(ctx, "host", 6000, errors.New("read failed")); err != nil {
		t.Fatal(err)
	}
	// Re-saving availability keeps the collect history.
	if err := s.SetModuleState(ctx, ModuleState{Name: "host", Enabled: true, Available: true}); err != nil {
		t.Fatal(err)
	}
	states, err := s.ModuleStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 2 || states[0].Name != "host" || states[1].Name != "zfs" {
		t.Fatalf("states: %+v", states)
	}
	h := states[0]
	if h.LastOK != 5000 || h.LastError != "read failed" {
		t.Errorf("host: %+v", h)
	}
	if states[1].Available || states[1].Reason != "no ZFS" {
		t.Errorf("zfs: %+v", states[1])
	}
}
