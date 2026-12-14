package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validSettings() Settings {
	return Settings{
		Incidents: IncidentsConfig{BurstMinutes: 10, MarkKeyword: "hang", Thresholds: Thresholds{
			NetServerResponseMs: 3000, ProbeCommitMs: 2000, ProbeConnectMs: 2000, FsyncMs: 500, StatementRunningS: 10}},
		RawRetentionDays: 14, RollupRetentionDays: 365,
	}
}

func TestSettingsValidate(t *testing.T) {
	if err := validSettings().Validate(); err != nil {
		t.Fatalf("valid: %v", err)
	}
	off := validSettings()
	off.Incidents.Thresholds = Thresholds{}
	off.Incidents.MarkKeyword = ""
	if err := off.Validate(); err != nil {
		t.Errorf("all thresholds off and no keyword: %v", err)
	}
	for name, change := range map[string]func(*Settings){
		"burst 0":            func(s *Settings) { s.Incidents.BurstMinutes = 0 },
		"burst too long":     func(s *Settings) { s.Incidents.BurstMinutes = maxBurstMinutes + 1 },
		"keyword spaces":     func(s *Settings) { s.Incidents.MarkKeyword = " hang" },
		"keyword long":       func(s *Settings) { s.Incidents.MarkKeyword = strings.Repeat("x", maxKeywordLen+1) },
		"negative threshold": func(s *Settings) { s.Incidents.Thresholds.FsyncMs = -1 },
		"statement too long": func(s *Settings) { s.Incidents.Thresholds.StatementRunningS = 3601 },
		"raw 0":              func(s *Settings) { s.RawRetentionDays = 0 },
		"rollup below raw":   func(s *Settings) { s.RollupRetentionDays = 7 },
		"rollup too long":    func(s *Settings) { s.RollupRetentionDays = maxRetentionDays + 1 },
	} {
		s := validSettings()
		change(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestLiveSettingsSet(t *testing.T) {
	l := NewLiveSettings(validSettings())
	var saved, told []Settings
	fail := false
	l.SetPersist(func(s Settings) error {
		if fail {
			return errors.New("disk full")
		}
		saved = append(saved, s)
		return nil
	})
	l.OnChange(func(s Settings) { told = append(told, s) })

	next := validSettings()
	next.Incidents.Thresholds.FsyncMs = 0
	next.RawRetentionDays = 7
	if err := l.Set(next); err != nil {
		t.Fatal(err)
	}
	if l.Get() != next || len(saved) != 1 || len(told) != 1 || told[0] != next {
		t.Fatalf("after set: %+v saved %d told %d", l.Get(), len(saved), len(told))
	}

	bad := next
	bad.Incidents.BurstMinutes = 0
	if err := l.Set(bad); !errors.Is(err, ErrInvalidSettings) {
		t.Errorf("invalid: %v", err)
	}
	fail = true
	other := next
	other.RawRetentionDays = 30
	if err := l.Set(other); err == nil || errors.Is(err, ErrInvalidSettings) {
		t.Errorf("save error: %v", err)
	}
	if l.Get() != next || len(saved) != 1 || len(told) != 1 {
		t.Errorf("a failed set changed something: %+v saved %d told %d", l.Get(), len(saved), len(told))
	}
}

func TestSettingsInFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fbmon.yaml")
	src := "# mine\nserver:\n  listen: \"0.0.0.0:8080\"\nincidents:\n  burst_minutes: 10 # minutes\n  mark_keyword: hang\n"
	if err := os.WriteFile(path, []byte(src), 0o640); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Settings() != cfg.loadedSettings() {
		t.Fatalf("live %+v, loaded %+v", cfg.Settings(), cfg.loadedSettings())
	}
	cfg.Live.SetPersist(func(s Settings) error { return SetSettingsInFile(path, s) })
	next := cfg.Settings()
	next.Incidents.BurstMinutes = 20
	next.Incidents.MarkKeyword = "stuck: hang"
	next.Incidents.Thresholds.FsyncMs = 0
	next.Incidents.Thresholds.StatementRunningS = 30
	next.RawRetentionDays = 7
	next.RollupRetentionDays = 90
	if err := cfg.Live.Set(next); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	for _, want := range []string{"# mine", "# minutes", `listen: "0.0.0.0:8080"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("%q lost:\n%s", want, data)
		}
	}
	again, err := ParseConfig(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Settings(); got != next {
		t.Errorf("reloaded %+v, want %+v\n%s", got, next, data)
	}
	if again.Server.Listen != "0.0.0.0:8080" {
		t.Errorf("listen %q", again.Server.Listen)
	}
}
