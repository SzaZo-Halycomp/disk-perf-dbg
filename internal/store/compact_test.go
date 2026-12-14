package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestCompact(t *testing.T) {
	ctx := context.Background()
	// A pre-M9 database: auto_vacuum off, with free pages after a DELETE.
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec("CREATE TABLE x (a BLOB)"); err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		if _, err := old.Exec("INSERT INTO x VALUES (zeroblob(8192))"); err != nil {
			t.Fatal(fmt.Errorf("row %d: %w", i, err))
		}
	}
	if _, err := old.Exec("DELETE FROM x"); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	in, err := s.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if in.AutoVacuum != "none" || in.FreeBytes < 1<<20 || in.SizeBytes < in.FreeBytes || in.Compacting || in.Path != path {
		t.Fatalf("before: %+v", in)
	}
	if in.DiskFree <= 0 {
		t.Errorf("disk free %d", in.DiskFree)
	}

	// A second Compact while one runs is refused.
	s.compacting.Store(true)
	if _, err := s.Compact(ctx); !errors.Is(err, ErrCompactRunning) {
		t.Errorf("concurrent compact: %v", err)
	}
	busy, err := s.Info(ctx)
	if err != nil || !busy.Compacting || busy.SizeBytes == 0 || busy.AutoVacuum != "" {
		t.Errorf("busy info %+v %v", busy, err)
	}
	s.compacting.Store(false)

	res, err := s.Compact(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.After >= res.Before || res.Before != in.SizeBytes {
		t.Errorf("result %+v", res)
	}
	after, err := s.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after.AutoVacuum != "incremental" || after.FreeBytes != 0 || after.Compacting {
		t.Errorf("after: %+v", after)
	}
	// The store still works.
	writePoints(t, s, "cpu", map[int64]float64{1: 1})
	if res2, err := s.Compact(ctx); err != nil || res2.Changed {
		t.Errorf("second compact %+v %v", res2, err)
	}
}
