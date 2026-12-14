package store

import (
	"context"
	"errors"
	"testing"
)

func TestRuns(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)

	if _, ok, err := s.ActiveRun(ctx); err != nil || ok {
		t.Fatalf("active run on an empty db: ok=%v err=%v", ok, err)
	}
	r1, err := s.StartRun(ctx, "first", "", "detailed", 1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartRun(ctx, "second", "", "light", 2000); !errors.Is(err, ErrRunActive) {
		t.Fatalf("second active run: got %v, want ErrRunActive", err)
	}
	active, ok, err := s.ActiveRun(ctx)
	if err != nil || !ok || active.ID != r1.ID || !active.Active() {
		t.Fatalf("active run: %+v ok=%v err=%v", active, ok, err)
	}
	ended, err := s.EndRun(ctx, r1.ID, 5000)
	if err != nil || ended.EndedAt != 5000 || ended.Active() {
		t.Fatalf("end run: %+v %v", ended, err)
	}
	if _, err := s.EndRun(ctx, r1.ID, 6000); !errors.Is(err, ErrNotFound) {
		t.Errorf("ending an ended run: got %v, want ErrNotFound", err)
	}
	r2, err := s.StartRun(ctx, "second", "with notes", "light", 7000)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := s.ListRuns(ctx, 10)
	if err != nil || len(runs) != 2 || runs[0].ID != r2.ID || runs[0].Notes != "with notes" {
		t.Fatalf("list runs: %+v %v", runs, err)
	}
	if _, err := s.GetRun(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing run: got %v", err)
	}
}

func TestMarks(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	for _, m := range []Mark{{TS: 3000, Note: "c"}, {TS: 1000, Note: "a", Source: "ui"}, {TS: 2000, Note: "b", RunID: 7}} {
		if _, err := s.AddMark(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	marks, err := s.ListMarks(ctx, 1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if len(marks) != 2 || marks[0].Note != "a" || marks[0].Source != "ui" || marks[1].RunID != 7 {
		t.Errorf("marks: %+v", marks)
	}
}

func TestQueryMetrics(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	err := s.WriteBatch(ctx, func(b *Batch) error {
		pts := []Point{
			{Module: "m", Name: "cpu", Labels: map[string]string{"core": "0"}, TS: 1000, Value: 1},
			{Module: "m", Name: "cpu", Labels: map[string]string{"core": "0"}, TS: 1500, Value: 3}, // same 1 s bucket
			{Module: "m", Name: "cpu", Labels: map[string]string{"core": "1"}, TS: 3000, Value: 10},
			{Module: "m", Name: "mem", TS: 2000, Value: 50},
			{Module: "m", Name: "cpu", Labels: map[string]string{"core": "0"}, TS: 99000, Value: 7}, // out of range
		}
		for _, p := range pts {
			if err := b.Point(p); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	set, err := s.QueryMetrics(ctx, []string{"cpu"}, 0, 5000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Series) != 2 || set.Series[0].Labels["core"] != "0" {
		t.Fatalf("series: %+v", set.Series)
	}
	if want := []int64{1000, 3000}; len(set.TS) != 2 || set.TS[0] != want[0] || set.TS[1] != want[1] {
		t.Fatalf("ts = %v, want %v", set.TS, want)
	}
	core0, core1 := set.Values[0], set.Values[1]
	if core0[0] == nil || *core0[0] != 2 || core0[1] != nil {
		t.Errorf("core 0 = %v, want [2, nil] (average of 1 and 3)", core0)
	}
	if core1[0] != nil || core1[1] == nil || *core1[1] != 10 {
		t.Errorf("core 1 = %v", core1)
	}

	// The step is raised so a long range never needs more than MaxBuckets.
	set, err = s.QueryMetrics(ctx, []string{"cpu", "mem"}, 0, 100_000_000, 1)
	if err != nil {
		t.Fatal(err)
	}
	if set.Step < 100_000_000/MaxBuckets || len(set.Series) != 3 {
		t.Errorf("step %d, %d series", set.Step, len(set.Series))
	}

	if set, err := s.QueryMetrics(ctx, []string{"nothing"}, 0, 10, 1); err != nil || len(set.Series) != 0 || set.TS == nil {
		t.Errorf("unknown name: %+v %v", set, err)
	}
	if _, err := s.QueryMetrics(ctx, []string{"cpu"}, 10, 0, 1); err == nil {
		t.Error("reversed range accepted")
	}
}

func TestQueryEvents(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	for i := range 5 {
		if _, err := s.AddMark(ctx, Mark{TS: int64(1000 * (i + 1)), Note: "n"}); err != nil {
			t.Fatal(err)
		}
	}
	tbl := EventTable{ID: "marks", Table: "mark", TSCol: "ts", Columns: []EventColumn{{Name: "ts"}, {Name: "note"}}}
	rows, more, err := s.QueryEvents(ctx, tbl, 2000, 5000, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || !more || rows[0]["ts"] != int64(5000) || rows[0]["note"] != "n" {
		t.Errorf("rows %v more %v", rows, more)
	}
	bad := tbl
	bad.Columns = []EventColumn{{Name: "ts; DROP TABLE mark"}}
	if _, _, err := s.QueryEvents(ctx, bad, 0, 1, 1); err == nil {
		t.Error("bad column name accepted")
	}
}

func TestUpdateRun(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	r, err := s.StartRun(ctx, "first", "some notes", "detailed", 1000)
	if err != nil {
		t.Fatal(err)
	}
	name, keep := "renamed", true
	got, err := s.UpdateRun(ctx, r.ID, RunChange{Name: &name, Keep: &keep})
	if err != nil || got.Name != "renamed" || !got.Keep || got.Notes != "some notes" {
		t.Fatalf("rename + keep: %+v %v", got, err)
	}
	empty, off := "", false
	got, err = s.UpdateRun(ctx, r.ID, RunChange{Notes: &empty, Keep: &off})
	if err != nil || got.Name != "renamed" || got.Keep || got.Notes != "" {
		t.Fatalf("clear notes, unkeep: %+v %v", got, err)
	}
	if _, err := s.UpdateRun(ctx, 999, RunChange{Name: &name}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown run: %v", err)
	}
}

func TestRangeStats(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	pts := map[int64]float64{}
	for i := int64(1); i <= 100; i++ {
		pts[i*1000] = float64(i)
	}
	writePoints(t, s, "cpu", pts)
	writePoints(t, s, "mem", map[int64]float64{0: 5, 30_000: 7}) // rolled up, then raw deleted
	if _, err := s.Rollup(ctx, 2*minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("DELETE FROM point WHERE metric_id = (SELECT id FROM metric WHERE name = 'mem')"); err != nil {
		t.Fatal(err)
	}
	metrics, stats, err := s.RangeStats(ctx, 0, 200_000)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, m := range metrics {
		ids[m.Name] = m.ID
	}
	cpu := stats[ids["cpu"]]
	if cpu.Count != 100 || cpu.Avg != 50.5 || *cpu.P50 != 50 || *cpu.P95 != 95 || *cpu.P99 != 99 || cpu.Max != 100 || cpu.FromRollups {
		t.Errorf("cpu: %+v", cpu)
	}
	mem := stats[ids["mem"]]
	if mem.Count != 2 || mem.Avg != 6 || mem.Max != 7 || !mem.FromRollups || mem.P95 != nil {
		t.Errorf("mem from rollups: %+v", mem)
	}
	if _, _, err := s.RangeStats(ctx, 500_000, 600_000); err != nil {
		t.Fatal(err)
	}
}
