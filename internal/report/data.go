package report

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
)

// Data reads the stored metrics and module tables. A table of a module that
// never ran does not exist: it reads as empty.
type Data struct {
	db     *sql.DB
	tables map[string]bool
}

// NewData lists the tables of db.
func NewData(ctx context.Context, db *sql.DB) (*Data, error) {
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table'")
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	defer rows.Close()
	d := &Data{db: db, tables: map[string]bool{}}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		d.tables[n] = true
	}
	return d, rows.Err()
}

// Has reports whether table exists.
func (d *Data) Has(table string) bool { return d.tables[table] }

// Series is one metric's points (one label set) in a range.
type Series struct {
	Module string
	Name   string
	Unit   string
	Labels map[string]string
	TS     []int64
	V      []float64
}

// Label returns one label value.
func (s Series) Label(k string) string { return s.Labels[k] }

// Disk is the disk a disk.*/smart.* series is about: the watched disk's
// name (label disk, ADR 005), or the device (label dev: zvols, data from
// before disks had names).
func (s Series) Disk() string {
	if d := s.Labels["disk"]; d != "" {
		return d
	}
	return s.Labels["dev"]
}

// Max returns the largest value and its time.
func (s Series) Max() (float64, int64) {
	m, at := math.Inf(-1), int64(0)
	for i, v := range s.V {
		if v > m {
			m = v
			if i < len(s.TS) {
				at = s.TS[i]
			}
		}
	}
	if len(s.V) == 0 {
		return 0, 0
	}
	return m, at
}

// Min returns the smallest value.
func (s Series) Min() float64 {
	if len(s.V) == 0 {
		return 0
	}
	m := s.V[0]
	for _, v := range s.V {
		m = min(m, v)
	}
	return m
}

// Avg returns the mean value.
func (s Series) Avg() float64 {
	if len(s.V) == 0 {
		return 0
	}
	t := 0.0
	for _, v := range s.V {
		t += v
	}
	return t / float64(len(s.V))
}

// Quantile returns the q-quantile (0..1) of the values, nearest rank.
func (s Series) Quantile(q float64) float64 {
	if len(s.V) == 0 {
		return 0
	}
	v := append([]float64(nil), s.V...)
	sort.Float64s(v)
	i := int(math.Ceil(q*float64(len(v)))) - 1
	return v[max(0, min(i, len(v)-1))]
}

// Above counts the values over th.
func (s Series) Above(th float64) int {
	n := 0
	for _, v := range s.V {
		if v > th {
			n++
		}
	}
	return n
}

// First and Last are the first and last values.
func (s Series) First() float64 {
	if len(s.V) == 0 {
		return 0
	}
	return s.V[0]
}

func (s Series) Last() float64 {
	if len(s.V) == 0 {
		return 0
	}
	return s.V[len(s.V)-1]
}

// Series returns metric name's points in [from, to], one Series per label set.
func (d *Data) Series(ctx context.Context, name string, from, to int64) ([]Series, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT m.id, m.module, m.labels, COALESCE(m.unit, ''), p.ts, p.value
		FROM metric m JOIN point p ON p.metric_id = m.id
		WHERE m.name = ? AND p.ts BETWEEN ? AND ? ORDER BY m.id, p.ts`, name, from, to)
	if err != nil {
		return nil, fmt.Errorf("metric %s: %w", name, err)
	}
	defer rows.Close()
	var out []Series
	last := int64(-1)
	for rows.Next() {
		var id, ts int64
		var mod, labels, unit string
		var v float64
		if err := rows.Scan(&id, &mod, &labels, &unit, &ts, &v); err != nil {
			return nil, err
		}
		if id != last {
			s := Series{Module: mod, Name: name, Unit: unit, Labels: map[string]string{}}
			_ = json.Unmarshal([]byte(labels), &s.Labels)
			out = append(out, s)
			last = id
		}
		s := &out[len(out)-1]
		s.TS = append(s.TS, ts)
		s.V = append(s.V, v)
	}
	return out, rows.Err()
}

// ModuleHasData reports whether module wrote a metric point in [from, to].
func (d *Data) ModuleHasData(ctx context.Context, module string, from, to int64) bool {
	var one int
	err := d.db.QueryRowContext(ctx, `SELECT 1 FROM point WHERE metric_id IN
		(SELECT id FROM metric WHERE module = ?) AND ts BETWEEN ? AND ? LIMIT 1`, module, from, to).Scan(&one)
	return err == nil
}

// Rows runs a query and returns its rows as column → value maps. The
// caller checks Has for the tables it reads.
func (d *Data) Rows(ctx context.Context, q string, args ...any) ([]map[string]any, error) {
	rows, err := d.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		m := make(map[string]any, len(cols))
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				vals[i] = string(b)
			}
			m[c] = vals[i]
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// f64, i64 and txt read a Rows value.
func f64(v any) float64 {
	switch x := v.(type) {
	case int64:
		return float64(x)
	case float64:
		return x
	case int:
		return float64(x)
	case string:
		var f float64
		_, _ = fmt.Sscan(x, &f)
		return f
	}
	return 0
}

func i64(v any) int64 { return int64(f64(v)) }

func txt(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	}
	return fmt.Sprint(v)
}
