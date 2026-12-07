package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// Trigger is one kind of trigger of an incident (SPEC §4.3) and what it saw.
type Trigger struct {
	Name        string  `json:"name"`  // e.g. "probe_commit"
	Title       string  `json:"title"` // e.g. "fb-probe commit"
	Count       int     `json:"count"` // how often it fired
	First       int64   `json:"first"` // epoch ms
	Last        int64   `json:"last"`  // epoch ms
	Max         float64 `json:"max"`   // largest value seen (unit below)
	Unit        string  `json:"unit,omitempty"`
	Threshold   float64 `json:"threshold,omitempty"`
	Detail      string  `json:"detail,omitempty"` // of the largest value, e.g. a client IP
	OpenNow     bool    `json:"open_now,omitempty"`
	LastMessage string  `json:"last_message,omitempty"`
}

// Incident is an automatically detected hang (SPEC §4.3). ClosedAt is 0
// while it is open.
type Incident struct {
	ID       int64     `json:"id"`
	OpenedAt int64     `json:"opened_at"`
	ClosedAt int64     `json:"closed_at,omitempty"`
	Triggers []Trigger `json:"triggers"`
	Summary  string    `json:"summary"`
	RunID    int64     `json:"run_id,omitempty"`
}

// Open reports whether the incident has not closed yet.
func (i Incident) Open() bool { return i.ClosedAt == 0 }

const incidentColumns = `id, COALESCE(opened_at, 0), COALESCE(closed_at, 0), COALESCE(triggers, '[]'),
	COALESCE(summary, ''), COALESCE(run_id, 0)`

func scanIncident(row interface{ Scan(...any) error }) (Incident, error) {
	var in Incident
	var trig string
	if err := row.Scan(&in.ID, &in.OpenedAt, &in.ClosedAt, &trig, &in.Summary, &in.RunID); err != nil {
		return in, err
	}
	if err := json.Unmarshal([]byte(trig), &in.Triggers); err != nil {
		return in, fmt.Errorf("incident %d triggers: %w", in.ID, err)
	}
	if in.Triggers == nil {
		in.Triggers = []Trigger{}
	}
	return in, nil
}

func nullIfZero(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

// SaveIncident inserts in (ID 0) or updates it, and returns it with its id.
func (s *Store) SaveIncident(ctx context.Context, in Incident) (Incident, error) {
	trig, err := json.Marshal(in.Triggers)
	if err != nil {
		return in, err
	}
	if in.ID == 0 {
		res, err := s.db.ExecContext(ctx,
			"INSERT INTO incident(opened_at, closed_at, triggers, summary, run_id) VALUES (?, ?, ?, ?, ?)",
			in.OpenedAt, nullIfZero(in.ClosedAt), string(trig), in.Summary, nullIfZero(in.RunID))
		if err != nil {
			return in, fmt.Errorf("add incident: %w", err)
		}
		in.ID, err = res.LastInsertId()
		return in, err
	}
	_, err = s.db.ExecContext(ctx,
		"UPDATE incident SET opened_at = ?, closed_at = ?, triggers = ?, summary = ?, run_id = ? WHERE id = ?",
		in.OpenedAt, nullIfZero(in.ClosedAt), string(trig), in.Summary, nullIfZero(in.RunID), in.ID)
	if err != nil {
		return in, fmt.Errorf("update incident %d: %w", in.ID, err)
	}
	return in, nil
}

// GetIncident returns the incident with id, or ErrNotFound.
func (s *Store) GetIncident(ctx context.Context, id int64) (Incident, error) {
	in, err := scanIncident(s.db.QueryRowContext(ctx, "SELECT "+incidentColumns+" FROM incident WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return in, ErrNotFound
	}
	return in, err
}

// OpenIncidents returns the incidents that have not closed, oldest first.
func (s *Store) OpenIncidents(ctx context.Context) ([]Incident, error) {
	return s.queryIncidents(ctx, "SELECT "+incidentColumns+" FROM incident WHERE closed_at IS NULL ORDER BY opened_at, id")
}

// ListIncidents returns the incidents overlapping [from, to], newest first,
// at most limit (0: no limit).
func (s *Store) ListIncidents(ctx context.Context, from, to int64, limit int) ([]Incident, error) {
	q := "SELECT " + incidentColumns + ` FROM incident
		WHERE opened_at <= ? AND (closed_at IS NULL OR closed_at >= ?) ORDER BY opened_at DESC, id DESC`
	args := []any{to, from}
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}
	return s.queryIncidents(ctx, q, args...)
}

func (s *Store) queryIncidents(ctx context.Context, q string, args ...any) ([]Incident, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list incidents: %w", err)
	}
	defer rows.Close()
	out := []Incident{}
	for rows.Next() {
		in, err := scanIncident(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}
