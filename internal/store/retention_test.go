package store

import (
	"context"
	"database/sql"
	"math"
	"path/filepath"
	"reflect"
	"testing"
)

func TestGaps(t *testing.T) {
	const lo = math.MinInt64
	cases := []struct {
		name   string
		cutoff int64
		keep   []Interval
		want   [][2]int64
	}{
		{"nothing kept", 100, nil, [][2]int64{{lo, 100}}},
		{"one inside", 100, []Interval{{10, 20}}, [][2]int64{{lo, 10}, {21, 100}}},
		{"overlapping, unsorted", 100, []Interval{{30, 40}, {10, 35}}, [][2]int64{{lo, 10}, {41, 100}}},
		{"nested", 100, []Interval{{10, 50}, {20, 30}}, [][2]int64{{lo, 10}, {51, 100}}},
		{"after cutoff", 100, []Interval{{150, 200}}, [][2]int64{{lo, 100}}},
		{"across cutoff", 100, []Interval{{90, 200}}, [][2]int64{{lo, 90}}},
		{"open run", 100, []Interval{{10, math.MaxInt64}}, [][2]int64{{lo, 10}}},
		{"adjacent", 100, []Interval{{10, 19}, {20, 30}}, [][2]int64{{lo, 10}, {31, 100}}},
	}
	for _, c := range cases {
		if got := gaps(c.cutoff, c.keep); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func writePoints(t *testing.T, s *Store, name string, pts map[int64]float64) {
	t.Helper()
	err := s.WriteBatch(context.Background(), func(b *Batch) error {
		for ts, v := range pts {
			if err := b.Point(Point{Module: "host", Name: name, TS: ts, Value: v}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRollup(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	if n, err := s.Rollup(ctx, 10*minute); err != nil || n != 0 {
		t.Fatalf("rollup of an empty db: %d %v", n, err)
	}
	// Two points in minute 1, one in minute 2, one in minute 3 (not due yet).
	writePoints(t, s, "cpu", map[int64]float64{
		minute + 1000: 2, minute + 30000: 4, 2*minute + 5: 10, 3*minute + 1: 99,
	})
	n, err := s.Rollup(ctx, 3*minute+30000) // only whole minutes before 3:00
	if err != nil || n != 2 {
		t.Fatalf("rollup: %d rows, %v; want 2", n, err)
	}
	var mn, avg, mx float64
	var cnt int
	if err := s.db.QueryRow("SELECT min, avg, max, cnt FROM point_1m WHERE ts = ?", minute).Scan(&mn, &avg, &mx, &cnt); err != nil {
		t.Fatal(err)
	}
	if mn != 2 || avg != 3 || mx != 4 || cnt != 2 {
		t.Errorf("minute 1: min %v avg %v max %v cnt %v", mn, avg, mx, cnt)
	}
	// The next rollup starts where the last stopped.
	if n, err := s.Rollup(ctx, 4*minute); err != nil || n != 1 {
		t.Fatalf("second rollup: %d rows, %v; want 1 (minute 3)", n, err)
	}
	if got := count(t, s, "SELECT COUNT(*) FROM point_1m"); got != 3 {
		t.Errorf("point_1m rows: %d, want 3", got)
	}
}

func TestDeleteOlderKeepsIntervals(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	pts := map[int64]float64{}
	for i := int64(0); i < 12_000; i++ { // more than two delete batches
		pts[i] = float64(i)
	}
	writePoints(t, s, "cpu", pts)

	keep := []Interval{{100, 199}, {11_000, math.MaxInt64}}
	n, err := s.DeleteOlder(ctx, "point", "ts", 11_500, keep)
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(11_000 - 100); n != want {
		t.Errorf("deleted %d, want %d", n, want)
	}
	if got := count(t, s, "SELECT COUNT(*) FROM point WHERE ts BETWEEN 100 AND 199"); got != 100 {
		t.Errorf("kept interval: %d rows, want 100", got)
	}
	if got := count(t, s, "SELECT COUNT(*) FROM point"); got != 100+1000 {
		t.Errorf("left: %d rows, want 1100", got)
	}

	// A module table and the rollups, without keep intervals.
	if _, err := s.db.Exec("CREATE TABLE ev (ts INTEGER NOT NULL, x TEXT)"); err != nil {
		t.Fatal(err)
	}
	for _, ts := range []int64{1, 2, 3, 50} {
		if _, err := s.db.Exec("INSERT INTO ev(ts) VALUES (?)", ts); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.DeleteOlder(ctx, "ev", "ts", 10, nil); err != nil || n != 3 {
		t.Errorf("module table: deleted %d, %v; want 3", n, err)
	}
	if _, err := s.Rollup(ctx, minute); err != nil {
		t.Fatal(err)
	}
	if n, err := s.DeleteOlder(ctx, "point_1m", "ts", math.MaxInt64, nil); err != nil || n == 0 {
		t.Errorf("point_1m: deleted %d, %v", n, err)
	}
}

func TestKeptRunsAndIncidentWindows(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	if _, err := s.db.Exec(`INSERT INTO run(started_at, ended_at, keep) VALUES (10, 20, 1), (30, 40, 0), (50, NULL, 1)`); err != nil {
		t.Fatal(err)
	}
	runs, err := s.KeptRuns(ctx)
	if want := []Interval{{10, 20}, {50, math.MaxInt64}}; err != nil || !reflect.DeepEqual(runs, want) {
		t.Errorf("kept runs: %v %v, want %v", runs, err, want)
	}
	if _, err := s.db.Exec(`INSERT INTO incident(opened_at, closed_at) VALUES (1000, 2000), (5000, NULL)`); err != nil {
		t.Fatal(err)
	}
	inc, err := s.IncidentWindows(ctx, 100)
	if want := []Interval{{900, 2100}, {4900, math.MaxInt64}}; err != nil || !reflect.DeepEqual(inc, want) {
		t.Errorf("incident windows: %v %v, want %v", inc, err, want)
	}
}

func TestTimelineReadsRollupsBeforeCutoff(t *testing.T) {
	ctx := context.Background()
	s, path := openTemp(t)
	writePoints(t, s, "cpu", map[int64]float64{
		0: 1, 30_000: 3, // minute 0: avg 2
		5 * minute: 7,
	})
	if _, err := s.Rollup(ctx, 6*minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteOlder(ctx, "point", "ts", 4*minute, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRawCutoff(ctx, 4*minute); err != nil {
		t.Fatal(err)
	}
	check := func(s *Store) {
		t.Helper()
		set, err := s.QueryMetrics(ctx, []string{"cpu"}, 0, 6*minute, minute)
		if err != nil {
			t.Fatal(err)
		}
		got := map[int64]float64{}
		for j, ts := range set.TS {
			if v := set.Values[0][j]; v != nil {
				got[ts] = *v
			}
		}
		if want := map[int64]float64{0: 2, 5 * minute: 7}; !reflect.DeepEqual(got, want) {
			t.Errorf("timeline: %v, want %v", got, want)
		}
	}
	check(s)
	// The cutoff survives a restart.
	s.Close()
	s2, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if s2.RawCutoff() != 4*minute {
		t.Errorf("raw cutoff after reopen: %d", s2.RawCutoff())
	}
	check(s2)
}

func autoVacuum(t *testing.T, db *sql.DB) int {
	t.Helper()
	var mode int
	if err := db.QueryRow("PRAGMA auto_vacuum").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	return mode
}

func TestAutoVacuum(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	if got := autoVacuum(t, s.db); got != autoVacuumIncremental {
		t.Errorf("new database: auto_vacuum %d, want incremental", got)
	}
	if vac, err := s.Maintain(ctx); err != nil || vac {
		t.Errorf("maintain of a new database: vacuumed %v, %v", vac, err)
	}

	// A database made before M9 has auto_vacuum off: Maintain converts it once.
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec("CREATE TABLE metric (id INTEGER PRIMARY KEY, module TEXT NOT NULL, name TEXT NOT NULL, labels TEXT NOT NULL DEFAULT '{}', unit TEXT, UNIQUE(module, name, labels))"); err != nil {
		t.Fatal(err)
	}
	old.Close()
	// The rest of the core schema is missing; Migrate would fail on the
	// metric table, so record it as applied.
	o, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Exec(`CREATE TABLE schema_migration (scope TEXT NOT NULL, idx INTEGER NOT NULL, applied_at INTEGER NOT NULL,
		PRIMARY KEY(scope, idx)) WITHOUT ROWID; INSERT INTO schema_migration VALUES ('core', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	o.Close()
	s2, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := autoVacuum(t, s2.db); got != 0 {
		t.Fatalf("old database: auto_vacuum %d, want 0", got)
	}
	if vac, err := s2.Maintain(ctx); err != nil || !vac {
		t.Fatalf("maintain of an old database: vacuumed %v, %v", vac, err)
	}
	if got := autoVacuum(t, s2.db); got != autoVacuumIncremental {
		t.Errorf("after maintain: auto_vacuum %d, want incremental", got)
	}
	if vac, err := s2.Maintain(ctx); err != nil || vac {
		t.Errorf("second maintain: vacuumed %v, %v", vac, err)
	}
}
