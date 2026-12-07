package core

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"fbmon/internal/store"
)

// Profile selects which polling interval a module uses (SPEC §3.2).
type Profile string

const (
	ProfileLight    Profile = "light"
	ProfileDetailed Profile = "detailed"
)

// ErrInvalidProfile is returned for a profile name other than light or detailed.
var ErrInvalidProfile = errors.New("invalid profile")

// Valid reports whether p is a known profile.
func (p Profile) Valid() bool { return p == ProfileLight || p == ProfileDetailed }

// Module is one data source (SPEC §3.1). A module must never panic or exit
// the process: when it cannot work, Check says why and the app goes on.
type Module interface {
	Name() string         // "fb-mon"
	Group() string        // "firebird"
	Describe() ModuleInfo // title, description, metrics, event tables
	Migrations() []string // CREATE TABLE ... for its own tables, applied in order
	Check(ctx context.Context) PrereqResult
	Start(ctx context.Context, env ModuleEnv) error // may be called again after Stop
	Stop(ctx context.Context) error
	Collect(ctx context.Context, profile Profile) error // polling modules only
	Rules() []Rule
	ReportSection(ctx context.Context, rng TimeRange) (Section, error)
}

// ModuleInfo describes a module for the UI and the report.
type ModuleInfo struct {
	Title       string             `json:"title"`
	Description string             `json:"description"`
	Metrics     []MetricInfo       `json:"metrics,omitempty"`
	EventTables []store.EventTable `json:"event_tables,omitempty"`

	// Streaming modules run their own goroutine from Start and are never
	// passed to the scheduler; Collect is not called.
	Streaming bool `json:"streaming"`

	// Intervals used when the configuration does not set them.
	DefaultLight    time.Duration `json:"-"`
	DefaultDetailed time.Duration `json:"-"`
}

type MetricInfo struct {
	Name        string `json:"name"` // "disk.f_await_ms"
	Unit        string `json:"unit,omitempty"`
	Description string `json:"description,omitempty"`
}

// PrereqResult is what Check found: available, or unavailable with a reason
// the UI shows as "not available: <reason>".
type PrereqResult struct {
	Available bool
	Reason    string
}

// Available and Unavailable build a PrereqResult.
func Available() PrereqResult                { return PrereqResult{Available: true} }
func Unavailable(reason string) PrereqResult { return PrereqResult{Reason: reason} }

// ModuleEnv is what a module gets in Start.
type ModuleEnv struct {
	Store  *store.Store
	Config ModuleConfig // this module's own entry
	Global *Config
	Clock  Clock
	Logger *slog.Logger
	Bus    *Bus
	// Profile returns the current profile; streaming modules poll it to
	// follow profile switches. Nil in tests that do not need it.
	Profile func() Profile
}

// CurrentProfile returns env.Profile(), or ProfileLight when it is not set.
func (e ModuleEnv) CurrentProfile() Profile {
	if e.Profile == nil {
		return ProfileLight
	}
	return e.Profile()
}

// TimeRange is a closed range of UTC epoch milliseconds.
type TimeRange struct {
	From int64
	To   int64
}

// Rule is a report verdict rule. The report engine (M7) fills in the rest of
// the interface; M0 only needs the identity.
type Rule interface {
	ID() string // "R1"
}

// Section is a module's part of a report. Filled in with the report engine (M7).
type Section struct {
	Title    string
	Markdown string
}

// Clock is the time source. Tests swap it; production uses SystemClock.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// SystemClock is the real wall clock.
var SystemClock Clock = systemClock{}

// NowMs returns c.Now() as UTC epoch milliseconds, the only time format
// fbmon stores.
func NowMs(c Clock) int64 { return c.Now().UnixMilli() }
