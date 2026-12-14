package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
)

// ErrNotFound is returned when a row asked for by id does not exist.
var ErrNotFound = errors.New("not found")

// ErrRunActive is returned when a run is started while another is active.
var ErrRunActive = errors.New("a run is already active")

// Run is a named time range (SPEC §4.1). EndedAt is 0 while it is active.
type Run struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Notes     string `json:"notes,omitempty"`
	StartedAt int64  `json:"started_at"`
	EndedAt   int64  `json:"ended_at,omitempty"`
	Profile   string `json:"profile"`
	Keep      bool   `json:"keep"`
}

// Active reports whether the run has not ended yet.
func (r Run) Active() bool { return r.EndedAt == 0 }

const runColumns = `id, COALESCE(name, ''), COALESCE(notes, ''), COALESCE(started_at, 0),
	COALESCE(ended_at, 0), COALESCE(profile, ''), COALESCE(keep, 0)`

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.Name, &r.Notes, &r.StartedAt, &r.EndedAt, &r.Profile, &r.Keep)
	return r, err
}

// StartRun records a new run starting at ts. Only one run may be active.
func (s *Store) StartRun(ctx context.Context, name, notes, profile string, ts int64) (Run, error) {
	var run Run
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var active int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM run WHERE ended_at IS NULL").Scan(&active); err != nil {
			return err
		}
		if active > 0 {
			return ErrRunActive
		}
		res, err := tx.ExecContext(ctx,
			"INSERT INTO run(name, notes, started_at, profile) VALUES (?, ?, ?, ?)",
			name, nullIfEmpty(notes), ts, profile)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		run = Run{ID: id, Name: name, Notes: notes, StartedAt: ts, Profile: profile}
		return err
	})
	if err != nil {
		return Run{}, fmt.Errorf("start run: %w", err)
	}
	return run, nil
}

// EndRun ends the run with id at ts.
func (s *Store) EndRun(ctx context.Context, id, ts int64) (Run, error) {
	res, err := s.db.ExecContext(ctx,
		"UPDATE run SET ended_at = ? WHERE id = ? AND ended_at IS NULL", ts, id)
	if err != nil {
		return Run{}, fmt.Errorf("end run: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Run{}, fmt.Errorf("end run %d: %w", id, ErrNotFound)
	}
	return s.GetRun(ctx, id)
}

// GetRun returns the run with id.
func (s *Store) GetRun(ctx context.Context, id int64) (Run, error) {
	r, err := scanRun(s.db.QueryRowContext(ctx, "SELECT "+runColumns+" FROM run WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, fmt.Errorf("run %d: %w", id, ErrNotFound)
	}
	return r, err
}

// ActiveRun returns the active run, if any.
func (s *Store) ActiveRun(ctx context.Context) (Run, bool, error) {
	r, err := scanRun(s.db.QueryRowContext(ctx,
		"SELECT "+runColumns+" FROM run WHERE ended_at IS NULL ORDER BY id DESC LIMIT 1"))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, false, nil
	}
	if err != nil {
		return Run{}, false, fmt.Errorf("active run: %w", err)
	}
	return r, true, nil
}

// ActiveRunID returns the id of the active run, or 0 when there is none
// (or it cannot be read). For tagging module event rows.
func (s *Store) ActiveRunID(ctx context.Context) int64 {
	var id int64
	_ = s.db.QueryRowContext(ctx, "SELECT id FROM run WHERE ended_at IS NULL ORDER BY id DESC LIMIT 1").Scan(&id)
	return id
}

// ListRuns returns the newest runs first, at most limit.
func (s *Store) ListRuns(ctx context.Context, limit int) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+runColumns+" FROM run ORDER BY started_at DESC, id DESC LIMIT ?", limit)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Mark is a manual timestamp with a note (SPEC §4.2).
type Mark struct {
	ID     int64  `json:"id"`
	TS     int64  `json:"ts"`
	Note   string `json:"note"`
	Source string `json:"source,omitempty"`
	RunID  int64  `json:"run_id,omitempty"`
}

// AddMark stores m and returns it with its id.
func (s *Store) AddMark(ctx context.Context, m Mark) (Mark, error) {
	var runID any
	if m.RunID != 0 {
		runID = m.RunID
	}
	res, err := s.db.ExecContext(ctx,
		"INSERT INTO mark(ts, note, source, run_id) VALUES (?, ?, ?, ?)",
		m.TS, m.Note, nullIfEmpty(m.Source), runID)
	if err != nil {
		return Mark{}, fmt.Errorf("add mark: %w", err)
	}
	m.ID, err = res.LastInsertId()
	return m, err
}

// ListMarks returns the marks with from <= ts <= to, oldest first.
func (s *Store) ListMarks(ctx context.Context, from, to int64) ([]Mark, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, ts, COALESCE(note, ''), COALESCE(source, ''),
		COALESCE(run_id, 0) FROM mark WHERE ts BETWEEN ? AND ? ORDER BY ts, id`, from, to)
	if err != nil {
		return nil, fmt.Errorf("list marks: %w", err)
	}
	defer rows.Close()
	out := []Mark{}
	for rows.Next() {
		var m Mark
		if err := rows.Scan(&m.ID, &m.TS, &m.Note, &m.Source, &m.RunID); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// RunChange is an edit of a run; nil fields stay as they are.
type RunChange struct {
	Name  *string `json:"name"`
	Notes *string `json:"notes"`
	Keep  *bool   `json:"keep"`
}

// UpdateRun applies c to the run with id and returns the run.
func (s *Store) UpdateRun(ctx context.Context, id int64, c RunChange) (Run, error) {
	var notes, keep any
	if c.Notes != nil {
		notes = nullIfEmpty(*c.Notes)
	}
	if c.Keep != nil {
		keep = 0
		if *c.Keep {
			keep = 1
		}
	}
	// A NULL argument keeps the column; notes may be set to NULL (cleared)
	// only through the flag.
	res, err := s.db.ExecContext(ctx, `UPDATE run SET
		name = COALESCE(?, name),
		notes = CASE WHEN ? THEN ? ELSE notes END,
		keep = COALESCE(?, keep)
		WHERE id = ?`, c.Name, c.Notes != nil, notes, keep, id)
	if err != nil {
		return Run{}, fmt.Errorf("update run: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Run{}, fmt.Errorf("run %d: %w", id, ErrNotFound)
	}
	return s.GetRun(ctx, id)
}

// MetricStats summarizes one metric over a time range. Percentiles come
// from the raw points; when those are gone (past retention) only Avg and
// Max are given, from the 1-minute rollups, and FromRollups is set.
type MetricStats struct {
	Count       int64    `json:"count"`
	Avg         float64  `json:"avg"`
	P50         *float64 `json:"p50,omitempty"`
	P95         *float64 `json:"p95,omitempty"`
	P99         *float64 `json:"p99,omitempty"`
	Max         float64  `json:"max"`
	FromRollups bool     `json:"from_rollups,omitempty"`
}

// RangeStats returns the statistics of every metric with data between from
// and to (inclusive), keyed by metric id, and the metrics themselves.
func (s *Store) RangeStats(ctx context.Context, from, to int64) ([]Metric, map[int64]MetricStats, error) {
	metrics, err := s.metrics(ctx, "", nil)
	if err != nil {
		return nil, nil, err
	}
	out := map[int64]MetricStats{}
	var vals []float64
	for _, m := range metrics {
		vals = vals[:0]
		err := func() error {
			rows, err := s.db.QueryContext(ctx,
				"SELECT value FROM point WHERE metric_id = ? AND ts BETWEEN ? AND ? ORDER BY value", m.ID, from, to)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var v float64
				if err := rows.Scan(&v); err != nil {
					return err
				}
				vals = append(vals, v)
			}
			return rows.Err()
		}()
		if err != nil {
			return nil, nil, fmt.Errorf("stats of %s: %w", m.Name, err)
		}
		if len(vals) > 0 {
			sum := 0.0
			for _, v := range vals {
				sum += v
			}
			out[m.ID] = MetricStats{Count: int64(len(vals)), Avg: sum / float64(len(vals)),
				P50: rank(vals, 0.50), P95: rank(vals, 0.95), P99: rank(vals, 0.99), Max: vals[len(vals)-1]}
			continue
		}
		var cnt sql.NullInt64
		var avg, mx sql.NullFloat64
		if err := s.db.QueryRowContext(ctx, `SELECT SUM(cnt), SUM(avg * cnt) / SUM(cnt), MAX(max) FROM point_1m
			WHERE metric_id = ? AND ts BETWEEN ? AND ?`, m.ID, from, to).Scan(&cnt, &avg, &mx); err != nil {
			return nil, nil, fmt.Errorf("rollup stats of %s: %w", m.Name, err)
		}
		if cnt.Valid && cnt.Int64 > 0 {
			out[m.ID] = MetricStats{Count: cnt.Int64, Avg: avg.Float64, Max: mx.Float64, FromRollups: true}
		}
	}
	return metrics, out, nil
}

// rank is the q-quantile of sorted values, nearest rank.
func rank(sorted []float64, q float64) *float64 {
	i := int(math.Ceil(q*float64(len(sorted)))) - 1
	v := sorted[max(0, min(i, len(sorted)-1))]
	return &v
}
