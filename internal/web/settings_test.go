package web

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"fbmon/internal/core"
)

func (e *apiEnv) withSettings() *core.LiveSettings {
	e.t.Helper()
	cfg, err := core.ParseConfig(nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.srv.deps.Settings = &SettingsDeps{Live: cfg.Live}
	return cfg.Live
}

func TestSettingsAPI(t *testing.T) {
	e := newAPIEnv(t)
	e.do("GET", "/api/settings", "", 404, nil)
	live := e.withSettings()
	var saved []core.Settings
	live.OnChange(func(s core.Settings) { saved = append(saved, s) })

	var got settingsAnswer
	e.do("GET", "/api/settings", "", 200, &got)
	if got.Settings != live.Get() || got.DB.SizeBytes == 0 || got.DB.AutoVacuum != "incremental" || got.Docker != "" {
		t.Fatalf("%+v", got)
	}

	next := live.Get()
	next.Incidents.Thresholds.FsyncMs = 0
	next.RawRetentionDays = 3
	body, err := json.Marshal(next)
	if err != nil {
		t.Fatal(err)
	}
	e.do("PUT", "/api/settings", string(body), 200, &got)
	if got.Settings != next || live.Get() != next || len(saved) != 1 {
		t.Errorf("after put: %+v, live %+v, told %d", got.Settings, live.Get(), len(saved))
	}
	e.do("PUT", "/api/settings", `{"incidents":{"burst_minutes":0},"raw_retention_days":3}`, 400, nil)
	e.do("PUT", "/api/settings", `{"nope":1}`, 400, nil)
	if live.Get() != next {
		t.Errorf("a refused put changed the settings: %+v", live.Get())
	}
}

func TestDockerTestWithoutSocket(t *testing.T) {
	e := newAPIEnv(t)
	e.withSettings()
	var got dockerTestAnswer
	e.do("POST", "/api/docker/test", "", 200, &got)
	if got.OK || got.Error == "" {
		t.Errorf("%+v", got)
	}
}

func TestCompactAPI(t *testing.T) {
	e := newAPIEnv(t)
	e.withSettings()
	e.do("POST", "/api/store/compact", "", 202, nil)
	deadline := time.Now().Add(10 * time.Second)
	for {
		var got settingsAnswer
		e.do("GET", "/api/settings", "", 200, &got)
		if got.LastCompact != nil && !got.DB.Compacting {
			if got.LastCompact.Error != "" || got.LastCompact.Result.Before == 0 || got.LastCompact.At == 0 {
				t.Errorf("last compact %+v", got.LastCompact)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(errors.New("compact did not finish"))
		}
		time.Sleep(20 * time.Millisecond)
	}
}
