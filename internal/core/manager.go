package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"fbmon/internal/store"
)

// ErrUnknownModule is returned for a module name this build does not have.
var ErrUnknownModule = errors.New("unknown module")

// Manager brings modules up and down: migrations, prerequisite check, start,
// scheduling, stop. No module failure ever stops the manager (SPEC §10.6).
// Modules can be switched on and off while the app runs (SetEnabled).
type Manager struct {
	reg   *Registry
	store *store.Store
	cfg   *Config
	bus   *Bus
	clock Clock
	log   *slog.Logger
	sched *Scheduler

	// CheckTimeout bounds each module's Check, Start and Stop call.
	CheckTimeout time.Duration

	// persist, when set, saves an enabled switch to the config file before
	// it is applied.
	persist func(module string, enabled bool) error

	op sync.Mutex // serializes Start, Stop and SetEnabled

	mu      sync.Mutex // guards the fields below and cfg.Modules
	running map[string]bool
	order   []string // start order, for stopping in reverse
	cancel  context.CancelFunc
	runCtx  context.Context
}

func NewManager(reg *Registry, st *store.Store, cfg *Config, bus *Bus, clock Clock, log *slog.Logger) *Manager {
	m := &Manager{
		reg:          reg,
		store:        st,
		cfg:          cfg,
		bus:          bus,
		clock:        clock,
		log:          log,
		CheckTimeout: 10 * time.Second,
		running:      make(map[string]bool),
	}
	m.sched = NewScheduler(log, clock, m.recordResult)
	return m
}

// Scheduler returns the scheduler, for profile switches.
func (m *Manager) Scheduler() *Scheduler { return m.sched }

// SetPersist sets the function that saves enabled switches to the config file.
func (m *Manager) SetPersist(f func(module string, enabled bool) error) { m.persist = f }

// Start prepares every module and starts the scheduler. It returns an error
// only when the manager itself cannot work; problems of single modules end
// up in module_state instead.
func (m *Manager) Start(ctx context.Context) error {
	m.op.Lock()
	defer m.op.Unlock()
	m.mu.Lock()
	if m.cancel != nil {
		m.mu.Unlock()
		return errors.New("manager already started")
	}
	m.runCtx, m.cancel = context.WithCancel(context.WithoutCancel(ctx))
	m.mu.Unlock()
	m.sched.Start(m.runCtx)

	for name := range m.cfg.Modules {
		if _, ok := m.reg.byName[name]; !ok {
			m.log.Debug("config names a module this build does not have yet", "module", name)
		}
	}
	for _, mod := range m.reg.mods {
		m.bringUp(ctx, mod)
	}
	st := m.Status()
	m.log.Info("modules started", "registered", st.Registered, "running", st.Running, "scheduled", len(m.sched.Jobs()))
	return nil
}

func (m *Manager) moduleConfig(name string) (ModuleConfig, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg.Module(name)
}

// bringUp migrates, checks, starts and schedules one module, and records
// the outcome in module_state.
func (m *Manager) bringUp(ctx context.Context, mod Module) {
	name := mod.Name()
	log := m.log.With("module", name)
	info := mod.Describe()
	mc, configured := m.moduleConfig(name)
	state := store.ModuleState{Name: name, Enabled: !configured || mc.IsEnabled()}

	save := func() {
		if err := m.store.SetModuleState(ctx, state); err != nil {
			log.Error("cannot save module state", "err", err)
		}
	}

	if err := callSafely(func() error { return m.store.Migrate(ctx, "module/"+name, mod.Migrations()) }); err != nil {
		state.Reason = "migration failed: " + err.Error()
		log.Error("module unavailable", "reason", state.Reason)
		save()
		return
	}

	var pr PrereqResult
	err := m.withTimeout(ctx, func(cctx context.Context) error {
		pr = mod.Check(cctx)
		return nil
	})
	switch {
	case err != nil:
		state.Reason = "check failed: " + err.Error()
	case !pr.Available:
		state.Reason = pr.Reason
		if state.Reason == "" {
			state.Reason = "prerequisites not met"
		}
	default:
		state.Available = true
	}
	if !state.Available {
		log.Info("module not available", "reason", state.Reason)
		save()
		return
	}
	if !state.Enabled {
		log.Info("module disabled in config")
		save()
		return
	}

	env := ModuleEnv{
		Profile: m.sched.Profile,
		Store:   m.store,
		Config:  mc,
		Global:  m.cfg,
		Clock:   m.clock,
		Logger:  log,
		Bus:     m.bus,
	}
	// Start gets the long-lived context: streaming modules keep using it.
	m.mu.Lock()
	runCtx := m.runCtx
	m.mu.Unlock()
	if err := callSafely(func() error { return mod.Start(runCtx, env) }); err != nil {
		state.Available = false
		state.Reason = "start failed: " + err.Error()
		log.Error("module unavailable", "reason", state.Reason)
		save()
		return
	}
	save()
	m.mu.Lock()
	m.running[name] = true
	m.order = append(m.order, name)
	m.mu.Unlock()
	log.Info("module started")

	if info.Streaming {
		return
	}
	light, detailed := mc.Light, mc.Detailed
	if light == 0 {
		light, detailed = info.DefaultLight, info.DefaultDetailed
	}
	if err := m.sched.Add(Job{Name: name, Light: light, Detailed: detailed, Run: mod.Collect}); err != nil {
		log.Error("polling module not scheduled", "err", err)
	}
}

// takeDown unschedules and stops one running module.
func (m *Manager) takeDown(ctx context.Context, mod Module) {
	name := mod.Name()
	m.sched.Remove(name)
	if err := m.withTimeout(ctx, mod.Stop); err != nil {
		m.log.Warn("module stop failed", "module", name, "err", err)
	}
	m.mu.Lock()
	delete(m.running, name)
	for i, n := range m.order {
		if n == name {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
	m.mu.Unlock()
	m.log.Info("module stopped", "module", name)
}

// SetEnabled switches a module on or off while the app runs. The switch is
// saved to the config file first (when a persist function is set); if that
// fails, nothing changes.
func (m *Manager) SetEnabled(ctx context.Context, name string, enabled bool) error {
	m.op.Lock()
	defer m.op.Unlock()
	mod, ok := m.reg.byName[name]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownModule, name)
	}
	if m.persist != nil {
		if err := m.persist(name, enabled); err != nil {
			return fmt.Errorf("save config: %w", err)
		}
	}
	m.mu.Lock()
	if m.cfg.Modules == nil {
		m.cfg.Modules = make(map[string]ModuleConfig)
	}
	mc := m.cfg.Modules[name]
	mc.Enabled = &enabled
	m.cfg.Modules[name] = mc
	running := m.running[name]
	started := m.cancel != nil
	m.mu.Unlock()

	switch {
	case !started:
		// Not running yet: Start will pick up the new setting.
	case enabled && !running:
		m.bringUp(ctx, mod)
	case !enabled && running:
		m.takeDown(ctx, mod)
		if err := m.store.SetModuleState(ctx, m.stateAfterStop(ctx, name)); err != nil {
			m.log.Error("cannot save module state", "module", name, "err", err)
		}
	case !enabled:
		// Available or not, it is off now.
		st := m.stateAfterStop(ctx, name)
		if err := m.store.SetModuleState(ctx, st); err != nil {
			m.log.Error("cannot save module state", "module", name, "err", err)
		}
	}
	return nil
}

// stateAfterStop is the stored state of name with enabled switched off.
func (m *Manager) stateAfterStop(ctx context.Context, name string) store.ModuleState {
	st := store.ModuleState{Name: name}
	if all, err := m.store.ModuleStates(ctx); err == nil {
		for _, s := range all {
			if s.Name == name {
				st = s
			}
		}
	}
	st.Enabled = false
	return st
}

func (m *Manager) withTimeout(ctx context.Context, f func(context.Context) error) error {
	cctx, cancel := context.WithTimeout(ctx, m.CheckTimeout)
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- callSafely(func() error { return f(cctx) }) }()
	select {
	case err := <-errc:
		return err
	case <-cctx.Done():
		return fmt.Errorf("no answer within %s", m.CheckTimeout)
	}
}

func (m *Manager) recordResult(r Result) {
	if r.Err != nil {
		m.log.Warn("collect failed", "module", r.Job, "profile", r.Profile, "took", r.Duration, "err", r.Err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.store.RecordCollect(ctx, r.Job, r.Started.UnixMilli(), r.Err); err != nil {
		m.log.Error("cannot record collect result", "module", r.Job, "err", err)
	}
}

// Stop halts the scheduler, waits for running cycles, then stops each
// started module in reverse order.
func (m *Manager) Stop(ctx context.Context) {
	m.op.Lock()
	defer m.op.Unlock()
	m.mu.Lock()
	if m.cancel == nil {
		m.mu.Unlock()
		return
	}
	order := append([]string(nil), m.order...)
	m.mu.Unlock()

	done := make(chan struct{})
	go func() { m.sched.Stop(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		m.log.Warn("collect cycles still running at shutdown")
	}
	for i := len(order) - 1; i >= 0; i-- {
		mod := m.reg.byName[order[i]]
		if err := m.withTimeout(ctx, mod.Stop); err != nil {
			m.log.Warn("module stop failed", "module", mod.Name(), "err", err)
		}
	}
	m.mu.Lock()
	m.cancel()
	m.cancel = nil
	m.running = make(map[string]bool)
	m.order = nil
	m.mu.Unlock()
}

// Status is a summary for /api/health.
type Status struct {
	Profile    Profile `json:"profile"`
	Registered int     `json:"registered"`
	Running    int     `json:"running"`
	Skipped    uint64  `json:"skipped_cycles"`
	Dropped    uint64  `json:"dropped_events"`
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	running := len(m.running)
	m.mu.Unlock()
	return Status{
		Profile:    m.sched.Profile(),
		Registered: len(m.reg.mods),
		Running:    running,
		Skipped:    m.sched.Skipped(),
		Dropped:    m.bus.Dropped(),
	}
}

// ModuleView is a module as the Modules page shows it, without its stored state.
type ModuleView struct {
	Name     string       `json:"name"`
	Group    string       `json:"group"`
	Info     ModuleInfo   `json:"info"`
	Enabled  bool         `json:"enabled"`
	Running  bool         `json:"running"`
	Light    Duration     `json:"light,omitempty"`
	Detailed Duration     `json:"detailed,omitempty"`
	Config   ModuleConfig `json:"-"`
}

// Modules returns every registered module, in registration order.
func (m *Manager) Modules() []ModuleView {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ModuleView, 0, len(m.reg.mods))
	for _, mod := range m.reg.mods {
		info := mod.Describe()
		mc, configured := m.cfg.Module(mod.Name())
		v := ModuleView{
			Name:    mod.Name(),
			Group:   mod.Group(),
			Info:    info,
			Enabled: !configured || mc.IsEnabled(),
			Running: m.running[mod.Name()],
			Config:  mc,
		}
		if !info.Streaming {
			v.Light, v.Detailed = Duration(mc.Light), Duration(mc.Detailed)
			if v.Light == 0 {
				v.Light, v.Detailed = Duration(info.DefaultLight), Duration(info.DefaultDetailed)
			}
		}
		out = append(out, v)
	}
	return out
}

// EventTables returns the event tables of every registered module.
func (m *Manager) EventTables() []store.EventTable {
	var out []store.EventTable
	for _, mod := range m.reg.mods {
		out = append(out, mod.Describe().EventTables...)
	}
	return out
}

// RetainedTables returns every module table with a time column, event tab or
// not, of every registered module, enabled or not (SPEC §4.4).
func (m *Manager) RetainedTables() []store.EventTable {
	var out []store.EventTable
	for _, mod := range m.reg.mods {
		info := mod.Describe()
		out = append(append(out, info.EventTables...), info.OtherTables...)
	}
	return out
}

// Duration is a time.Duration that encodes to JSON as text, such as "30s".
type Duration time.Duration

func (d Duration) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	*d = Duration(v)
	return err
}

// Snapshot runs the extra incident snapshot of every running module that
// takes one (Snapshotter), in parallel, each within CheckTimeout.
func (m *Manager) Snapshot(ctx context.Context, incidentID int64) {
	m.mu.Lock()
	var snaps []Module
	for _, mod := range m.reg.Modules() {
		if _, ok := mod.(Snapshotter); ok && m.running[mod.Name()] {
			snaps = append(snaps, mod)
		}
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, mod := range snaps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := m.withTimeout(ctx, func(cctx context.Context) error {
				return mod.(Snapshotter).Snapshot(cctx, incidentID)
			})
			if err != nil {
				m.log.Warn("incident snapshot failed", "module", mod.Name(), "incident", incidentID, "err", err)
			}
		}()
	}
	wg.Wait()
}
