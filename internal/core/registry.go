package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"fbmon/internal/store"
)

// Registry holds every module compiled into fbmon.
type Registry struct {
	mods   []Module
	byName map[string]Module
}

func NewRegistry() *Registry {
	return &Registry{byName: make(map[string]Module)}
}

// Register adds m. Names must be unique.
func (r *Registry) Register(m Module) error {
	name := m.Name()
	if name == "" {
		return errors.New("module with empty name")
	}
	if _, dup := r.byName[name]; dup {
		return fmt.Errorf("module %q registered twice", name)
	}
	r.mods = append(r.mods, m)
	r.byName[name] = m
	return nil
}

// Modules returns the registered modules in registration order.
func (r *Registry) Modules() []Module { return append([]Module(nil), r.mods...) }

// Manager brings modules up and down: migrations, prerequisite check, start,
// scheduling, stop. No module failure ever stops the manager (SPEC §10.6).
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

	mu      sync.Mutex
	started []Module
	cancel  context.CancelFunc
	done    chan struct{}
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
	}
	m.sched = NewScheduler(log, clock, m.recordResult)
	return m
}

// Scheduler returns the scheduler, for profile switches.
func (m *Manager) Scheduler() *Scheduler { return m.sched }

// Start prepares every module and starts the scheduler in the background.
// It returns an error only when the manager itself cannot work; problems of
// single modules end up in module_state instead.
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.done != nil {
		return errors.New("manager already started")
	}
	for name := range m.cfg.Modules {
		if _, ok := m.reg.byName[name]; !ok {
			m.log.Debug("config names a module this build does not have yet", "module", name)
		}
	}

	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var jobs []Job
	for _, mod := range m.reg.mods {
		if job, ok := m.bringUp(ctx, runCtx, mod); ok {
			jobs = append(jobs, job)
		}
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Name < jobs[j].Name })

	m.cancel = cancel
	m.done = make(chan struct{})
	go func() {
		defer close(m.done)
		m.sched.Run(runCtx, jobs)
	}()
	m.log.Info("modules started", "registered", len(m.reg.mods), "running", len(m.started), "scheduled", len(jobs))
	return nil
}

// bringUp migrates, checks and starts one module. It returns the module's
// scheduler job when the module is a running polling module.
func (m *Manager) bringUp(ctx, runCtx context.Context, mod Module) (Job, bool) {
	name := mod.Name()
	log := m.log.With("module", name)
	info := mod.Describe()
	mc, configured := m.cfg.Module(name)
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
		return Job{}, false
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
		return Job{}, false
	}
	if !state.Enabled {
		log.Info("module disabled in config")
		save()
		return Job{}, false
	}

	env := ModuleEnv{
		Store:  m.store,
		Config: mc,
		Global: m.cfg,
		Clock:  m.clock,
		Logger: log,
		Bus:    m.bus,
	}
	// Start gets the long-lived context: streaming modules keep using it.
	if err := callSafely(func() error { return mod.Start(runCtx, env) }); err != nil {
		state.Available = false
		state.Reason = "start failed: " + err.Error()
		log.Error("module unavailable", "reason", state.Reason)
		save()
		return Job{}, false
	}
	save()
	m.started = append(m.started, mod)
	log.Info("module started")

	if info.Streaming {
		return Job{}, false
	}
	light, detailed := mc.Light, mc.Detailed
	if light == 0 {
		light, detailed = info.DefaultLight, info.DefaultDetailed
	}
	if light <= 0 || detailed <= 0 {
		log.Error("polling module has no interval, not scheduled")
		return Job{}, false
	}
	return Job{Name: name, Light: light, Detailed: detailed, Run: mod.Collect}, true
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
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel == nil {
		return
	}
	m.cancel()
	select {
	case <-m.done:
	case <-ctx.Done():
		m.log.Warn("collect cycles still running at shutdown")
	}
	for i := len(m.started) - 1; i >= 0; i-- {
		mod := m.started[i]
		if err := m.withTimeout(ctx, mod.Stop); err != nil {
			m.log.Warn("module stop failed", "module", mod.Name(), "err", err)
		}
	}
	m.started = nil
	m.cancel = nil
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
	running := len(m.started)
	m.mu.Unlock()
	return Status{
		Profile:    m.sched.Profile(),
		Registered: len(m.reg.mods),
		Running:    running,
		Skipped:    m.sched.Skipped(),
		Dropped:    m.bus.Dropped(),
	}
}
