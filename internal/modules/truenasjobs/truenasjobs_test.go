package truenasjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"fbmon/internal/modules/modtest"

	"golang.org/x/net/websocket"
)

// fakeTrueNAS answers auth.login_with_api_key, core.get_jobs and
// pool.query over the JSON-RPC 2.0 API, or only over the legacy protocol.
type fakeTrueNAS struct {
	mu     sync.Mutex
	jobs   string
	byID   string // answer to a lookup by id (core.get_jobs with a filter)
	pools  string
	key    string
	logins []string
}

func (f *fakeTrueNAS) handler(legacy bool) websocket.Handler {
	return func(ws *websocket.Conn) {
		if legacy {
			var hello map[string]any
			if websocket.JSON.Receive(ws, &hello) != nil || hello["msg"] != "connect" {
				return
			}
			_ = websocket.JSON.Send(ws, map[string]any{"msg": "connected", "session": "x"})
		}
		for {
			var req struct {
				ID     any               `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			if websocket.JSON.Receive(ws, &req) != nil {
				return
			}
			f.mu.Lock()
			var result any
			var rpcErr any
			switch req.Method {
			case "auth.login_with_api_key":
				var k string
				_ = json.Unmarshal(req.Params[0], &k)
				f.logins = append(f.logins, k)
				result = k == f.key
			case "core.get_jobs":
				result = json.RawMessage(f.jobs)
				if len(req.Params) > 0 && string(req.Params[0]) != "[]" {
					result = json.RawMessage(f.byID)
				}
			case "pool.query":
				result = json.RawMessage(f.pools)
			default:
				rpcErr = map[string]any{"message": "no such method"}
			}
			f.mu.Unlock()
			resp := map[string]any{"id": req.ID}
			if legacy {
				resp["msg"] = "result"
			} else {
				resp["jsonrpc"] = "2.0"
				// an event first, which the client must skip
				_ = websocket.JSON.Send(ws, map[string]any{"jsonrpc": "2.0", "method": "collection_update", "params": map[string]any{}})
			}
			if rpcErr != nil {
				resp["error"] = rpcErr
			} else {
				resp["result"] = result
			}
			_ = websocket.JSON.Send(ws, resp)
		}
	}
}

const jobsJSON = `[
 {"id": 812, "method": "pool.snapshottask.run", "description": null, "state": "RUNNING",
  "time_started": {"$date": 1800000000000}, "time_finished": null, "progress": {"percent": 40, "description": "Taking snapshot"}},
 {"id": 811, "method": "replication.run", "description": "Replicate tank/db", "state": "SUCCESS",
  "time_started": {"$date": 1799999000000}, "time_finished": {"$date": 1799999500000}, "progress": {"percent": 100}},
 {"id": 810, "method": "disk.sync_all", "state": "SUCCESS",
  "time_started": {"$date": 1799998000000}, "time_finished": {"$date": 1799998001000}, "progress": {}}
]`

const poolsJSON = `[
 {"name": "tank", "scan": {"function": "SCRUB", "state": "SCANNING", "start_time": {"$date": 1799990000000},
  "end_time": null, "percentage": 12.5}},
 {"name": "boot-pool", "scan": {"function": "SCRUB", "state": "FINISHED", "start_time": {"$date": 1799000000000},
  "end_time": {"$date": 1799000600000}, "percentage": 100}}
]`

func TestFetchBothProtocols(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		f := &fakeTrueNAS{jobs: jobsJSON, pools: poolsJSON, key: "secret-key"}
		mux := http.NewServeMux()
		if legacy {
			mux.Handle("/websocket", f.handler(true)) // 24.x: no /api/current
		} else {
			mux.Handle("/api/current", f.handler(false))
		}
		srv := httptest.NewServer(mux)
		c, err := dial(srv.URL, false, "secret-key", 5*time.Second)
		if err != nil {
			t.Fatalf("legacy=%v: %v", legacy, err)
		}
		jobs, err := Fetch(c)
		c.Close()
		srv.Close()
		if err != nil {
			t.Fatalf("legacy=%v: %v", legacy, err)
		}
		if len(jobs) != 5 {
			t.Fatalf("legacy=%v: %d jobs %+v", legacy, len(jobs), jobs)
		}
		snap := jobs[0]
		if snap.ID != "812" || snap.Description != "Taking snapshot" || !snap.running() || snap.Progress != 40 || !Heavy(snap.Method) {
			t.Errorf("snapshot job %+v", snap)
		}
		scrub := jobs[3]
		if scrub.Method != "pool.scan.scrub" || !scrub.running() || scrub.Start != 1799990000000 || !Heavy(scrub.Method) {
			t.Errorf("scrub %+v", scrub)
		}
		if done := jobs[4]; done.running() || done.End != 1799000600000 {
			t.Errorf("finished scrub %+v", done)
		}
		if Heavy("disk.sync_all") {
			t.Error("disk.sync_all is not heavy")
		}
	}
}

func TestWrongKey(t *testing.T) {
	f := &fakeTrueNAS{jobs: "[]", pools: "[]", key: "right"}
	mux := http.NewServeMux()
	mux.Handle("/api/current", f.handler(false))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	if _, err := dial(srv.URL, false, "wrong", 5*time.Second); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("err %v", err)
	}
}

func TestCollectUpserts(t *testing.T) {
	f := &fakeTrueNAS{jobs: jobsJSON, pools: poolsJSON, key: "k"}
	mux := http.NewServeMux()
	mux.Handle("/api/current", f.handler(false))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("FBMON_TEST_TRUENAS_KEY", "k")
	cfg := modtest.Config(t, "modules:\n  truenas-jobs: { url: \""+srv.URL+"\", api_key_env: FBMON_TEST_TRUENAS_KEY }\n")
	m := New(cfg)
	ctx := context.Background()
	if r := m.Check(ctx); !r.Available {
		t.Fatal(r.Reason)
	}
	clock := modtest.NewClock(time.UnixMilli(1800000010000))
	env := modtest.Env(t, m, cfg, clock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	if v := modtest.Latest(t, env.Store, "truenas.heavy_jobs_running")["{}"]; v != 2 {
		t.Errorf("heavy running %v", v)
	}
	if v := modtest.Latest(t, env.Store, "truenas.scan_running")[`{"pool":"tank","scan":"scrub"}`]; v != 1 {
		t.Errorf("scan running %v", v)
	}
	// the snapshot finishes
	f.mu.Lock()
	f.jobs = strings.Replace(jobsJSON, `"state": "RUNNING",
  "time_started": {"$date": 1800000000000}, "time_finished": null`, `"state": "SUCCESS",
  "time_started": {"$date": 1800000000000}, "time_finished": {"$date": 1800000020000}`, 1)
	f.mu.Unlock()
	clock.Advance(15 * time.Second)
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	var n int
	var state string
	var end int64
	_ = env.Store.DB().QueryRow(`SELECT COUNT(*) FROM truenas_job`).Scan(&n)
	_ = env.Store.DB().QueryRow(`SELECT state, ts_end FROM truenas_job WHERE job_id = '812'`).Scan(&state, &end)
	if n != 5 || state != "SUCCESS" || end != 1800000020000 {
		t.Errorf("rows %d, job 812 %s %d", n, state, end)
	}
}

func TestCheckWithoutKey(t *testing.T) {
	cfg := modtest.Config(t, "modules:\n  truenas-jobs: { api_key_env: FBMON_TEST_NO_SUCH_KEY }\n")
	if r := New(cfg).Check(context.Background()); r.Available || !strings.Contains(r.Reason, "FBMON_TEST_NO_SUCH_KEY") {
		t.Errorf("%+v", r)
	}
}

func TestTLSVerifyDefaults(t *testing.T) {
	for url, insecure := range map[string]bool{"https://localhost": true, "https://127.0.0.1:8443": true, "https://nas.lan": false} {
		cfg := modtest.Config(t, "modules:\n  truenas-jobs: { url: \""+url+"\" }\n")
		if m := New(cfg); m.insecure != insecure {
			t.Errorf("%s: insecure %v", url, m.insecure)
		}
	}
	cfg := modtest.Config(t, "modules:\n  truenas-jobs: { url: \"https://nas.lan\", tls_verify: false }\n")
	if !New(cfg).insecure {
		t.Error("tls_verify: false ignored")
	}
}

// A long job drops out of the newest jobs while it runs: fbmon must look it
// up by id, and close it when TrueNAS has forgotten it (it prunes finished
// jobs), instead of keeping it RUNNING for ever (seen live: a scrub stayed
// RUNNING for 5 days and R9 blamed it for later slowdowns).
func TestCollectFollowsJobsThatDropOut(t *testing.T) {
	f := &fakeTrueNAS{jobs: jobsJSON, pools: poolsJSON, key: "k"}
	mux := http.NewServeMux()
	mux.Handle("/api/current", f.handler(false))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("FBMON_TEST_TRUENAS_KEY", "k")
	cfg := modtest.Config(t, "modules:\n  truenas-jobs: { url: \""+srv.URL+"\", api_key_env: FBMON_TEST_TRUENAS_KEY }\n")
	m := New(cfg)
	ctx := context.Background()
	clock := modtest.NewClock(time.UnixMilli(1800000010000))
	env := modtest.Env(t, m, cfg, clock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	// newer jobs push 812 (running) out of the newest list; it still runs.
	// The pool's scrub is replaced by a newer one.
	f.mu.Lock()
	f.jobs = `[{"id": 900, "method": "config.save", "state": "SUCCESS",
  "time_started": {"$date": 1800000030000}, "time_finished": {"$date": 1800000031000}, "progress": {}}]`
	f.byID = `[{"id": 812, "method": "pool.snapshottask.run", "state": "RUNNING",
  "time_started": {"$date": 1800000000000}, "time_finished": null, "progress": {"percent": 70}}]`
	f.pools = `[{"name": "tank", "scan": {"function": "SCRUB", "state": "SCANNING", "start_time": {"$date": 1800000025000},
  "end_time": null, "percentage": 1}}]`
	f.mu.Unlock()
	clock.Advance(30 * time.Second)
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	row := func(id string) (state string, end sql.NullInt64, progress float64) {
		t.Helper()
		if err := env.Store.DB().QueryRow(`SELECT state, ts_end, progress FROM truenas_job WHERE job_id = ?`, id).
			Scan(&state, &end, &progress); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		return
	}
	if st, end, p := row("812"); st != "RUNNING" || end.Valid || p != 70 {
		t.Errorf("812 looked up: %s %v %v", st, end, p)
	}
	if v := modtest.Latest(t, env.Store, "truenas.heavy_jobs_running")["{}"]; v != 2 {
		t.Errorf("heavy running %v (snapshot and the new scrub)", v)
	}
	if st, end, _ := row("pool:tank:scrub:1799990000000"); st != "GONE" || end.Int64 != 1800000010000 {
		t.Errorf("replaced scrub: %s %v (want GONE, ended at the last poll that saw it)", st, end)
	}
	// TrueNAS forgets 812
	f.mu.Lock()
	f.byID = `[]`
	f.mu.Unlock()
	clock.Advance(30 * time.Second)
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	if st, end, _ := row("812"); st != "GONE" || end.Int64 != 1800000040000 {
		t.Errorf("forgotten 812: %s %v", st, end)
	}
	var open int
	_ = env.Store.DB().QueryRow(`SELECT COUNT(*) FROM truenas_job WHERE ts_end IS NULL`).Scan(&open)
	if open != 1 {
		t.Errorf("%d open jobs, want only the new scrub", open)
	}
}
