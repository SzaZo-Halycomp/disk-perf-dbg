// Package truenasjobs records TrueNAS background work (SPEC §5.2): the
// middleware's jobs (snapshots, replication, cloud sync, app updates …) and
// each pool's scrub or resilver, from the TrueNAS API with an API key. Rule
// R9 uses them.
package truenasjobs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/store"
)

const callTimeout = 20 * time.Second

// maxJobs is how many of the newest jobs one poll reads.
const maxJobs = 200

// Heavy reports whether a job (by method) puts real load on the pools.
func Heavy(method string) bool {
	m := strings.ToLower(method)
	for _, p := range []string{"pool.scan.", "pool.scrub", "zfs.snapshot", "pool.snapshottask", "replication.",
		"cloudsync.", "cloud_backup.", "rsynctask.", "app.upgrade", "app.update", "app.pull_images", "app.create",
		"docker.update", "update.", "pool.dataset.delete", "pool.import", "pool.expand", "disk.wipe"} {
		if strings.HasPrefix(m, p) {
			return true
		}
	}
	return false
}

// Module is the truenas-jobs module.
type Module struct {
	url, keyEnv string
	insecure    bool
	env         core.ModuleEnv
	dial        func() (api, error) // tests replace it
}

type api interface {
	call(method string, params []any, out any) error
	Close() error
}

// New returns the truenas-jobs module.
func New(cfg *core.Config) *Module {
	mc, _ := cfg.Module("truenas-jobs")
	m := &Module{url: mc.String("url", "https://localhost"), keyEnv: mc.String("api_key_env", "TRUENAS_API_KEY")}
	// the environment variable named by url_env (default TRUENAS_URL) wins
	if v := os.Getenv(mc.String("url_env", "TRUENAS_URL")); v != "" {
		m.url = v
	}
	u, err := url.Parse(m.url)
	local := err == nil && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")
	// TrueNAS serves its own self-signed certificate: verify it unless the
	// API is this machine's, or tls_verify is set to false.
	m.insecure = !mc.Bool("tls_verify", !local)
	m.dial = func() (api, error) { return dial(m.url, m.insecure, os.Getenv(m.keyEnv), callTimeout) }
	return m
}

func (*Module) Name() string  { return "truenas-jobs" }
func (*Module) Group() string { return "storage" }

var eventTables = []store.EventTable{{
	ID: "truenas-jobs", Title: "TrueNAS jobs", Table: "truenas_job", TSCol: "ts_start",
	Columns: []store.EventColumn{
		{Name: "ts_start", Title: "Started", Type: "time"},
		{Name: "ts_end", Title: "Ended", Type: "time"},
		{Name: "job_id", Title: "Job", Type: "text"},
		{Name: "method", Title: "Method", Type: "text"},
		{Name: "description", Title: "Description", Type: "text"},
		{Name: "state", Title: "State", Type: "text"},
		{Name: "progress", Title: "%", Type: "number"},
		{Name: "heavy", Title: "Heavy", Type: "number"},
	},
}}

func (*Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title: "TrueNAS jobs",
		Description: "TrueNAS middleware jobs (snapshots, replication, cloud sync, app updates …) and pool " +
			"scrubs/resilvers from the TrueNAS API (API key in the environment).",
		Metrics: []core.MetricInfo{
			{Name: "truenas.heavy_jobs_running", Description: "running jobs that load the pools (scrub, resilver, snapshot, replication, sync, app update)"},
			{Name: "truenas.scan_running", Description: "label pool, scan=scrub|resilver; 1 while it runs"},
		},
		EventTables:     eventTables,
		DefaultLight:    60 * time.Second,
		DefaultDetailed: 15 * time.Second,
	}
}

func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE truenas_job (ts_start INTEGER NOT NULL, ts_end INTEGER, job_id TEXT NOT NULL, method TEXT,
			description TEXT, state TEXT, progress REAL, heavy INTEGER, run_id INTEGER, incident_id INTEGER)`,
		`CREATE UNIQUE INDEX truenas_job_id ON truenas_job(job_id)`,
		`CREATE INDEX truenas_job_ts ON truenas_job(ts_start)`,
	}
}

func (m *Module) Check(context.Context) core.PrereqResult {
	if os.Getenv(m.keyEnv) == "" {
		return core.Unavailable(fmt.Sprintf("no API key: set %s (TrueNAS → Settings → API Keys)", m.keyEnv))
	}
	c, err := m.dial()
	if err != nil {
		return core.Unavailable(err.Error())
	}
	_ = c.Close()
	return core.Available()
}

func (m *Module) Start(_ context.Context, env core.ModuleEnv) error {
	m.env = env
	return nil
}

func (*Module) Stop(context.Context) error { return nil }

// Job is one TrueNAS job or pool scan as stored.
type Job struct {
	ID, Method, Description, State string
	Start, End                     int64 // epoch ms; End 0 while running
	Progress                       float64
}

func (j Job) running() bool {
	return j.End == 0 && (j.State == "RUNNING" || j.State == "WAITING" || j.State == "SCANNING")
}

type date struct{ ms int64 }

func (d *date) UnmarshalJSON(b []byte) error {
	var v struct {
		Date int64 `json:"$date"`
	}
	if string(b) == "null" {
		return nil
	}
	if err := json.Unmarshal(b, &v); err != nil {
		// some versions send seconds as a plain number
		var n float64
		if json.Unmarshal(b, &n) == nil {
			d.ms = int64(n * 1000)
			return nil
		}
		return err
	}
	d.ms = v.Date
	return nil
}

type apiJob struct {
	ID           int64  `json:"id"`
	Method       string `json:"method"`
	Description  string `json:"description"`
	State        string `json:"state"`
	TimeStarted  date   `json:"time_started"`
	TimeFinished date   `json:"time_finished"`
	Progress     struct {
		Percent     *float64 `json:"percent"`
		Description string   `json:"description"`
	} `json:"progress"`
}

type apiPool struct {
	Name string `json:"name"`
	Scan *struct {
		Function   string   `json:"function"`
		State      string   `json:"state"`
		StartTime  date     `json:"start_time"`
		EndTime    date     `json:"end_time"`
		Percentage *float64 `json:"percentage"`
	} `json:"scan"`
}

// Fetch reads the newest jobs and the pools' scans.
func Fetch(c api) ([]Job, error) {
	var jobs []apiJob
	if err := c.call("core.get_jobs", []any{[]any{}, map[string]any{"order_by": []string{"-id"}, "limit": maxJobs}}, &jobs); err != nil {
		return nil, err
	}
	var out []Job
	for _, j := range jobs {
		if j.Method == "" || j.TimeStarted.ms == 0 {
			continue
		}
		desc := j.Description
		if desc == "" {
			desc = j.Progress.Description
		}
		jb := Job{ID: fmt.Sprint(j.ID), Method: j.Method, Description: desc, State: j.State,
			Start: j.TimeStarted.ms, End: j.TimeFinished.ms}
		if j.Progress.Percent != nil {
			jb.Progress = *j.Progress.Percent
		}
		out = append(out, jb)
	}
	var pools []apiPool
	if err := c.call("pool.query", []any{[]any{}, map[string]any{"select": []string{"name", "scan"}}}, &pools); err != nil {
		return nil, err
	}
	for _, p := range pools {
		s := p.Scan
		if s == nil || s.Function == "" || s.StartTime.ms == 0 {
			continue
		}
		fn := strings.ToLower(s.Function)
		jb := Job{ID: fmt.Sprintf("pool:%s:%s:%d", p.Name, fn, s.StartTime.ms), Method: "pool.scan." + fn,
			Description: fmt.Sprintf("%s of pool %s", fn, p.Name), State: s.State, Start: s.StartTime.ms}
		if s.State != "SCANNING" {
			jb.End = s.EndTime.ms
		}
		if s.Percentage != nil {
			jb.Progress = *s.Percentage
		}
		out = append(out, jb)
	}
	return out, nil
}

func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	c, err := m.dial()
	if err != nil {
		return err
	}
	jobs, err := Fetch(c)
	_ = c.Close()
	if err != nil {
		return err
	}
	ts := m.env.Clock.Now().UnixMilli()
	heavy := 0
	scans := map[string]float64{}
	for _, j := range jobs {
		if j.running() && Heavy(j.Method) {
			heavy++
		}
		if pool, rest, ok := strings.Cut(strings.TrimPrefix(j.ID, "pool:"), ":"); ok && strings.HasPrefix(j.ID, "pool:") {
			fn, _, _ := strings.Cut(rest, ":")
			key := pool + "\x00" + fn
			if j.running() {
				scans[key] = 1
			} else if _, seen := scans[key]; !seen {
				scans[key] = 0
			}
		}
	}
	var runID any
	if id := m.env.Store.ActiveRunID(ctx); id != 0 {
		runID = id
	}
	return m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		if err := b.Point(store.Point{Module: "truenas-jobs", Name: "truenas.heavy_jobs_running", TS: ts, Value: float64(heavy)}); err != nil {
			return err
		}
		for key, v := range scans {
			pool, fn, _ := strings.Cut(key, "\x00")
			if err := b.Point(store.Point{Module: "truenas-jobs", Name: "truenas.scan_running",
				Labels: map[string]string{"pool": pool, "scan": fn}, TS: ts, Value: v}); err != nil {
				return err
			}
		}
		for _, j := range jobs {
			var end any
			if j.End > 0 {
				end = j.End
			}
			if _, err := b.Tx().ExecContext(ctx, `INSERT INTO truenas_job(ts_start, ts_end, job_id, method, description,
				state, progress, heavy, run_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(job_id) DO UPDATE SET ts_end = excluded.ts_end, state = excluded.state,
				progress = excluded.progress, description = excluded.description`,
				j.Start, end, j.ID, j.Method, j.Description, j.State, j.Progress, Heavy(j.Method), runID); err != nil {
				return err
			}
		}
		return nil
	})
}
