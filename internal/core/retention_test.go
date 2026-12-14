package core

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"fbmon/internal/store"
)

func TestRetentionCleanup(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "fbmon.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	db := st.DB()
	for _, q := range []string{
		"CREATE TABLE ev_raw (ts INTEGER NOT NULL)",
		"CREATE TABLE ev_long (ts INTEGER NOT NULL)",
		"CREATE TABLE ev_forever (ts INTEGER NOT NULL)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	day := 24 * time.Hour
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }

	// Raw points: 20 days ago (gone), 20 days ago in a kept run, 20 days ago
	// next to an incident, 1 day ago (stays).
	old, kept, inc, recent := ago(20*day), ago(20*day+time.Hour), ago(20*day+2*time.Hour), ago(day)
	if err := st.WriteBatch(ctx, func(b *store.Batch) error {
		for _, ts := range []int64{old, kept, inc, recent} {
			if err := b.Point(store.Point{Module: "host", Name: "cpu", TS: ts, Value: 1}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO run(started_at, ended_at, keep) VALUES (?, ?, 1)", kept-1000, kept+1000); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO incident(opened_at, closed_at) VALUES (?, ?)", inc+60_000, inc+90_000); err != nil {
		t.Fatal(err)
	}
	for _, ts := range []int64{old, recent} {
		for _, tbl := range []string{"ev_raw", "ev_long", "ev_forever"} {
			if _, err := db.Exec("INSERT INTO "+tbl+"(ts) VALUES (?)", ts); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := db.Exec("INSERT INTO ev_long(ts) VALUES (?)", ago(400*day)); err != nil {
		t.Fatal(err)
	}

	tables := func() []store.EventTable {
		return []store.EventTable{
			{Table: "ev_raw", TSCol: "ts"},
			{Table: "ev_long", TSCol: "ts", Retention: store.RetainLong},
			{Table: "ev_forever", TSCol: "ts", Retention: store.RetainForever},
		}
	}
	clock := &manualClock{t: now}
	r := NewRetention(st, tables, StorageConfig{RawRetentionDays: 14, RollupRetentionDays: 365},
		time.UTC, clock, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.Cleanup(ctx)

	rows := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := db.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := rows("SELECT COUNT(*) FROM point WHERE ts = ?", old); got != 0 {
		t.Error("old raw point was not deleted")
	}
	for name, ts := range map[string]int64{"kept run": kept, "incident": inc, "recent": recent} {
		if rows("SELECT COUNT(*) FROM point WHERE ts = ?", ts) != 1 {
			t.Errorf("%s point was deleted", name)
		}
	}
	if got := rows("SELECT COUNT(*) FROM point_1m"); got != 4 {
		t.Errorf("rollup rows: %d, want 4 (every point, rolled up before the delete)", got)
	}
	if got := rows("SELECT COUNT(*) FROM ev_raw"); got != 1 {
		t.Errorf("ev_raw rows: %d, want 1", got)
	}
	if got := rows("SELECT COUNT(*) FROM ev_long"); got != 2 {
		t.Errorf("ev_long rows: %d, want 2 (the 400-day row goes)", got)
	}
	if got := rows("SELECT COUNT(*) FROM ev_forever"); got != 2 {
		t.Errorf("ev_forever rows: %d, want 2", got)
	}
	if got, want := st.RawCutoff(), ago(14*day); got != want {
		t.Errorf("raw cutoff %d, want %d", got, want)
	}
}

func TestNextNight(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Budapest")
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	r := NewRetention(nil, nil, StorageConfig{}, loc, SystemClock, nil)
	cases := []struct{ now, want time.Time }{
		{time.Date(2026, 12, 14, 1, 0, 0, 0, loc), time.Date(2026, 12, 14, 3, 0, 0, 0, loc)},
		{time.Date(2026, 12, 14, 3, 0, 0, 0, loc), time.Date(2026, 12, 15, 3, 0, 0, 0, loc)},
		{time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC), time.Date(2026, 12, 15, 3, 0, 0, 0, loc)},
	}
	for _, c := range cases {
		if got := r.nextNight(c.now); !got.Equal(c.want) {
			t.Errorf("after %v: %v, want %v", c.now, got, c.want)
		}
	}
}
