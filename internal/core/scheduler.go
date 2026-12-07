package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Job is one polling module as the scheduler sees it.
type Job struct {
	Name     string
	Light    time.Duration
	Detailed time.Duration
	Run      func(ctx context.Context, p Profile) error
}

func (j Job) interval(p Profile) time.Duration {
	if p == ProfileDetailed {
		return j.Detailed
	}
	return j.Light
}

// Result is the outcome of one collect cycle.
type Result struct {
	Job      string
	Profile  Profile
	Started  time.Time
	Duration time.Duration
	Err      error
}

// Scheduler runs each job on the interval of the current profile (SPEC §3.2).
//
// The profile is "detailed" while a detailed run is active (SetProfile) or a
// burst is in progress (Burst), else "light". A cycle that is still running
// when the next one is due is not started again: that tick is skipped and a
// warning is logged (SPEC §10.7). Each cycle gets a time budget equal to its
// interval, through its context.
type Scheduler struct {
	log      *slog.Logger
	clock    Clock
	onResult func(Result)

	mu         sync.Mutex
	base       Profile
	burstUntil time.Time
	changed    chan struct{} // closed and replaced when the profile may have changed
	kicked     chan struct{} // closed and replaced by Kick
	burstTimer *time.Timer
	ctx        context.Context
	loops      map[string]*loopHandle

	skipped atomic.Uint64
}

func NewScheduler(log *slog.Logger, clock Clock, onResult func(Result)) *Scheduler {
	if onResult == nil {
		onResult = func(Result) {}
	}
	return &Scheduler{
		log:      log,
		clock:    clock,
		onResult: onResult,
		base:     ProfileLight,
		changed:  make(chan struct{}),
		kicked:   make(chan struct{}),
	}
}

// Kick starts one extra cycle in every loop now, with the profile in
// effect (SPEC §4.3: an immediate snapshot when an incident opens). A loop
// whose cycle is still running keeps that one: it is recent enough.
func (s *Scheduler) Kick() {
	s.mu.Lock()
	close(s.kicked)
	s.kicked = make(chan struct{})
	s.mu.Unlock()
}

func (s *Scheduler) kickCh() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.kicked
}

// Profile returns the profile in effect now.
func (s *Scheduler) Profile() Profile {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.profileLocked()
}

func (s *Scheduler) profileLocked() Profile {
	if s.base == ProfileDetailed || s.clock.Now().Before(s.burstUntil) {
		return ProfileDetailed
	}
	return ProfileLight
}

// SetProfile sets the base profile, for example when a run starts or stops.
func (s *Scheduler) SetProfile(p Profile) error {
	if !p.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidProfile, p)
	}
	s.mu.Lock()
	s.base = p
	s.notifyLocked()
	s.mu.Unlock()
	return nil
}

// Burst switches to the detailed profile for d, or extends a burst that is
// already running (SPEC §4.3: N minutes after an incident).
func (s *Scheduler) Burst(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := s.clock.Now().Add(d)
	if until.After(s.burstUntil) {
		s.burstUntil = until
	}
	if s.burstTimer != nil {
		s.burstTimer.Stop()
	}
	// Wake the loops again when the burst ends so they drop back to light.
	s.burstTimer = time.AfterFunc(time.Until(s.burstUntil), func() {
		s.mu.Lock()
		s.notifyLocked()
		s.mu.Unlock()
	})
	s.notifyLocked()
}

func (s *Scheduler) notifyLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *Scheduler) watch() (Profile, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.profileLocked(), s.changed
}

// Skipped is the number of ticks skipped because the cycle before was still running.
func (s *Scheduler) Skipped() uint64 { return s.skipped.Load() }

// Start makes the scheduler ready for jobs. Their loops run until Stop, or
// until ctx is done.
func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctx = ctx
	s.loops = make(map[string]*loopHandle)
}

type loopHandle struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Add starts the loop of j. The scheduler must be started, and job names
// must be unique.
func (s *Scheduler) Add(j Job) error {
	if j.Light <= 0 || j.Detailed <= 0 {
		return fmt.Errorf("job %s has no interval", j.Name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx == nil {
		return errors.New("scheduler not started")
	}
	if _, dup := s.loops[j.Name]; dup {
		return fmt.Errorf("job %s already scheduled", j.Name)
	}
	lctx, cancel := context.WithCancel(s.ctx)
	h := &loopHandle{cancel: cancel, done: make(chan struct{})}
	s.loops[j.Name] = h
	go func() {
		defer close(h.done)
		s.loop(lctx, j)
	}()
	return nil
}

// Remove stops the loop of the named job and waits until its running cycle,
// if any, has returned. It reports whether the job was scheduled.
func (s *Scheduler) Remove(name string) bool {
	s.mu.Lock()
	h, ok := s.loops[name]
	delete(s.loops, name)
	s.mu.Unlock()
	if !ok {
		return false
	}
	h.cancel()
	<-h.done
	return true
}

// Jobs returns the names of the scheduled jobs.
func (s *Scheduler) Jobs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.loops))
	for n := range s.loops {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Stop ends every loop and waits for the running cycles.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	loops := s.loops
	s.loops = make(map[string]*loopHandle)
	if s.burstTimer != nil {
		s.burstTimer.Stop()
	}
	s.mu.Unlock()
	for _, h := range loops {
		h.cancel()
	}
	for _, h := range loops {
		<-h.done
	}
}

// Run schedules jobs and blocks until ctx is done and every running cycle
// has returned.
func (s *Scheduler) Run(ctx context.Context, jobs []Job) {
	s.Start(ctx)
	for _, j := range jobs {
		if err := s.Add(j); err != nil {
			s.log.Error("scheduler: job not scheduled", "job", j.Name, "err", err)
		}
	}
	<-ctx.Done()
	s.Stop()
}

func (s *Scheduler) loop(ctx context.Context, j Job) {
	var (
		running atomic.Bool
		cycles  sync.WaitGroup
	)
	defer cycles.Wait()

	start := func(p Profile, quiet bool) {
		if !running.CompareAndSwap(false, true) {
			if quiet {
				return
			}
			s.skipped.Add(1)
			s.log.Warn("collect still running, cycle skipped", "module", j.Name, "profile", p)
			return
		}
		cycles.Add(1)
		go func() {
			defer cycles.Done()
			defer running.Store(false)
			cctx, cancel := context.WithTimeout(ctx, j.interval(p))
			defer cancel()
			t0 := s.clock.Now()
			err := callSafely(func() error { return j.Run(cctx, p) })
			s.onResult(Result{Job: j.Name, Profile: p, Started: t0, Duration: s.clock.Now().Sub(t0), Err: err})
		}()
	}

	profile, changed := s.watch()
	kicked := s.kickCh()
	start(profile, false) // first sample right away
	ticker := time.NewTicker(j.interval(profile))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			start(profile, false)
		case <-kicked:
			kicked = s.kickCh()
			start(profile, true)
		case <-changed:
			p, ch := s.watch()
			changed = ch
			if p == profile {
				continue
			}
			s.log.Debug("profile changed", "module", j.Name, "from", profile, "to", p)
			profile = p
			ticker.Reset(j.interval(profile))
			if profile == ProfileDetailed {
				start(profile, true) // detailed data matters most right at the switch
			}
		}
	}
}

// callSafely runs f and turns a panic into an error, so one broken module
// cannot take the process down (SPEC §10.6).
func callSafely(f func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return f()
}
