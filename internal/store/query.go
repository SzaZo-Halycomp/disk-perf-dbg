package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Metric is one row of the metric catalog.
type Metric struct {
	ID     int64             `json:"id"`
	Module string            `json:"module"`
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels"`
	Unit   string            `json:"unit,omitempty"`
}

// ListMetrics returns the whole metric catalog, by name.
func (s *Store) ListMetrics(ctx context.Context) ([]Metric, error) {
	return s.metrics(ctx, "", nil)
}

func (s *Store) metrics(ctx context.Context, where string, args []any) ([]Metric, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT id, module, name, labels, COALESCE(unit, '') FROM metric "+where+" ORDER BY name, labels", args...)
	if err != nil {
		return nil, fmt.Errorf("list metrics: %w", err)
	}
	defer rows.Close()
	out := []Metric{}
	for rows.Next() {
		var (
			m      Metric
			labels string
		)
		if err := rows.Scan(&m.ID, &m.Module, &m.Name, &labels, &m.Unit); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(labels), &m.Labels); err != nil {
			return nil, fmt.Errorf("metric %d labels: %w", m.ID, err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SeriesSet is the answer of QueryMetrics, aligned for charting: TS holds
// the start of each time bucket, and Values[i][j] is the average of
// Series[i] in bucket TS[j], or nil when it has no sample there.
type SeriesSet struct {
	From   int64        `json:"from"`
	To     int64        `json:"to"`
	Step   int64        `json:"step"` // bucket width, ms
	Series []Metric     `json:"series"`
	TS     []int64      `json:"ts"`
	Values [][]*float64 `json:"values"`
}

// MaxBuckets caps the number of time buckets one query may return.
const MaxBuckets = 5000

// QueryMetrics returns every series whose metric name is in names, averaged
// into buckets of step ms between from and to (inclusive). step is raised
// when the range would need more than MaxBuckets buckets.
func (s *Store) QueryMetrics(ctx context.Context, names []string, from, to, step int64) (SeriesSet, error) {
	if to < from {
		return SeriesSet{}, fmt.Errorf("query: to (%d) is before from (%d)", to, from)
	}
	if min := (to - from) / MaxBuckets; step < min {
		step = min
	}
	if step < 1 {
		step = 1
	}
	set := SeriesSet{From: from, To: to, Step: step, Series: []Metric{}, TS: []int64{}, Values: [][]*float64{}}
	if len(names) == 0 {
		return set, nil
	}

	args := make([]any, len(names))
	for i, n := range names {
		args[i] = n
	}
	series, err := s.metrics(ctx, "WHERE name IN (?"+strings.Repeat(",?", len(names)-1)+")", args)
	if err != nil || len(series) == 0 {
		return set, err
	}
	set.Series = series

	index := make(map[int64]int, len(series))
	ids := make([]any, 0, len(series)+3)
	for i, m := range series {
		index[m.ID] = i
		ids = append(ids, m.ID)
	}
	in := `metric_id IN (?` + strings.Repeat(",?", len(series)-1) + `)`
	// Buckets are aligned to multiples of step, so the same range always
	// gives the same buckets.
	q := `SELECT metric_id, (ts / ?) * ? AS bucket, AVG(value) FROM point
		WHERE ` + in + ` AND ts BETWEEN ? AND ?
		GROUP BY metric_id, bucket`
	qargs := append(append([]any{step, step}, ids...), from, to)
	// Before the raw cutoff the raw points may be gone: read the 1-minute
	// rollups there, weighted by their sample counts (SPEC §4.4).
	if cut := s.RawCutoff(); cut > from {
		q = `SELECT metric_id, (ts / ?) * ? AS bucket, SUM(avg * cnt) / SUM(cnt) FROM point_1m
			WHERE ` + in + ` AND ts BETWEEN ? AND ?
			GROUP BY metric_id, bucket
			UNION ALL
			SELECT metric_id, (ts / ?) * ? AS bucket, AVG(value) FROM point
			WHERE ` + in + ` AND ts BETWEEN ? AND ?
			GROUP BY metric_id, bucket`
		qargs = append(append([]any{step, step}, ids...), from, min(to, cut-1))
		qargs = append(append(append(qargs, step, step), ids...), max(from, cut), to)
	}
	rows, err := s.db.QueryContext(ctx, q, qargs...)
	if err != nil {
		return set, fmt.Errorf("query points: %w", err)
	}
	defer rows.Close()

	type sample struct {
		series int
		bucket int64
		value  float64
	}
	var samples []sample
	buckets := map[int64]struct{}{}
	for rows.Next() {
		var (
			id int64
			sm sample
		)
		if err := rows.Scan(&id, &sm.bucket, &sm.value); err != nil {
			return set, err
		}
		sm.series = index[id]
		samples = append(samples, sm)
		buckets[sm.bucket] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return set, err
	}

	for b := range buckets {
		set.TS = append(set.TS, b)
	}
	sort.Slice(set.TS, func(i, j int) bool { return set.TS[i] < set.TS[j] })
	col := make(map[int64]int, len(set.TS))
	for j, b := range set.TS {
		col[b] = j
	}
	set.Values = make([][]*float64, len(series))
	for i := range set.Values {
		set.Values[i] = make([]*float64, len(set.TS))
	}
	for _, sm := range samples {
		v := sm.value
		set.Values[sm.series][col[sm.bucket]] = &v
	}
	return set, nil
}
