package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
)

// Retention says how long rows of a table with a time column are kept
// (SPEC §4.4). Rows inside a run marked keep are never deleted.
type Retention int

const (
	RetainRaw     Retention = iota // storage.raw_retention_days (the default)
	RetainLong                     // storage.rollup_retention_days: small or rare rows
	RetainForever                  // never deleted
)

// Interval is a closed time range in epoch ms.
type Interval struct{ From, To int64 }

// deleteBatch is how many rows one delete transaction removes. The store has
// one connection, so a short transaction lets the collectors write between
// batches.
const deleteBatch = 5000

// rollupChunk is the time one rollup transaction covers: about 20 ms of
// work for 20 series at 2 s on k3s-1, so well under a second on a Pi 3.
const rollupChunk = int64(15 * 60 * 1000)

const minute = int64(60 * 1000)

// State keys in store_state.
const (
	stateRollupTo  = "rollup_to"  // point_1m holds every minute before this
	stateRawCutoff = "raw_cutoff" // point rows before this may be gone
)

func (s *Store) state(ctx context.Context, key string) (int64, bool, error) {
	var v int64
	err := s.db.QueryRowContext(ctx, "SELECT value FROM store_state WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return v, err == nil, err
}

func (s *Store) setState(ctx context.Context, key string, v int64) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO store_state(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, v)
	return err
}

// RawCutoff is the time before which raw points may have been deleted; the
// timeline reads 1-minute rollups there. 0 means nothing was deleted yet.
func (s *Store) RawCutoff() int64 { return s.rawCutoff.Load() }

// SetRawCutoff records that raw points before ts may be gone.
func (s *Store) SetRawCutoff(ctx context.Context, ts int64) error {
	if err := s.setState(ctx, stateRawCutoff, ts); err != nil {
		return fmt.Errorf("save raw cutoff: %w", err)
	}
	s.rawCutoff.Store(ts)
	return nil
}

// Rollup writes the 1-minute min/avg/max/count of every metric into point_1m
// for the whole minutes before upTo that are not rolled up yet, one hour per
// transaction. It returns the number of rollup rows written.
func (s *Store) Rollup(ctx context.Context, upTo int64) (int64, error) {
	upTo -= upTo % minute
	from, ok, err := s.state(ctx, stateRollupTo)
	if err != nil {
		return 0, fmt.Errorf("read rollup state: %w", err)
	}
	if !ok {
		// First rollup: start at the oldest point, found per metric through
		// the (metric_id, ts) index; a plain MIN(ts) reads the whole table.
		var oldest sql.NullInt64
		if err := s.db.QueryRowContext(ctx, `SELECT MIN(m) FROM
			(SELECT (SELECT MIN(ts) FROM point WHERE metric_id = metric.id) AS m FROM metric)`).Scan(&oldest); err != nil {
			return 0, fmt.Errorf("oldest point: %w", err)
		}
		from = upTo
		if oldest.Valid && oldest.Int64 < upTo {
			from = oldest.Int64 - oldest.Int64%minute
		}
	}
	var written int64
	for from < upTo {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		to := min(from+rollupChunk, upTo)
		err := s.inTx(ctx, func(tx *sql.Tx) error {
			// metric_id IN (...) lets SQLite use the (metric_id, ts) index.
			res, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO point_1m(metric_id, ts, min, avg, max, cnt)
				SELECT metric_id, (ts / ?) * ?, MIN(value), AVG(value), MAX(value), COUNT(*) FROM point
				WHERE metric_id IN (SELECT id FROM metric) AND ts >= ? AND ts < ?
				GROUP BY metric_id, (ts / ?) * ?`, minute, minute, from, to, minute, minute)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			written += n
			_, err = tx.ExecContext(ctx, `INSERT INTO store_state(key, value) VALUES (?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value`, stateRollupTo, to)
			return err
		})
		if err != nil {
			return written, fmt.Errorf("rollup %d..%d: %w", from, to, err)
		}
		from = to
	}
	return written, nil
}

// KeptRuns are the runs marked keep: their raw data is never deleted. An
// active run reaches to the end of time.
func (s *Store) KeptRuns(ctx context.Context) ([]Interval, error) {
	return s.intervals(ctx, `SELECT COALESCE(started_at, 0), COALESCE(NULLIF(ended_at, 0), ?)
		FROM run WHERE keep = 1`, int64(math.MaxInt64))
}

// IncidentWindows are the incidents widened by pad on both sides, the range
// an incident's detail page shows.
func (s *Store) IncidentWindows(ctx context.Context, pad int64) ([]Interval, error) {
	return s.intervals(ctx, `SELECT COALESCE(opened_at, 0) - ?, COALESCE(NULLIF(closed_at, 0), ?) + ?
		FROM incident`, pad, int64(math.MaxInt64)-pad, pad)
}

func (s *Store) intervals(ctx context.Context, q string, args ...any) ([]Interval, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Interval
	for rows.Next() {
		var iv Interval
		if err := rows.Scan(&iv.From, &iv.To); err != nil {
			return nil, err
		}
		out = append(out, iv)
	}
	return out, rows.Err()
}

// gaps returns the ranges [from, to) before cutoff that no keep interval
// touches, in time order.
func gaps(cutoff int64, keep []Interval) [][2]int64 {
	ks := append([]Interval(nil), keep...)
	sort.Slice(ks, func(i, j int) bool { return ks[i].From < ks[j].From })
	var out [][2]int64
	start := int64(math.MinInt64)
	for _, k := range ks {
		if k.From >= cutoff {
			break
		}
		if k.To < start {
			continue
		}
		if k.From > start {
			out = append(out, [2]int64{start, k.From})
		}
		if k.To == math.MaxInt64 {
			return out
		}
		start = k.To + 1
	}
	if start < cutoff {
		out = append(out, [2]int64{start, cutoff})
	}
	return out
}

// DeleteOlder deletes the rows of table whose tsCol is before cutoff and
// outside every keep interval, deleteBatch rows per transaction. It returns
// the number of rows deleted.
func (s *Store) DeleteOlder(ctx context.Context, table, tsCol string, cutoff int64, keep []Interval) (int64, error) {
	var pick string
	switch table {
	case "point": // the (metric_id, ts) index needs metric_id
		pick = "rowid IN (SELECT rowid FROM point WHERE metric_id IN (SELECT id FROM metric) AND ts >= ? AND ts < ? LIMIT ?)"
	case "point_1m": // WITHOUT ROWID
		pick = "(metric_id, ts) IN (SELECT metric_id, ts FROM point_1m WHERE metric_id IN (SELECT id FROM metric) AND ts >= ? AND ts < ? LIMIT ?)"
	default:
		pick = fmt.Sprintf("rowid IN (SELECT rowid FROM %s WHERE %s >= ? AND %s < ? LIMIT ?)", table, tsCol, tsCol)
	}
	q := fmt.Sprintf("DELETE FROM %s WHERE %s", table, pick)
	var deleted int64
	for _, g := range gaps(cutoff, keep) {
		for {
			if err := ctx.Err(); err != nil {
				return deleted, err
			}
			res, err := s.db.ExecContext(ctx, q, g[0], g[1], deleteBatch)
			if err != nil {
				return deleted, fmt.Errorf("delete from %s: %w", table, err)
			}
			n, _ := res.RowsAffected()
			deleted += n
			if n < deleteBatch {
				break
			}
		}
	}
	return deleted, nil
}

// Maintain runs PRAGMA optimize and, on a database with incremental
// auto_vacuum (every database made since M9), gives the free pages back to
// the file system. An older database keeps its free pages and reuses them
// for new rows, so it stops growing but does not shrink: converting it needs
// a VACUUM, which blocks every write for minutes on a large file, so it is
// not done here. freeMB is the free space left inside the file.
func (s *Store) Maintain(ctx context.Context) (freeMB float64, err error) {
	if _, err := s.db.ExecContext(ctx, "PRAGMA optimize"); err != nil {
		return 0, fmt.Errorf("optimize: %w", err)
	}
	var mode int
	if err := s.db.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&mode); err != nil {
		return 0, fmt.Errorf("read auto_vacuum: %w", err)
	}
	if mode == autoVacuumIncremental {
		if _, err := s.db.ExecContext(ctx, "PRAGMA incremental_vacuum"); err != nil {
			return 0, fmt.Errorf("incremental vacuum: %w", err)
		}
	}
	var free, size int64
	if err := s.db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&free); err != nil {
		return 0, fmt.Errorf("read freelist: %w", err)
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&size); err != nil {
		return 0, fmt.Errorf("read page size: %w", err)
	}
	return float64(free*size) / (1 << 20), nil
}

// autoVacuumIncremental is PRAGMA auto_vacuum's value for INCREMENTAL.
const autoVacuumIncremental = 2
