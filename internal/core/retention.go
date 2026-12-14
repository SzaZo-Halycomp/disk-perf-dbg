package core

import (
	"context"
	"log/slog"
	"math"
	"sync"
	"time"

	"fbmon/internal/store"
)

// Retention keeps the database small (SPEC §4.4): every hour it rolls the raw
// points up into 1-minute rows; every night at NightlyHour it also deletes
// what is past its retention and gives the space back.
//
// Kept: rows inside a run marked keep, forever; raw rows within
// IncidentPad of an incident, as long as the rollups. Incidents, marks, runs
// and reports themselves are never deleted.
type Retention struct {
	store  *store.Store
	tables func() []store.EventTable // module tables (Manager.RetainedTables)
	mu     sync.Mutex
	cfg    StorageConfig
	loc    *time.Location
	clock  Clock
	log    *slog.Logger
}

const (
	// NightlyHour is the local hour of the nightly cleanup.
	NightlyHour = 3
	// IncidentPad is the range around an incident kept at full detail, the
	// range its detail page shows.
	IncidentPad = 2 * time.Minute
	// rollupLag leaves the last minutes alone: their points may still come.
	rollupLag = 5 * time.Minute
)

// NewRetention makes the job; loc is server.timezone (nil: the local zone).
func NewRetention(st *store.Store, tables func() []store.EventTable, cfg StorageConfig,
	loc *time.Location, clock Clock, log *slog.Logger) *Retention {
	if loc == nil {
		loc = time.Local
	}
	return &Retention{store: st, tables: tables, cfg: cfg, loc: loc, clock: clock, log: log}
}

// SetDays changes the retention from the next cleanup on (Settings page).
func (r *Retention) SetDays(raw, rollup int) {
	r.mu.Lock()
	r.cfg.RawRetentionDays, r.cfg.RollupRetentionDays = raw, rollup
	r.mu.Unlock()
}

// Run rolls up once an hour and cleans up once a night until ctx ends. It
// also cleans up at start, so a machine that is off at night still does it.
func (r *Retention) Run(ctx context.Context) {
	r.Cleanup(ctx)
	night := r.nextNight(r.clock.Now())
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if now := r.clock.Now(); !now.Before(night) {
			r.Cleanup(ctx)
			night = r.nextNight(now)
		} else {
			r.rollup(ctx)
		}
	}
}

// nextNight is the next NightlyHour:00 after now.
func (r *Retention) nextNight(now time.Time) time.Time {
	l := now.In(r.loc)
	n := time.Date(l.Year(), l.Month(), l.Day(), NightlyHour, 0, 0, 0, r.loc)
	if !n.After(l) {
		n = time.Date(l.Year(), l.Month(), l.Day()+1, NightlyHour, 0, 0, 0, r.loc)
	}
	return n
}

func (r *Retention) rollup(ctx context.Context) {
	upTo := r.clock.Now().Add(-rollupLag).UnixMilli()
	if _, err := r.store.Rollup(ctx, upTo); err != nil && ctx.Err() == nil {
		r.log.Warn("rollup failed", "err", err)
	}
}

// Cleanup rolls up, deletes what is past its retention, then optimizes and
// vacuums. Errors are logged; the next night tries again.
func (r *Retention) Cleanup(ctx context.Context) {
	start := r.clock.Now()
	now := start.UnixMilli()
	day := int64(24 * time.Hour / time.Millisecond)
	r.mu.Lock()
	cfg := r.cfg
	r.mu.Unlock()
	rawCut := now - int64(cfg.RawRetentionDays)*day
	longCut := now - int64(cfg.RollupRetentionDays)*day

	rolled, err := r.store.Rollup(ctx, start.Add(-rollupLag).UnixMilli())
	if err != nil {
		// Never delete raw points that are not rolled up yet.
		if ctx.Err() == nil {
			r.log.Warn("cleanup: rollup failed, nothing deleted", "err", err)
		}
		return
	}
	runs, err := r.store.KeptRuns(ctx)
	if err != nil {
		r.log.Warn("cleanup: cannot read kept runs, nothing deleted", "err", err)
		return
	}
	incidents, err := r.store.IncidentWindows(ctx, IncidentPad.Milliseconds())
	if err != nil {
		r.log.Warn("cleanup: cannot read incidents, nothing deleted", "err", err)
		return
	}
	rawKeep := append(append([]store.Interval(nil), runs...), incidents...)

	type job struct {
		table, col string
		cut        int64
		keep       []store.Interval
	}
	jobs := []job{
		{"point", "ts", rawCut, rawKeep},
		{"point_1m", "ts", longCut, nil},
	}
	for _, t := range r.tables() {
		switch t.Retention {
		case store.RetainRaw:
			jobs = append(jobs, job{t.Table, t.TSCol, rawCut, rawKeep})
		case store.RetainLong:
			jobs = append(jobs, job{t.Table, t.TSCol, longCut, runs})
		}
	}
	var deleted int64
	failed := false
	for _, j := range jobs {
		n, err := r.store.DeleteOlder(ctx, j.table, j.col, j.cut, j.keep)
		deleted += n
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			r.log.Warn("cleanup: delete failed", "table", j.table, "err", err)
			failed = true
			continue
		}
		if j.table == "point" {
			if err := r.store.SetRawCutoff(ctx, rawCut); err != nil {
				r.log.Warn("cleanup", "err", err)
			}
		}
	}
	freeMB, err := r.store.Maintain(ctx)
	if err != nil && ctx.Err() == nil {
		r.log.Warn("cleanup: maintenance failed", "err", err)
		failed = true
	}
	r.log.Info("cleanup done", "rollup_rows", rolled, "deleted_rows", deleted,
		"free_mb", math.Round(freeMB*10)/10, "failed", failed, "took", r.clock.Now().Sub(start).Round(time.Millisecond).String())
}
