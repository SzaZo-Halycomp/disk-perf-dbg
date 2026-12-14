package store

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// EventTable describes a table the Events page can show. Tables and columns
// come from code (core or a module's Describe), never from a request, and
// are checked against identRe before they reach SQL.
type EventTable struct {
	ID      string        `json:"id"`    // tab id, e.g. "marks"
	Title   string        `json:"title"` // tab title
	Table   string        `json:"-"`     // SQL table
	TSCol   string        `json:"ts_column"`
	Columns []EventColumn `json:"columns"`
	// Retention of the table's rows (SPEC §4.4); the zero value is raw.
	Retention Retention `json:"-"`
}

// EventColumn is one column of an event table.
type EventColumn struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Type  string `json:"type"` // "time" (epoch ms), "number", "text"
}

var identRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// Validate checks that the table and column names are plain identifiers.
func (t EventTable) Validate() error {
	if !identRe.MatchString(t.Table) || !identRe.MatchString(t.TSCol) {
		return fmt.Errorf("event table %q: bad table or ts column name", t.ID)
	}
	for _, c := range t.Columns {
		if !identRe.MatchString(c.Name) {
			return fmt.Errorf("event table %q: bad column name %q", t.ID, c.Name)
		}
	}
	return nil
}

// MaxEventRows caps one Events page query.
const MaxEventRows = 10000

// QueryEvents returns the rows of t with from <= ts <= to, newest first, at
// most limit, and whether there were more.
func (s *Store) QueryEvents(ctx context.Context, t EventTable, from, to int64, limit int) ([]map[string]any, bool, error) {
	if err := t.Validate(); err != nil {
		return nil, false, err
	}
	if limit < 1 || limit > MaxEventRows {
		limit = MaxEventRows
	}
	cols := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		cols[i] = c.Name
	}
	q := fmt.Sprintf("SELECT %s FROM %s WHERE %s BETWEEN ? AND ? ORDER BY %s DESC LIMIT ?",
		strings.Join(cols, ", "), t.Table, t.TSCol, t.TSCol)
	rows, err := s.db.QueryContext(ctx, q, from, to, limit+1)
	if err != nil {
		return nil, false, fmt.Errorf("events %s: %w", t.ID, err)
	}
	defer rows.Close()
	out := []map[string]any{}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return nil, false, err
		}
		row := make(map[string]any, len(cols))
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				row[c] = string(b)
			} else {
				row[c] = vals[i]
			}
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}
