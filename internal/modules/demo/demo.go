// Package demo is a test signal for the timeline: no prerequisites, just a
// sine and a sawtooth. It is off by default; enable it on the Modules page
// or with `demo: { enabled: true }` in fbmon.yaml.
package demo

import (
	"context"
	"math"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/store"
)

const (
	sinePeriod = 5 * time.Minute
	sawPeriod  = time.Minute
)

// Module produces demo.sine (two phases) and demo.saw.
type Module struct {
	env core.ModuleEnv
}

func New() *Module { return &Module{} }

func (*Module) Name() string  { return "demo" }
func (*Module) Group() string { return "test" }

func (*Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title:       "Demo signal",
		Description: "Test signal for the timeline: a 5-minute sine in two phases and a 1-minute sawtooth. Off by default.",
		Metrics: []core.MetricInfo{
			{Name: "demo.sine", Unit: "%", Description: "50 ± 40, period 5 min; label phase=0|90"},
			{Name: "demo.saw", Unit: "%", Description: "0 → 100 every minute"},
		},
		DefaultLight:    10 * time.Second,
		DefaultDetailed: time.Second,
	}
}

func (*Module) Migrations() []string                                { return nil }
func (*Module) Check(context.Context) core.PrereqResult             { return core.Available() }
func (m *Module) Start(_ context.Context, env core.ModuleEnv) error { m.env = env; return nil }
func (*Module) Stop(context.Context) error                          { return nil }
func (*Module) Rules() []core.Rule                                  { return nil }

func (*Module) ReportSection(context.Context, core.TimeRange) (core.Section, error) {
	return core.Section{}, nil // the demo signal is never part of a report
}

// Values returns the demo values at t: sine at phase 0 and 90 degrees, and saw.
func Values(t time.Time) (sine0, sine90, saw float64) {
	sec := float64(t.UnixMilli()) / 1000
	x := 2 * math.Pi * sec / sinePeriod.Seconds()
	sine0 = 50 + 40*math.Sin(x)
	sine90 = 50 + 40*math.Sin(x+math.Pi/2)
	saw = math.Mod(sec, sawPeriod.Seconds()) / sawPeriod.Seconds() * 100
	return
}

func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	now := m.env.Clock.Now()
	ts := now.UnixMilli()
	s0, s90, saw := Values(now)
	return m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		for _, p := range []store.Point{
			{Module: "demo", Name: "demo.sine", Unit: "%", Labels: map[string]string{"phase": "0"}, TS: ts, Value: s0},
			{Module: "demo", Name: "demo.sine", Unit: "%", Labels: map[string]string{"phase": "90"}, TS: ts, Value: s90},
			{Module: "demo", Name: "demo.saw", Unit: "%", TS: ts, Value: saw},
		} {
			if err := b.Point(p); err != nil {
				return err
			}
		}
		return nil
	})
}
