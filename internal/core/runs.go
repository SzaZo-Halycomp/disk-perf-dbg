package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"

	"fbmon/internal/store"
)

// ErrNoActiveRun is returned when a run is stopped while none is active.
var ErrNoActiveRun = errors.New("no active run")

// ErrInvalidRun is returned for an edit with an empty or too long field.
var ErrInvalidRun = errors.New("invalid run")

// Longest run name and notes, as the Runs page allows.
const (
	MaxRunName  = 200
	MaxRunNotes = 2000
)

// Runs handles runs (SPEC §4.1), the profile switch that goes with them, and
// marks (SPEC §4.2).
type Runs struct {
	store   *store.Store
	sched   *Scheduler
	bus     *Bus
	clock   Clock
	log     *slog.Logger
	keyword atomic.Pointer[string] // a mark whose note contains it is a "hang" mark

	mu sync.Mutex // serializes start/stop
}

func NewRuns(st *store.Store, sched *Scheduler, bus *Bus, clock Clock, log *slog.Logger, markKeyword string) *Runs {
	r := &Runs{store: st, sched: sched, bus: bus, clock: clock, log: log}
	r.SetMarkKeyword(markKeyword)
	return r
}

// SetMarkKeyword changes the "hang" keyword from now on (Settings page).
func (r *Runs) SetMarkKeyword(k string) {
	k = strings.ToLower(k)
	r.keyword.Store(&k)
}

// Update renames a run, changes its notes or its keep flag (SPEC §4.1).
func (r *Runs) Update(ctx context.Context, id int64, c store.RunChange) (store.Run, error) {
	if c.Name != nil {
		n := strings.TrimSpace(*c.Name)
		if n == "" || len(n) > MaxRunName {
			return store.Run{}, fmt.Errorf("%w: the name must be 1..%d characters", ErrInvalidRun, MaxRunName)
		}
		c.Name = &n
	}
	if c.Notes != nil {
		n := strings.TrimSpace(*c.Notes)
		if len(n) > MaxRunNotes {
			return store.Run{}, fmt.Errorf("%w: notes may be at most %d characters", ErrInvalidRun, MaxRunNotes)
		}
		c.Notes = &n
	}
	run, err := r.store.UpdateRun(ctx, id, c)
	if err != nil {
		return run, err
	}
	if c.Keep != nil {
		r.log.Info("run keep flag", "run", run.ID, "keep", run.Keep)
	}
	return run, nil
}

// Resume restores the profile of a run that was active when fbmon stopped.
func (r *Runs) Resume(ctx context.Context) error {
	run, ok, err := r.store.ActiveRun(ctx)
	if err != nil || !ok {
		return err
	}
	p := Profile(run.Profile)
	if !p.Valid() {
		p = ProfileDetailed
	}
	r.log.Info("resuming active run", "run", run.ID, "name", run.Name, "profile", p)
	return r.sched.SetProfile(p)
}

// Start begins a run and switches to its profile. An empty name gets a
// default; an empty profile means detailed.
func (r *Runs) Start(ctx context.Context, name, notes string, p Profile) (store.Run, error) {
	if p == "" {
		p = ProfileDetailed
	}
	if !p.Valid() {
		return store.Run{}, fmt.Errorf("%w: %q", ErrInvalidProfile, p)
	}
	now := r.clock.Now()
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Run " + now.Local().Format("2006-01-02 15:04")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	run, err := r.store.StartRun(ctx, name, strings.TrimSpace(notes), string(p), now.UnixMilli())
	if err != nil {
		return store.Run{}, err
	}
	if err := r.sched.SetProfile(p); err != nil {
		return run, err
	}
	r.bus.Publish(Event{Topic: "run.started", TS: run.StartedAt, Data: map[string]any{"run_id": run.ID}})
	r.log.Info("run started", "run", run.ID, "name", run.Name, "profile", p)
	return run, nil
}

// Stop ends the active run and switches back to the light profile.
func (r *Runs) Stop(ctx context.Context) (store.Run, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	active, ok, err := r.store.ActiveRun(ctx)
	if err != nil {
		return store.Run{}, err
	}
	if !ok {
		return store.Run{}, ErrNoActiveRun
	}
	run, err := r.store.EndRun(ctx, active.ID, NowMs(r.clock))
	if err != nil {
		return store.Run{}, err
	}
	if err := r.sched.SetProfile(ProfileLight); err != nil {
		return run, err
	}
	r.bus.Publish(Event{Topic: "run.stopped", TS: run.EndedAt, Data: map[string]any{"run_id": run.ID}})
	r.log.Info("run stopped", "run", run.ID, "name", run.Name)
	return run, nil
}

// Active returns the active run, if any.
func (r *Runs) Active(ctx context.Context) (store.Run, bool, error) {
	return r.store.ActiveRun(ctx)
}

// MaxMarkNote caps the length of a mark's note.
const MaxMarkNote = 500

// AddMark stores a mark at ts (0 means now) in the active run, if any.
// A note containing the mark keyword ("hang") is published as
// "mark.keyword", which the incident detector (M6) listens to.
func (r *Runs) AddMark(ctx context.Context, note, source string, ts int64) (store.Mark, error) {
	note = strings.TrimSpace(note)
	if len([]rune(note)) > MaxMarkNote {
		return store.Mark{}, fmt.Errorf("note is longer than %d characters", MaxMarkNote)
	}
	if ts == 0 {
		ts = NowMs(r.clock)
	}
	if ts < 0 {
		return store.Mark{}, errors.New("negative timestamp")
	}
	m := store.Mark{TS: ts, Note: note, Source: source}
	if run, ok, err := r.store.ActiveRun(ctx); err != nil {
		return store.Mark{}, err
	} else if ok {
		m.RunID = run.ID
	}
	m, err := r.store.AddMark(ctx, m)
	if err != nil {
		return store.Mark{}, err
	}
	data := map[string]any{"mark_id": m.ID, "note": m.Note}
	r.bus.Publish(Event{Topic: "mark.added", TS: m.TS, Data: data})
	if k := *r.keyword.Load(); k != "" && strings.Contains(strings.ToLower(note), k) {
		r.bus.Publish(Event{Topic: "mark.keyword", TS: m.TS, Data: data})
	}
	return m, nil
}
