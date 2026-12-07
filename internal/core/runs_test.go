package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fbmon/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestRunsSwitchProfileAndMarks(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	bus := NewBus()
	events, cancel := bus.Subscribe("", 16)
	defer cancel()
	sched := NewScheduler(quietLog(), SystemClock, nil)
	runs := NewRuns(st, sched, bus, SystemClock, quietLog(), "hang")

	if _, err := runs.Start(ctx, "x", "", "turbo"); !errors.Is(err, ErrInvalidProfile) {
		t.Fatalf("bad profile: %v", err)
	}
	run, err := runs.Start(ctx, "  ", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(run.Name, "Run ") || run.Profile != "detailed" || sched.Profile() != ProfileDetailed {
		t.Errorf("run %+v, profile %s", run, sched.Profile())
	}

	m, err := runs.AddMark(ctx, " PTS HANG at save ", "ui", 0)
	if err != nil {
		t.Fatal(err)
	}
	if m.RunID != run.ID || m.Note != "PTS HANG at save" || m.TS == 0 {
		t.Errorf("mark %+v", m)
	}
	if _, err := runs.AddMark(ctx, strings.Repeat("x", MaxMarkNote+1), "ui", 0); err == nil {
		t.Error("over-long note accepted")
	}

	if _, err := runs.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if sched.Profile() != ProfileLight {
		t.Error("profile not back to light after stop")
	}
	if _, err := runs.Stop(ctx); !errors.Is(err, ErrNoActiveRun) {
		t.Errorf("second stop: %v", err)
	}
	m2, _ := runs.AddMark(ctx, "after", "api", 12345)
	if m2.RunID != 0 || m2.TS != 12345 {
		t.Errorf("mark outside a run: %+v", m2)
	}

	var topics []string
	for len(events) > 0 {
		topics = append(topics, (<-events).Topic)
	}
	want := "run.started mark.added mark.keyword run.stopped mark.added"
	if got := strings.Join(topics, " "); got != want {
		t.Errorf("events %q, want %q", got, want)
	}
}

func TestRunsResume(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	if _, err := st.StartRun(ctx, "left over", "", "detailed", 1); err != nil {
		t.Fatal(err)
	}
	sched := NewScheduler(quietLog(), SystemClock, nil)
	if err := NewRuns(st, sched, NewBus(), SystemClock, quietLog(), "").Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if sched.Profile() != ProfileDetailed {
		t.Error("active run's profile not resumed")
	}
}

func TestSetEnabledLive(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	cfg, _ := ParseConfig(nil)
	mod := &fakeModule{name: "m"}
	reg := NewRegistry()
	_ = reg.Register(mod)
	mgr := NewManager(reg, st, cfg, NewBus(), SystemClock, quietLog())

	var saved []bool
	failSave := false
	mgr.SetPersist(func(name string, enabled bool) error {
		if failSave {
			return errors.New("read-only file system")
		}
		saved = append(saved, enabled)
		return nil
	})
	if err := mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer mgr.Stop(ctx)
	if got := mgr.Scheduler().Jobs(); len(got) != 1 {
		t.Fatalf("jobs %v", got)
	}

	if err := mgr.SetEnabled(ctx, "m", false); err != nil {
		t.Fatal(err)
	}
	if !mod.stopped.Load() || len(mgr.Scheduler().Jobs()) != 0 || mgr.Status().Running != 0 {
		t.Error("module still running after disable")
	}
	states, _ := st.ModuleStates(ctx)
	if len(states) != 1 || states[0].Enabled || !states[0].Available {
		t.Errorf("state after disable: %+v", states)
	}
	n := mod.collects.Load()
	time.Sleep(30 * time.Millisecond)
	if mod.collects.Load() != n {
		t.Error("disabled module still collects")
	}

	failSave = true
	if err := mgr.SetEnabled(ctx, "m", true); err == nil {
		t.Fatal("enable succeeded although the config could not be saved")
	}
	if mgr.Status().Running != 0 {
		t.Error("module started although saving failed")
	}
	failSave = false

	if err := mgr.SetEnabled(ctx, "m", true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if mgr.Status().Running != 1 || mod.collects.Load() == n {
		t.Error("module not running again after enable")
	}
	if mc, _ := cfg.Module("m"); !mc.IsEnabled() {
		t.Error("in-memory config not updated")
	}
	if len(saved) != 2 || saved[0] || !saved[1] {
		t.Errorf("persist calls %v, want [false true]", saved)
	}
	if err := mgr.SetEnabled(ctx, "nope", true); !errors.Is(err, ErrUnknownModule) {
		t.Errorf("unknown module: %v", err)
	}
}

func TestSetModuleEnabledInFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fbmon.yaml")
	orig := `# my settings
server:
  listen: "0.0.0.0:8080"   # keep this comment
modules:
  host:  { enabled: true,  light: 30s, detailed: 5s }
  disks: { light: 30s, detailed: 2s, include: "^(sd|nvme)" }
`
	if err := os.WriteFile(path, []byte(orig), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := SetModuleEnabledInFile(path, "host", false); err != nil {
		t.Fatal(err)
	}
	if err := SetModuleEnabledInFile(path, "disks", false); err != nil {
		t.Fatal(err)
	}
	if err := SetModuleEnabledInFile(path, "demo", true); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	text := string(data)
	for _, want := range []string{"# my settings", "# keep this comment", "include:"} {
		if !strings.Contains(text, want) {
			t.Errorf("lost %q:\n%s", want, text)
		}
	}
	cfg, err := ParseConfig(data)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"host": false, "disks": false, "demo": true} {
		if mc, _ := cfg.Module(name); mc.IsEnabled() != want {
			t.Errorf("%s enabled = %v, want %v", name, mc.IsEnabled(), want)
		}
	}
	if d, _ := cfg.Module("disks"); d.Extra["include"] != "^(sd|nvme)" || d.Detailed != 2*time.Second {
		t.Errorf("disks lost settings: %+v", d)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, want 0640", fi.Mode().Perm())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".fbmon.yaml.*")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}

	// A missing file is created.
	fresh := filepath.Join(dir, "new", "fbmon.yaml")
	if err := SetModuleEnabledInFile(fresh, "demo", true); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(fresh)
	if cfg, err := ParseConfig(data); err != nil {
		t.Fatal(err)
	} else if mc, _ := cfg.Module("demo"); !mc.IsEnabled() {
		t.Errorf("new file: demo not enabled:\n%s", data)
	}
}
