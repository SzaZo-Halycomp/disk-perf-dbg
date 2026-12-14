package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// DBInfo is the database file's size, for the Settings page.
type DBInfo struct {
	Path       string `json:"path"`
	SizeBytes  int64  `json:"size_bytes"`  // pages in the file
	FreeBytes  int64  `json:"free_bytes"`  // unused pages inside the file
	WALBytes   int64  `json:"wal_bytes"`   // the -wal file, 0 when missing
	DiskFree   int64  `json:"disk_free"`   // free space on the file system, -1 if unknown
	AutoVacuum string `json:"auto_vacuum"` // none | full | incremental
	Compacting bool   `json:"compacting"`
}

// ErrCompactRunning is returned while a Compact is running.
var ErrCompactRunning = errors.New("the database is already being compacted")

// Info reads the database's size and free space. During a Compact it does
// not wait for the connection: it gives the file's size only.
func (s *Store) Info(ctx context.Context) (DBInfo, error) {
	return s.info(ctx, s.compacting.Load())
}

func (s *Store) info(ctx context.Context, busy bool) (DBInfo, error) {
	in := DBInfo{Path: s.path, DiskFree: -1, Compacting: busy}
	if busy {
		// The only connection is busy with the VACUUM: answer from the file system.
		if fi, err := os.Stat(s.path); err == nil {
			in.SizeBytes = fi.Size()
		}
	} else {
		var pages, free, size, mode int64
		for _, q := range []struct {
			sql string
			dst *int64
		}{{"PRAGMA page_count", &pages}, {"PRAGMA freelist_count", &free},
			{"PRAGMA page_size", &size}, {"PRAGMA auto_vacuum", &mode}} {
			if err := s.db.QueryRowContext(ctx, q.sql).Scan(q.dst); err != nil {
				return in, fmt.Errorf("%s: %w", q.sql, err)
			}
		}
		in.SizeBytes, in.FreeBytes = pages*size, free*size
		in.AutoVacuum = map[int64]string{0: "none", 1: "full", autoVacuumIncremental: "incremental"}[mode]
	}
	if fi, err := os.Stat(s.path + "-wal"); err == nil {
		in.WALBytes = fi.Size()
	}
	var st unix.Statfs_t
	if err := unix.Statfs(s.path, &st); err == nil {
		in.DiskFree = int64(st.Bavail) * int64(st.Bsize)
	}
	return in, nil
}

// CompactResult is what one Compact did.
type CompactResult struct {
	Before  int64 `json:"before_bytes"`
	After   int64 `json:"after_bytes"`
	TookMs  int64 `json:"took_ms"`
	Changed bool  `json:"auto_vacuum_changed"` // a pre-M9 database now frees pages by itself
}

// Compact rebuilds the file with VACUUM: free pages go back to the file
// system, and a database made before M9 gets incremental auto_vacuum (the
// connection asks for it, and VACUUM applies it). It holds the only
// connection, so every write waits until it ends: minutes on a large file
// (SPEC §4.4). It also needs free disk space up to the file's size.
func (s *Store) Compact(ctx context.Context) (CompactResult, error) {
	if !s.compacting.CompareAndSwap(false, true) {
		return CompactResult{}, ErrCompactRunning
	}
	defer s.compacting.Store(false)
	before, err := s.info(ctx, false)
	if err != nil {
		return CompactResult{}, err
	}
	start := time.Now()
	// A WAL checkpoint first, so the VACUUM does not copy a long WAL.
	if _, err := s.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return CompactResult{}, fmt.Errorf("checkpoint: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, "PRAGMA auto_vacuum = INCREMENTAL"); err != nil {
		return CompactResult{}, fmt.Errorf("auto_vacuum: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, "VACUUM"); err != nil {
		return CompactResult{}, fmt.Errorf("vacuum: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return CompactResult{}, fmt.Errorf("checkpoint: %w", err)
	}
	took := time.Since(start)
	after, err := s.info(ctx, false)
	if err != nil {
		return CompactResult{}, err
	}
	return CompactResult{Before: before.SizeBytes, After: after.SizeBytes, TookMs: took.Milliseconds(),
		Changed: before.AutoVacuum != after.AutoVacuum}, nil
}
