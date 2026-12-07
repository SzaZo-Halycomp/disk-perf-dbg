package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Report is a generated report (SPEC §7.5). Path is its directory; Verdicts
// is the JSON list of verdicts, TopVerdict the headline.
type Report struct {
	ID         int64  `json:"id"`
	CreatedAt  int64  `json:"created_at"`
	Name       string `json:"name"`
	Scope      string `json:"scope"` // run, incident or range
	From       int64  `json:"from"`
	To         int64  `json:"to"`
	RunID      int64  `json:"run_id,omitempty"`
	IncidentID int64  `json:"incident_id,omitempty"`
	SQLDetail  string `json:"sql_detail"`
	Anonymized bool   `json:"anonymized"`
	TopVerdict string `json:"top_verdict"`
	Verdicts   string `json:"-"`
	Path       string `json:"-"`
}

const reportColumns = `id, COALESCE(created_at, 0), COALESCE(name, ''), COALESCE(scope, ''),
	COALESCE(range_from, 0), COALESCE(range_to, 0), COALESCE(run_id, 0), COALESCE(incident_id, 0),
	COALESCE(sql_detail, ''), COALESCE(anonymized, 0), COALESCE(top_verdict, ''), COALESCE(verdicts, ''),
	COALESCE(path, '')`

func scanReport(row interface{ Scan(...any) error }) (Report, error) {
	var r Report
	err := row.Scan(&r.ID, &r.CreatedAt, &r.Name, &r.Scope, &r.From, &r.To, &r.RunID, &r.IncidentID,
		&r.SQLDetail, &r.Anonymized, &r.TopVerdict, &r.Verdicts, &r.Path)
	return r, err
}

// AddReport stores r and returns it with its id.
func (s *Store) AddReport(ctx context.Context, r Report) (Report, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO report(created_at, name, scope, range_from, range_to,
		run_id, incident_id, sql_detail, anonymized, top_verdict, verdicts, path)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.CreatedAt, r.Name, r.Scope, r.From, r.To, nullIfZero(r.RunID), nullIfZero(r.IncidentID),
		r.SQLDetail, r.Anonymized, r.TopVerdict, r.Verdicts, r.Path)
	if err != nil {
		return r, fmt.Errorf("add report: %w", err)
	}
	r.ID, err = res.LastInsertId()
	return r, err
}

// GetReport returns the report with id, or ErrNotFound.
func (s *Store) GetReport(ctx context.Context, id int64) (Report, error) {
	r, err := scanReport(s.db.QueryRowContext(ctx, "SELECT "+reportColumns+" FROM report WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// ListReports returns the newest reports first, at most limit.
func (s *Store) ListReports(ctx context.Context, limit int) ([]Report, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+reportColumns+" FROM report ORDER BY created_at DESC, id DESC LIMIT ?", limit)
	if err != nil {
		return nil, fmt.Errorf("list reports: %w", err)
	}
	defer rows.Close()
	out := []Report{}
	for rows.Next() {
		r, err := scanReport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteReport removes the report's row (its files are the caller's).
func (s *Store) DeleteReport(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM report WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
