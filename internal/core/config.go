package core

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// defaultConfigYAML holds the defaults from SPEC §8, without the firebird
// section: Firebird counts as configured only when the user's file has one.
//
//go:embed defaults.yaml
var defaultConfigYAML []byte

// Config is the whole of /config/fbmon.yaml (SPEC §8).
type Config struct {
	Server    ServerConfig            `yaml:"server"`
	Storage   StorageConfig           `yaml:"storage"`
	Report    ReportConfig            `yaml:"report"`
	Incidents IncidentsConfig         `yaml:"incidents"`
	Docker    DockerConfig            `yaml:"docker"`
	Host      HostConfig              `yaml:"host"`
	Disks     DisksConfig             `yaml:"disks"`
	Modules   map[string]ModuleConfig `yaml:"modules"`
	Firebird  *FirebirdConfig         `yaml:"firebird,omitempty"`

	// Watch is the live disk watch list, from Disks.Watch (ADR 005).
	Watch *DiskWatch `yaml:"-"`
	// Targets is the live ping target list, from modules.ping.targets (ADR 007).
	Targets *NetTargets `yaml:"-"`
	// Live is what the Settings page changes: thresholds and retention.
	Live *LiveSettings `yaml:"-"`
}

type ServerConfig struct {
	Listen   string `yaml:"listen"`
	Timezone string `yaml:"timezone"`
	LogLevel string `yaml:"log_level"`
}

type StorageConfig struct {
	Path                string `yaml:"path"`
	RawRetentionDays    int    `yaml:"raw_retention_days"`
	RollupRetentionDays int    `yaml:"rollup_retention_days"`
}

// SQL detail levels for reports (SPEC §7.4). Only SQLDetailNone exists in v1;
// the others stay in the enum so they can be added later.
const (
	SQLDetailNone       = "none"
	SQLDetailNormalized = "normalized"
	SQLDetailFull       = "full"
)

type ReportConfig struct {
	SQLDetail        string `yaml:"sql_detail"`
	AnonymizeClients bool   `yaml:"anonymize_clients"`
}

type IncidentsConfig struct {
	BurstMinutes int        `yaml:"burst_minutes" json:"burst_minutes"`
	MarkKeyword  string     `yaml:"mark_keyword" json:"mark_keyword"`
	Thresholds   Thresholds `yaml:"thresholds" json:"thresholds"`
}

type Thresholds struct {
	NetServerResponseMs int `yaml:"net_server_response_ms" json:"net_server_response_ms"`
	ProbeCommitMs       int `yaml:"probe_commit_ms" json:"probe_commit_ms"`
	ProbeConnectMs      int `yaml:"probe_connect_ms" json:"probe_connect_ms"`
	FsyncMs             int `yaml:"fsync_ms" json:"fsync_ms"`
	StatementRunningS   int `yaml:"statement_running_s" json:"statement_running_s"`
}

type DockerConfig struct {
	Socket string `yaml:"socket"`
}

type HostConfig struct {
	Proc string `yaml:"proc"`
	Sys  string `yaml:"sys"`
}

// ModuleConfig is one entry under "modules:". Light and Detailed are the
// polling intervals of the two profiles; module-specific keys land in Extra.
type ModuleConfig struct {
	Enabled  *bool          `yaml:"enabled,omitempty"`
	Light    time.Duration  `yaml:"light,omitempty"`
	Detailed time.Duration  `yaml:"detailed,omitempty"`
	Extra    map[string]any `yaml:",inline"`
}

// IsEnabled reports whether the module is switched on. A module with no
// "enabled" key is on.
func (m ModuleConfig) IsEnabled() bool { return m.Enabled == nil || *m.Enabled }

type FirebirdConfig struct {
	Container   string `yaml:"container"`
	Host        string `yaml:"host"`
	Port        int    `yaml:"port"`
	Database    string `yaml:"database"`
	User        string `yaml:"user"`
	PasswordEnv string `yaml:"password_env"`
	Bin         string `yaml:"bin"`
	Role        string `yaml:"role,omitempty"`
	WireCrypt   string `yaml:"wire_crypt,omitempty"`  // enabled (default) | disabled | required
	AuthPlugin  string `yaml:"auth_plugin,omitempty"` // Srp256 (default) | Srp | Legacy_Auth

	// Password is read from the environment variable named by PasswordEnv.
	// It is never written to YAML or logs.
	Password string `yaml:"-"`
}

// String returns the module-specific key as a string, or def when it is
// missing or not a string.
func (m ModuleConfig) String(key, def string) string {
	if v, ok := m.Extra[key].(string); ok {
		return v
	}
	return def
}

// Int returns the module-specific key as an int, or def when it is missing
// or not a whole number.
func (m ModuleConfig) Int(key string, def int) int {
	switch v := m.Extra[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		if v == float64(int(v)) {
			return int(v)
		}
	}
	return def
}

// Ports returns the module-specific key as a list of TCP ports, def when it
// is missing, and an error when it is not a non-empty list of ports.
func (m ModuleConfig) Ports(key string, def []uint16) ([]uint16, error) {
	v, ok := m.Extra[key]
	if !ok || v == nil {
		return def, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: want a list of port numbers", key)
	}
	out := make([]uint16, 0, len(list))
	for _, x := range list {
		n, ok := x.(int)
		if !ok || n < 1 || n > 65535 {
			return nil, fmt.Errorf("%s: %v is not a port number", key, x)
		}
		out = append(out, uint16(n))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: empty list", key)
	}
	return out, nil
}

// Strings returns the module-specific key as a list of strings (nil when
// missing; non-string items are skipped).
func (m ModuleConfig) Strings(key string) []string {
	list, _ := m.Extra[key].([]any)
	var out []string
	for _, x := range list {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Bool returns the module-specific key as a bool, or def.
func (m ModuleConfig) Bool(key string, def bool) bool {
	if v, ok := m.Extra[key].(bool); ok {
		return v
	}
	return def
}

// Module returns the configuration of the named module and whether the
// configuration mentions it.
func (c *Config) Module(name string) (ModuleConfig, bool) {
	m, ok := c.Modules[name]
	return m, ok
}

// DefaultConfig returns the built-in defaults (SPEC §8).
func DefaultConfig() (*Config, error) {
	var c Config
	if err := yaml.Unmarshal(defaultConfigYAML, &c); err != nil {
		return nil, fmt.Errorf("built-in defaults: %w", err)
	}
	return &c, nil
}

// LoadConfig reads the YAML file at path on top of the defaults, applies
// environment overrides, resolves secrets and validates the result.
// A missing file is not an error: the defaults are used and found is false.
func LoadConfig(path string) (cfg *Config, found bool, err error) {
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		data, found = nil, false
	case err != nil:
		return nil, false, fmt.Errorf("read config: %w", err)
	default:
		found = true
	}
	cfg, err = ParseConfig(data)
	if err != nil {
		return nil, found, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, found, nil
}

// ParseConfig merges YAML data onto the defaults, applies environment
// overrides and secrets, and validates.
func ParseConfig(data []byte) (*Config, error) {
	cfg, err := DefaultConfig()
	if err != nil {
		return nil, err
	}
	defaults := cfg.Modules
	cfg.Modules = nil
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	cfg.Modules = mergeModules(defaults, cfg.Modules)
	if cfg.Firebird != nil {
		cfg.Firebird.applyDefaults()
	}
	cfg.applyEnv()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg.Watch = NewDiskWatch(cfg.Disks.Watch)
	ping := cfg.Modules["ping"]
	targets, err := ParseNetTargets(ping.Extra["targets"])
	if err != nil {
		return nil, fmt.Errorf("modules.ping: %w", err)
	}
	cfg.Targets = NewNetTargets(targets)
	cfg.Live = NewLiveSettings(cfg.loadedSettings())
	return cfg, nil
}

// mergeModules lays each user module entry over its default key by key, so
// a short entry such as `fsync-probe: { dir: /probe }` keeps the default
// intervals.
func mergeModules(defaults, user map[string]ModuleConfig) map[string]ModuleConfig {
	out := make(map[string]ModuleConfig, len(defaults)+len(user))
	for name, d := range defaults {
		out[name] = d
	}
	for name, u := range user {
		m := out[name]
		if u.Enabled != nil {
			m.Enabled = u.Enabled
		}
		if u.Light != 0 {
			m.Light = u.Light
		}
		if u.Detailed != 0 {
			m.Detailed = u.Detailed
		}
		if len(u.Extra) > 0 {
			extra := make(map[string]any, len(m.Extra)+len(u.Extra))
			for k, v := range m.Extra {
				extra[k] = v
			}
			for k, v := range u.Extra {
				extra[k] = v
			}
			m.Extra = extra
		}
		out[name] = m
	}
	return out
}

func (f *FirebirdConfig) applyDefaults() {
	if f.Port == 0 {
		f.Port = 3050
	}
	if f.User == "" {
		f.User = "SYSDBA"
	}
	if f.PasswordEnv == "" {
		f.PasswordEnv = "FB_PASSWORD"
	}
	if f.Bin == "" {
		f.Bin = "/opt/firebird/bin"
	}
	if f.WireCrypt == "" {
		f.WireCrypt = "enabled"
	}
	if f.AuthPlugin == "" {
		f.AuthPlugin = "Srp256"
	}
}

// Environment overrides. Secrets never live in the YAML: only the name of
// the variable that holds them does.
const (
	EnvConfig   = "FBMON_CONFIG"
	EnvListen   = "FBMON_LISTEN"
	EnvDBPath   = "FBMON_DB_PATH"
	EnvLogLevel = "FBMON_LOG_LEVEL"
)

func (c *Config) applyEnv() {
	if v := os.Getenv(EnvListen); v != "" {
		c.Server.Listen = v
	}
	if v := os.Getenv(EnvDBPath); v != "" {
		c.Storage.Path = v
	}
	if v := os.Getenv(EnvLogLevel); v != "" {
		c.Server.LogLevel = v
	}
	if c.Firebird != nil {
		c.Firebird.Password = os.Getenv(c.Firebird.PasswordEnv)
	}
}

// Validate checks values that would otherwise fail later at runtime.
func (c *Config) Validate() error {
	var errs []error
	if c.Server.Listen == "" {
		errs = append(errs, errors.New("server.listen is empty"))
	}
	if c.Server.Timezone != "" {
		if _, err := time.LoadLocation(c.Server.Timezone); err != nil {
			errs = append(errs, fmt.Errorf("server.timezone: %w", err))
		}
	}
	switch c.Server.LogLevel {
	case "", "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("server.log_level %q: want debug, info, warn or error", c.Server.LogLevel))
	}
	if c.Storage.Path == "" {
		errs = append(errs, errors.New("storage.path is empty"))
	}
	if c.Storage.RawRetentionDays < 1 {
		errs = append(errs, errors.New("storage.raw_retention_days must be at least 1"))
	}
	if c.Storage.RollupRetentionDays < c.Storage.RawRetentionDays {
		errs = append(errs, errors.New("storage.rollup_retention_days must not be shorter than raw_retention_days"))
	}
	switch c.Report.SQLDetail {
	case SQLDetailNone:
	case SQLDetailNormalized, SQLDetailFull:
		errs = append(errs, fmt.Errorf("report.sql_detail %q is not supported yet: use %q", c.Report.SQLDetail, SQLDetailNone))
	default:
		errs = append(errs, fmt.Errorf("report.sql_detail %q: want %q", c.Report.SQLDetail, SQLDetailNone))
	}
	for name, m := range c.Modules {
		if m.Light < 0 || m.Detailed < 0 {
			errs = append(errs, fmt.Errorf("modules.%s: intervals must not be negative", name))
		}
		if (m.Light == 0) != (m.Detailed == 0) {
			errs = append(errs, fmt.Errorf("modules.%s: set both light and detailed, or neither", name))
		}
	}
	if fb := c.Firebird; fb != nil {
		if fb.Port < 1 || fb.Port > 65535 {
			errs = append(errs, fmt.Errorf("firebird.port %d is out of range", fb.Port))
		}
		switch strings.ToLower(fb.WireCrypt) {
		case "enabled", "disabled", "required", "true", "false":
		default:
			errs = append(errs, fmt.Errorf("firebird.wire_crypt %q: want enabled, disabled or required", fb.WireCrypt))
		}
		switch fb.AuthPlugin {
		case "Srp256", "Srp", "Legacy_Auth":
		default:
			errs = append(errs, fmt.Errorf("firebird.auth_plugin %q: want Srp256, Srp or Legacy_Auth", fb.AuthPlugin))
		}
	}
	return errors.Join(errs...)
}
