package core

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Settings is the part of the config that the Settings page changes while
// fbmon runs (SPEC §9): incident detection and retention.
type Settings struct {
	Incidents           IncidentsConfig `json:"incidents"`
	RawRetentionDays    int             `json:"raw_retention_days"`
	RollupRetentionDays int             `json:"rollup_retention_days"`
}

// ErrInvalidSettings is returned by Set for a value out of range.
var ErrInvalidSettings = errors.New("invalid settings")

// Limits of the values the Settings page accepts.
const (
	maxBurstMinutes  = 24 * 60
	maxRetentionDays = 3650
	maxThresholdMs   = 3_600_000
	maxKeywordLen    = 64
)

// Validate checks the values; a threshold of 0 switches its trigger off.
func (s Settings) Validate() error {
	var errs []error
	if b := s.Incidents.BurstMinutes; b < 1 || b > maxBurstMinutes {
		errs = append(errs, fmt.Errorf("burst_minutes must be 1 to %d", maxBurstMinutes))
	}
	if k := s.Incidents.MarkKeyword; len(k) > maxKeywordLen || strings.TrimSpace(k) != k {
		errs = append(errs, fmt.Errorf("mark_keyword: at most %d characters, no spaces at the ends", maxKeywordLen))
	}
	th := s.Incidents.Thresholds
	for _, t := range []struct {
		name string
		v    int
		max  int
	}{
		{"net_server_response_ms", th.NetServerResponseMs, maxThresholdMs},
		{"probe_commit_ms", th.ProbeCommitMs, maxThresholdMs},
		{"probe_connect_ms", th.ProbeConnectMs, maxThresholdMs},
		{"fsync_ms", th.FsyncMs, maxThresholdMs},
		{"statement_running_s", th.StatementRunningS, maxThresholdMs / 1000},
	} {
		if t.v < 0 || t.v > t.max {
			errs = append(errs, fmt.Errorf("thresholds.%s must be 0 (off) to %d", t.name, t.max))
		}
	}
	if s.RawRetentionDays < 1 || s.RawRetentionDays > maxRetentionDays {
		errs = append(errs, fmt.Errorf("raw_retention_days must be 1 to %d", maxRetentionDays))
	}
	if s.RollupRetentionDays < s.RawRetentionDays || s.RollupRetentionDays > maxRetentionDays {
		errs = append(errs, fmt.Errorf("rollup_retention_days must be raw_retention_days to %d", maxRetentionDays))
	}
	return errors.Join(errs...)
}

// LiveSettings holds the current Settings. Set saves them to the config file
// and tells the parts that use them (detector, runs, retention); modules and
// reports read Get each time.
type LiveSettings struct {
	mu       sync.RWMutex
	cur      Settings
	persist  func(Settings) error
	onChange []func(Settings)
}

// NewLiveSettings starts from the loaded config.
func NewLiveSettings(s Settings) *LiveSettings { return &LiveSettings{cur: s} }

// SetPersist sets the function that saves the settings to the config file.
func (l *LiveSettings) SetPersist(f func(Settings) error) {
	l.mu.Lock()
	l.persist = f
	l.mu.Unlock()
}

// OnChange adds a function called after each successful Set.
func (l *LiveSettings) OnChange(f func(Settings)) {
	l.mu.Lock()
	l.onChange = append(l.onChange, f)
	l.mu.Unlock()
}

// Get returns the current settings.
func (l *LiveSettings) Get() Settings {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.cur
}

// Set checks, saves and applies new settings. Nothing changes when the
// values are invalid or cannot be saved.
func (l *LiveSettings) Set(s Settings) error {
	if err := s.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	l.mu.Lock()
	if l.persist != nil {
		if err := l.persist(s); err != nil {
			l.mu.Unlock()
			return fmt.Errorf("save settings: %w", err)
		}
	}
	l.cur = s
	fns := slices.Clone(l.onChange)
	l.mu.Unlock()
	for _, f := range fns {
		f(s)
	}
	return nil
}

// Settings returns the current live settings, or the loaded ones when the
// config was built without ParseConfig (tests).
func (c *Config) Settings() Settings {
	if c.Live != nil {
		return c.Live.Get()
	}
	return c.loadedSettings()
}

func (c *Config) loadedSettings() Settings {
	return Settings{Incidents: c.Incidents, RawRetentionDays: c.Storage.RawRetentionDays,
		RollupRetentionDays: c.Storage.RollupRetentionDays}
}
