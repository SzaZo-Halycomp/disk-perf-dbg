package core

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"fbmon/internal/store"
)

// fakeModule is a configurable Module for tests.
type fakeModule struct {
	name      string
	streaming bool
	check     func() PrereqResult
	startErr  error
	migs      []string
	collects  atomic.Int32
	stopped   atomic.Bool
}

func (f *fakeModule) Name() string  { return f.name }
func (f *fakeModule) Group() string { return "test" }
func (f *fakeModule) Describe() ModuleInfo {
	return ModuleInfo{Title: f.name, Streaming: f.streaming,
		DefaultLight: 10 * time.Millisecond, DefaultDetailed: 5 * time.Millisecond}
}
func (f *fakeModule) Migrations() []string { return f.migs }
func (f *fakeModule) Check(context.Context) PrereqResult {
	if f.check != nil {
		return f.check()
	}
	return Available()
}
func (f *fakeModule) Start(context.Context, ModuleEnv) error { return f.startErr }
func (f *fakeModule) Stop(context.Context) error             { f.stopped.Store(true); return nil }
func (f *fakeModule) Collect(context.Context, Profile) error {
	f.collects.Add(1)
	return nil
}
func (f *fakeModule) Rules() []Rule { return nil }
func (f *fakeModule) ReportSection(context.Context, TimeRange) (Section, error) {
	return Section{}, nil
}

func TestManagerDegradesGracefully(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	off := false
	cfg, _ := ParseConfig(nil)
	cfg.Modules["disabled"] = ModuleConfig{Enabled: &off}

	good := &fakeModule{name: "good", migs: []string{"CREATE TABLE good_event (ts INTEGER)"}}
	mods := []*fakeModule{
		good,
		{name: "stream", streaming: true},
		{name: "missing", check: func() PrereqResult { return Unavailable("no /host/proc") }},
		{name: "panicky", check: func() PrereqResult { panic("bad check") }},
		{name: "nostart", startErr: errors.New("socket refused")},
		{name: "badmig", migs: []string{"NOT SQL"}},
		{name: "disabled"},
	}
	reg := NewRegistry()
	for _, m := range mods {
		if err := reg.Register(m); err != nil {
			t.Fatal(err)
		}
	}
	if reg.Register(&fakeModule{name: "good"}) == nil {
		t.Error("duplicate name accepted")
	}

	mgr := NewManager(reg, st, cfg, NewBus(), SystemClock, quietLog())
	if err := mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	if s := mgr.Status(); s.Registered != 7 || s.Running != 2 {
		t.Errorf("status %+v, want 7 registered, 2 running (good, stream)", s)
	}
	stopCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	mgr.Stop(stopCtx)

	if good.collects.Load() < 2 {
		t.Errorf("good collected %d times", good.collects.Load())
	}
	if mods[1].collects.Load() != 0 {
		t.Error("streaming module was scheduled")
	}
	if !good.stopped.Load() || !mods[1].stopped.Load() {
		t.Error("started modules were not stopped")
	}

	states, err := st.ModuleStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]store.ModuleState{}
	for _, s := range states {
		byName[s.Name] = s
	}
	want := map[string]struct {
		available, enabled bool
		reason             string
	}{
		"good":     {true, true, ""},
		"stream":   {true, true, ""},
		"missing":  {false, true, "no /host/proc"},
		"panicky":  {false, true, "check failed: panic: bad check"},
		"nostart":  {false, true, "start failed: socket refused"},
		"disabled": {true, false, ""},
	}
	for name, w := range want {
		s := byName[name]
		if s.Available != w.available || s.Enabled != w.enabled || s.Reason != w.reason {
			t.Errorf("%s: got %+v, want %+v", name, s, w)
		}
	}
	if s := byName["badmig"]; s.Available || s.Reason == "" {
		t.Errorf("badmig: %+v", s)
	}
	if byName["good"].LastOK == 0 {
		t.Error("good has no last_ok")
	}
}
