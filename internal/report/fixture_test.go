package report

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"fbmon/internal/core"
	"fbmon/internal/modules"
	"fbmon/internal/store"
)

// fx is a store with every module's tables, for rule tests.
type fx struct {
	t   *testing.T
	ctx context.Context
	st  *store.Store
	cfg *core.Config
	t0  int64 // epoch ms; offsets in seconds are relative to it
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newFx(t *testing.T) *fx {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg, err := core.ParseConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range modules.All(cfg, nil, nil) {
		if err := st.Migrate(ctx, "module/"+m.Name(), m.Migrations()); err != nil {
			t.Fatal(err)
		}
	}
	return &fx{t: t, ctx: ctx, st: st, cfg: cfg, t0: 1_800_000_000_000}
}

func (f *fx) at(sec float64) int64 { return f.t0 + int64(sec*1000) }

// series writes values every step seconds from second from.
func (f *fx) series(module, name, unit string, labels map[string]string, from, step float64, vals ...float64) {
	f.t.Helper()
	err := f.st.WriteBatch(f.ctx, func(b *store.Batch) error {
		for i, v := range vals {
			if err := b.Point(store.Point{Module: module, Name: name, Unit: unit, Labels: labels,
				TS: f.at(from + float64(i)*step), Value: v}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

// flat writes n equal values every step seconds from second 0.
func (f *fx) flat(module, name, unit string, labels map[string]string, v float64, n int, step float64) {
	vals := make([]float64, n)
	for i := range vals {
		vals[i] = v
	}
	f.series(module, name, unit, labels, 0, step, vals...)
}

func (f *fx) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.st.DB().ExecContext(f.ctx, q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

// eval evaluates the range [0 s, sec].
func (f *fx) eval(sec float64) Result {
	f.t.Helper()
	res, err := NewEngine(f.st, f.cfg, core.SystemClock, quietLog()).Evaluate(f.ctx,
		Scope{Kind: "range", From: f.t0, To: f.at(sec)})
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func verdict(res Result, id string) Verdict {
	for _, v := range res.Verdicts {
		if v.Rule == id {
			return v
		}
	}
	return Verdict{}
}

func topID(res Result) string {
	if res.Top == nil {
		return ""
	}
	return res.Top.Rule
}

// fixture is a recorded window of a real scenario (testdata/report/*.json.gz):
// every metric point and module table row in it, plus incidents and marks.
type fixture struct {
	Name      string                      `json:"name"`
	Note      string                      `json:"note"`
	From      int64                       `json:"from"`
	To        int64                       `json:"to"`
	Expect    string                      `json:"expect"` // top verdict
	Points    [][]any                     `json:"points"` // module, name, unit, labels json, ts, value
	Tables    map[string][]map[string]any `json:"tables"`
	Incidents []store.Incident            `json:"incidents"`
	Marks     []store.Mark                `json:"marks"`
	Config    string                      `json:"config"` // fbmon.yaml of the scenario
}

func loadFixture(t *testing.T, name string) (*fx, fixture) {
	t.Helper()
	fh, err := os.Open(filepath.Join("..", "..", "testdata", "report", name+".json.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	zr, err := gzip.NewReader(fh)
	if err != nil {
		t.Fatal(err)
	}
	var fix fixture
	if err := json.NewDecoder(zr).Decode(&fix); err != nil {
		t.Fatal(err)
	}
	f := newFx(t)
	if fix.Config != "" {
		if f.cfg, err = core.ParseConfig([]byte(fix.Config)); err != nil {
			t.Fatal(err)
		}
	}
	err = f.st.WriteBatch(f.ctx, func(b *store.Batch) error {
		for _, p := range fix.Points {
			labels := map[string]string{}
			_ = json.Unmarshal([]byte(p[3].(string)), &labels)
			if err := b.Point(store.Point{Module: p[0].(string), Name: p[1].(string), Unit: p[2].(string),
				Labels: labels, TS: int64(p[4].(float64)), Value: p[5].(float64)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for table, rows := range fix.Tables {
		for _, r := range rows {
			cols := make([]string, 0, len(r))
			for c := range r {
				cols = append(cols, c)
			}
			sort.Strings(cols)
			args := make([]any, len(cols))
			for i, c := range cols {
				args[i] = r[c]
			}
			f.exec("INSERT INTO "+table+"("+strings.Join(cols, ", ")+") VALUES (?"+strings.Repeat(", ?", len(cols)-1)+")", args...)
		}
	}
	for _, in := range fix.Incidents {
		if _, err := f.st.SaveIncident(f.ctx, store.Incident{OpenedAt: in.OpenedAt, ClosedAt: in.ClosedAt,
			Triggers: in.Triggers, Summary: in.Summary}); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range fix.Marks {
		if _, err := f.st.AddMark(f.ctx, store.Mark{TS: m.TS, Note: m.Note, Source: m.Source}); err != nil {
			t.Fatal(err)
		}
	}
	return f, fix
}
