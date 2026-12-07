package core

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type resultLog struct {
	mu  sync.Mutex
	res []Result
}

func (l *resultLog) add(r Result) { l.mu.Lock(); l.res = append(l.res, r); l.mu.Unlock() }
func (l *resultLog) all() []Result {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Result(nil), l.res...)
}

func runFor(t *testing.T, s *Scheduler, jobs []Job, d time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	s.Run(ctx, jobs)
}

func TestSchedulerRunsOnInterval(t *testing.T) {
	var n atomic.Int32
	var log resultLog
	s := NewScheduler(quietLog(), SystemClock, log.add)
	runFor(t, s, []Job{{
		Name: "a", Light: 20 * time.Millisecond, Detailed: 5 * time.Millisecond,
		Run: func(context.Context, Profile) error { n.Add(1); return nil },
	}}, 110*time.Millisecond)
	// First run at once, then every 20 ms: about 6.
	if got := n.Load(); got < 4 || got > 7 {
		t.Errorf("ran %d times, want about 6", got)
	}
	for _, r := range log.all() {
		if r.Profile != ProfileLight || r.Err != nil {
			t.Errorf("unexpected result %+v", r)
		}
	}
}

func TestSchedulerSkipsWhileRunning(t *testing.T) {
	var n atomic.Int32
	s := NewScheduler(quietLog(), SystemClock, nil)
	runFor(t, s, []Job{{
		Name: "slow", Light: 10 * time.Millisecond, Detailed: 10 * time.Millisecond,
		Run: func(ctx context.Context, _ Profile) error {
			n.Add(1)
			time.Sleep(35 * time.Millisecond) // ignores its budget on purpose
			return nil
		},
	}}, 100*time.Millisecond)
	if got := n.Load(); got > 4 {
		t.Errorf("slow job started %d times; overlapping cycles were not skipped", got)
	}
	if s.Skipped() == 0 {
		t.Error("no skipped cycles counted")
	}
}

func TestSchedulerBudgetAndPanic(t *testing.T) {
	var log resultLog
	s := NewScheduler(quietLog(), SystemClock, log.add)
	runFor(t, s, []Job{
		{Name: "budget", Light: 15 * time.Millisecond, Detailed: 15 * time.Millisecond,
			Run: func(ctx context.Context, _ Profile) error { <-ctx.Done(); return ctx.Err() }},
		{Name: "panics", Light: 15 * time.Millisecond, Detailed: 15 * time.Millisecond,
			Run: func(context.Context, Profile) error { panic("boom") }},
	}, 50*time.Millisecond)

	var budget, panics bool
	for _, r := range log.all() {
		switch r.Job {
		case "budget":
			budget = budget || errors.Is(r.Err, context.DeadlineExceeded)
		case "panics":
			panics = panics || (r.Err != nil && r.Err.Error() == "panic: boom")
		}
	}
	if !budget {
		t.Error("cycle context did not expire after its interval")
	}
	if !panics {
		t.Error("panic was not turned into an error")
	}
}

func TestSchedulerProfileSwitch(t *testing.T) {
	var light, detailed atomic.Int32
	s := NewScheduler(quietLog(), SystemClock, nil)
	job := Job{
		Name: "p", Light: time.Hour, Detailed: 10 * time.Millisecond,
		Run: func(_ context.Context, p Profile) error {
			if p == ProfileDetailed {
				detailed.Add(1)
			} else {
				light.Add(1)
			}
			return nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx, []Job{job}); close(done) }()

	time.Sleep(20 * time.Millisecond)
	if err := s.SetProfile(ProfileDetailed); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	_ = s.SetProfile(ProfileLight)
	before := detailed.Load()
	time.Sleep(40 * time.Millisecond)
	cancel()
	<-done

	if light.Load() != 1 {
		t.Errorf("light ran %d times, want 1 (the first sample)", light.Load())
	}
	if before < 4 {
		t.Errorf("detailed ran %d times in 60 ms at 10 ms, want at least 4", before)
	}
	if after := detailed.Load(); after-before > 1 {
		t.Errorf("detailed kept running after switching back to light (%d more)", after-before)
	}
	if s.SetProfile("turbo") == nil {
		t.Error("unknown profile accepted")
	}
}

func TestSchedulerBurstEnds(t *testing.T) {
	s := NewScheduler(quietLog(), SystemClock, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx, nil)

	s.Burst(30 * time.Millisecond)
	if s.Profile() != ProfileDetailed {
		t.Fatal("burst did not switch to detailed")
	}
	time.Sleep(50 * time.Millisecond)
	if s.Profile() != ProfileLight {
		t.Error("still detailed after the burst ended")
	}
}

func TestSchedulerKick(t *testing.T) {
	var n atomic.Int32
	s := NewScheduler(quietLog(), SystemClock, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	s.Start(ctx)
	if err := s.Add(Job{Name: "a", Light: time.Hour, Detailed: time.Hour,
		Run: func(context.Context, Profile) error { n.Add(1); return nil }}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond) // the first cycle
	s.Kick()
	time.Sleep(30 * time.Millisecond)
	s.Kick()
	time.Sleep(30 * time.Millisecond)
	s.Stop()
	if got := n.Load(); got != 3 {
		t.Errorf("ran %d times, want 3 (first + 2 kicks)", got)
	}
	if s.Skipped() != 0 {
		t.Error("kick counted as skipped")
	}
}
