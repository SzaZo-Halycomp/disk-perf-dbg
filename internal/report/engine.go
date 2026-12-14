package report

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/store"
)

// Scope is what a report covers.
type Scope struct {
	Kind       string `json:"kind"` // run, incident or range
	From       int64  `json:"from"`
	To         int64  `json:"to"`
	RunID      int64  `json:"run_id,omitempty"`
	IncidentID int64  `json:"incident_id,omitempty"`
}

// Window is one evaluated part of the scope: the whole range, or one
// incident.
type Window struct {
	Label    string          `json:"label"`
	From     int64           `json:"from"`
	To       int64           `json:"to"`
	Incident *store.Incident `json:"incident,omitempty"`
	Verdicts []Verdict       `json:"verdicts"`
	Top      *Verdict        `json:"top,omitempty"`
}

// Result is the rule engine's answer for a scope.
type Result struct {
	Scope    Scope           `json:"scope"`
	Windows  []Window        `json:"windows"`
	Verdicts []Verdict       `json:"verdicts"` // per rule, its best window
	Top      *Verdict        `json:"top,omitempty"`
	Avail    map[string]bool `json:"modules_with_data"`
}

// IncidentPad is evaluated around an incident: a stall can start before
// the first trigger and its causes show up a little earlier.
const IncidentPad = 30 * time.Second

// MinTopConfidence is the least confidence of a cause to be the top verdict.
const MinTopConfidence = 0.4

// Engine evaluates the rules on the stored data.
type Engine struct {
	st    *store.Store
	cfg   *core.Config
	clock core.Clock
	log   *slog.Logger
}

// NewEngine returns an engine.
func NewEngine(st *store.Store, cfg *core.Config, clock core.Clock, log *slog.Logger) *Engine {
	clockLoc.Store(zone(cfg))
	return &Engine{st: st, cfg: cfg, clock: clock, log: log}
}

// allModules are every module a rule names.
func allModules() []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range Rules {
		for _, m := range r.Modules {
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	return out
}

// Evaluate runs every rule on the scope's range and on each incident in it.
func (en *Engine) Evaluate(ctx context.Context, sc Scope) (Result, error) {
	data, err := NewData(ctx, en.st.DB())
	if err != nil {
		return Result{}, err
	}
	res := Result{Scope: sc, Avail: map[string]bool{}}
	for _, m := range allModules() {
		res.Avail[m] = data.ModuleHasData(ctx, m, sc.From, sc.To)
	}
	marks, err := en.st.ListMarks(ctx, sc.From, sc.To)
	if err != nil {
		return res, err
	}
	var incidents []store.Incident
	if sc.Kind == "incident" {
		in, err := en.st.GetIncident(ctx, sc.IncidentID)
		if err != nil {
			return res, fmt.Errorf("incident %d: %w", sc.IncidentID, err)
		}
		incidents = []store.Incident{in}
	} else {
		if incidents, err = en.st.ListIncidents(ctx, sc.From, sc.To, 0); err != nil {
			return res, err
		}
		sort.Slice(incidents, func(i, j int) bool { return incidents[i].OpenedAt < incidents[j].OpenedAt })
		res.Windows = append(res.Windows, en.window(ctx, data, res.Avail, "range", sc.From, sc.To, nil, marks))
	}
	for i := range incidents {
		in := incidents[i]
		end := in.ClosedAt
		if end == 0 {
			end = en.clock.Now().UnixMilli()
		}
		from, to := in.OpenedAt-IncidentPad.Milliseconds(), end+IncidentPad.Milliseconds()
		res.Windows = append(res.Windows, en.window(ctx, data, res.Avail, fmt.Sprintf("incident %d", in.ID), from, to,
			&in, marksIn(marks, from, to)))
	}
	res.Verdicts = best(res.Windows)
	res.Top = top(res.Verdicts)
	return res, nil
}

func marksIn(marks []store.Mark, from, to int64) []store.Mark {
	var out []store.Mark
	for _, m := range marks {
		if m.TS >= from && m.TS <= to {
			out = append(out, m)
		}
	}
	return out
}

// EvaluateWindow runs every rule on one window (the incident detail page).
func (en *Engine) EvaluateWindow(ctx context.Context, from, to int64, in *store.Incident) (Window, error) {
	data, err := NewData(ctx, en.st.DB())
	if err != nil {
		return Window{}, err
	}
	avail := map[string]bool{}
	for _, m := range allModules() {
		avail[m] = data.ModuleHasData(ctx, m, from-10*time.Minute.Milliseconds(), to)
	}
	marks, err := en.st.ListMarks(ctx, from, to)
	if err != nil {
		return Window{}, err
	}
	label := "range"
	if in != nil {
		label = fmt.Sprintf("incident %d", in.ID)
	}
	return en.window(ctx, data, avail, label, from, to, in, marks), nil
}

func (en *Engine) window(ctx context.Context, data *Data, avail map[string]bool, label string, from, to int64,
	in *store.Incident, marks []store.Mark) Window {
	env := &Env{ctx: ctx, Data: data, From: from, To: to, Th: en.cfg.Settings().Incidents.Thresholds, Avail: avail,
		Marks: marks, Incident: in, Log: func(err error) { en.log.Warn("report rule data", "err", err) }}
	nl, _ := en.cfg.Module("net-latency")
	env.ClientGapMs = float64(nl.Int("client_gap_ms", 5000))
	ts, _ := en.cfg.Module("tcp-stats")
	env.Ports, _ = ts.Ports("ports", []uint16{3050, 8100})
	w := Window{Label: label, From: from, To: to, Incident: in}
	for _, r := range Rules {
		v := evalRule(r, env)
		v.Window = label
		w.Verdicts = append(w.Verdicts, v)
	}
	w.Top = top(w.Verdicts)
	return w
}

func evalRule(r Rule, env *Env) (v Verdict) {
	var missing []string
	for _, m := range r.Modules {
		if !env.Avail[m] {
			missing = append(missing, m)
		}
	}
	defer func() {
		if p := recover(); p != nil {
			v = env.verdict()
			v.Status, v.Summary = StatusNotEvaluated, fmt.Sprintf("rule failed: %v", p)
		}
		v.Rule, v.Title, v.Kind, v.Missing = r.ID, r.Title, r.Kind, missing
		if v.Evidence == nil {
			v.Evidence = []Evidence{}
		}
	}()
	if len(missing) == len(r.Modules) {
		v = env.verdict()
		v.Status = StatusNotEvaluated
		v.Summary = "not evaluated (module " + strings.Join(missing, ", ") + " not available)"
		return v
	}
	v = r.Eval(env)
	v.From, v.To = env.From, env.To
	return v
}

// best picks each rule's verdict from the window where it was most sure.
func best(ws []Window) []Verdict {
	var out []Verdict
	for i := range Rules {
		var b *Verdict
		for _, w := range ws {
			v := w.Verdicts[i]
			v.Window = w.Label
			// on a tie the incident's window says more than the whole range
			if b == nil || rank(v) > rank(*b) || (rank(v) == rank(*b) && w.Incident != nil && b.Window == "range") {
				vv := v
				b = &vv
			}
		}
		if b != nil {
			out = append(out, *b)
		}
	}
	return out
}

func rank(v Verdict) float64 {
	switch v.Status {
	case StatusFired:
		return 1 + v.Confidence
	case StatusNotFired:
		return 0.5
	}
	return 0
}

// top is the most likely cause, nil when none is sure enough.
func top(vs []Verdict) *Verdict {
	var t *Verdict
	for i := range vs {
		v := vs[i]
		if v.Kind != KindCause || !v.Fired() || v.Confidence < MinTopConfidence {
			continue
		}
		if t == nil || v.Confidence > t.Confidence {
			vv := v
			t = &vv
		}
	}
	return t
}
