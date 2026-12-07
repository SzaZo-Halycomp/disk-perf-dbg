// Package modtest has helpers for module tests: a store, an env and a clock.
package modtest

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/store"
)

// Clock is a settable clock.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

func NewClock(t time.Time) *Clock { return &Clock{t: t} }

func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Advance moves the clock forward by d.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// Env opens a temporary store, applies the module's migrations and returns
// an env for Start.
func Env(t *testing.T, m core.Module, cfg *core.Config, clock core.Clock) core.ModuleEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(ctx, "module/"+m.Name(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	mc, _ := cfg.Module(m.Name())
	return core.ModuleEnv{Store: st, Config: mc, Global: cfg, Clock: clock,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Bus: core.NewBus()}
}

// Config parses yml on top of the defaults.
func Config(t *testing.T, yml string) *core.Config {
	t.Helper()
	cfg, err := core.ParseConfig([]byte(yml))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// Latest returns the newest value of each series of metric name, keyed by
// its labels' JSON ("{}" for none).
func Latest(t *testing.T, st *store.Store, name string) map[string]float64 {
	t.Helper()
	rows, err := st.DB().Query(`SELECT m.labels, p.value FROM point p JOIN metric m ON m.id = p.metric_id
		WHERE m.name = ? ORDER BY p.ts`, name)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]float64{}
	for rows.Next() {
		var l string
		var v float64
		if err := rows.Scan(&l, &v); err != nil {
			t.Fatal(err)
		}
		out[l] = v
	}
	return out
}

// WriteFile writes data to dir/name, creating folders.
func WriteFile(t *testing.T, dir, name, data string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// CopyDir copies the files of src (recursively) into dst.
func CopyDir(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		WriteFile(t, dst, rel, string(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Near reports whether got is within tol of want.
func Near(got, want, tol float64) bool { return got >= want-tol && got <= want+tol }

// LiveFirebird returns a config with a firebird section for the dev server
// named by FBMON_TEST_FB_HOST (database FBMON_TEST_FB_DB, password from
// FB_PASSWORD) plus extra yml, or skips the test when it is not set.
func LiveFirebird(t *testing.T, extra string) *core.Config {
	t.Helper()
	host := os.Getenv("FBMON_TEST_FB_HOST")
	if host == "" {
		t.Skip("no live Firebird: set FBMON_TEST_FB_HOST (and FB_PASSWORD, FBMON_TEST_FB_DB)")
	}
	db := os.Getenv("FBMON_TEST_FB_DB")
	if db == "" {
		db = "/var/lib/firebird/data/test.fdb"
	}
	return Config(t, "firebird:\n  host: "+host+"\n  database: "+db+"\n"+extra)
}
