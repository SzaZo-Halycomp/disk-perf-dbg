package demo

import (
	"context"
	"io"
	"log/slog"
	"math"
	"path/filepath"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/store"
)

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

func TestValues(t *testing.T) {
	s0, s90, saw := Values(time.UnixMilli(0))
	if math.Abs(s0-50) > 1e-9 || math.Abs(s90-90) > 1e-9 || saw != 0 {
		t.Errorf("at 0: %v %v %v", s0, s90, saw)
	}
	_, _, saw = Values(time.UnixMilli(30_000))
	if math.Abs(saw-50) > 1e-9 {
		t.Errorf("saw at 30 s = %v, want 50", saw)
	}
}

func TestCollectWritesPoints(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := New()
	env := core.ModuleEnv{Store: st, Clock: fixedClock{time.UnixMilli(75_000)},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, core.ProfileLight); err != nil {
		t.Fatal(err)
	}
	set, err := st.QueryMetrics(ctx, []string{"demo.sine", "demo.saw"}, 0, 100_000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Series) != 3 || len(set.TS) != 1 || set.TS[0] != 75_000 {
		t.Fatalf("got %d series, ts %v", len(set.Series), set.TS)
	}
}
