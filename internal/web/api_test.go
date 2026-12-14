package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/modules/demo"
	"fbmon/internal/report"
	"fbmon/internal/store"
)

type apiEnv struct {
	t   *testing.T
	srv *Server
	st  *store.Store
	mgr *core.Manager
}

// newAPIEnv starts a manager with the demo module, enabled.
func newAPIEnv(t *testing.T) *apiEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg, err := core.ParseConfig([]byte("modules:\n  demo: { enabled: true, light: 20ms, detailed: 10ms }\n"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg := core.NewRegistry()
	if err := reg.Register(demo.New()); err != nil {
		t.Fatal(err)
	}
	bus := core.NewBus()
	mgr := core.NewManager(reg, st, cfg, bus, core.SystemClock, log)
	if err := mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Stop(context.Background()) })
	runs := core.NewRuns(st, mgr.Scheduler(), bus, core.SystemClock, log, "hang")
	static := fstest.MapFS{
		"index.html": {Data: []byte("<!DOCTYPE html><title>fbmon</title>")},
		"mark.html":  {Data: []byte("<!DOCTYPE html><title>fbmon mark</title>")},
	}
	det := core.NewDetector(st, bus, mgr.Scheduler(), core.SystemClock, log, cfg.Incidents, nil)
	dctx, stopDet := context.WithCancel(context.Background())
	detDone := make(chan struct{})
	go func() { det.Run(dctx); close(detDone) }()
	t.Cleanup(func() { stopDet(); <-detDone })
	eng := report.NewEngine(st, cfg, core.SystemClock, log)
	reports := &ReportDeps{Builder: report.NewBuilder(st, cfg, core.SystemClock, eng), Engine: eng,
		Dir: filepath.Join(t.TempDir(), "reports")}
	srv := New("127.0.0.1:0", Deps{Store: st, Manager: mgr, Runs: runs, Incidents: det, Reports: reports,
		Clock: core.SystemClock, Log: log, Static: static, Version: "test"})
	return &apiEnv{t: t, srv: srv, st: st, mgr: mgr}
}

// do sends a request and decodes the JSON answer into out (when not nil).
func (e *apiEnv) do(method, path, body string, wantCode int, out any) {
	e.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	req.RemoteAddr = "10.0.0.7:5555"
	rec := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != wantCode {
		e.t.Fatalf("%s %s: code %d, want %d: %s", method, path, rec.Code, wantCode, rec.Body.String())
	}
	if out != nil {
		if err := json.NewDecoder(bytes.NewReader(rec.Body.Bytes())).Decode(out); err != nil {
			e.t.Fatalf("%s %s: decode: %v", method, path, err)
		}
	}
}

func TestRunEditAndCompareAPI(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	var a, b store.Run
	e.do("POST", "/api/runs", `{"name":"before"}`, 201, &a)
	e.do("POST", "/api/runs/stop", "", 200, &a)
	time.Sleep(5 * time.Millisecond) // the runs must not share a millisecond
	e.do("POST", "/api/runs", `{"name":"after"}`, 201, &b)
	time.Sleep(5 * time.Millisecond)

	var got store.Run
	e.do("PATCH", fmt.Sprintf("/api/runs/%d", a.ID), `{"name":"  before NVMe ","notes":"old disk","keep":true}`, 200, &got)
	if got.Name != "before NVMe" || got.Notes != "old disk" || !got.Keep {
		t.Errorf("patched run %+v", got)
	}
	e.do("PATCH", fmt.Sprintf("/api/runs/%d", a.ID), `{"name":"   "}`, 400, nil)
	e.do("PATCH", fmt.Sprintf("/api/runs/%d", a.ID), `{"name":"`+strings.Repeat("x", core.MaxRunName+1)+`"}`, 400, nil)
	e.do("PATCH", "/api/runs/999", `{"keep":true}`, 404, nil)
	e.do("PATCH", "/api/runs/x", `{"keep":true}`, 400, nil)

	// One point in each run, of a metric only these two runs have.
	for _, r := range []store.Run{a, b} {
		ts := r.StartedAt
		if err := e.st.WriteBatch(ctx, func(bt *store.Batch) error {
			return bt.Point(store.Point{Module: "test", Name: "cmp.metric", TS: ts, Value: float64(r.ID)})
		}); err != nil {
			t.Fatal(err)
		}
	}
	var cmp compareResponse
	e.do("GET", fmt.Sprintf("/api/runs/compare?a=%d&b=%d", a.ID, b.ID), "", 200, &cmp)
	if cmp.A.ID != a.ID || cmp.B.ID != b.ID {
		t.Fatalf("compare runs %+v %+v", cmp.A, cmp.B)
	}
	found := false
	for _, m := range cmp.Metrics {
		if m.Name == "cmp.metric" {
			found = true
			if m.A == nil || m.B == nil || m.A.Max != float64(a.ID) || m.B.Max != float64(b.ID) {
				t.Errorf("cmp.metric row %+v a=%+v b=%+v", m, m.A, m.B)
			}
		}
	}
	if !found {
		t.Errorf("cmp.metric missing from %d rows", len(cmp.Metrics))
	}
	e.do("GET", "/api/runs/compare?a=1", "", 400, nil)
	e.do("GET", fmt.Sprintf("/api/runs/compare?a=%d&b=999", a.ID), "", 404, nil)
}

func TestRunAndProfileAPI(t *testing.T) {
	e := newAPIEnv(t)
	var st statusResponse
	e.do("GET", "/api/status", "", 200, &st)
	if st.Profile != core.ProfileLight || st.Run != nil {
		t.Fatalf("initial status %+v", st)
	}

	var run store.Run
	e.do("POST", "/api/runs", `{"name":"NVMe test","profile":"detailed"}`, 201, &run)
	e.do("POST", "/api/runs", `{"name":"again"}`, 409, nil)
	e.do("GET", "/api/status", "", 200, &st)
	if st.Profile != core.ProfileDetailed || st.Run == nil || st.Run.Name != "NVMe test" {
		t.Fatalf("status during run %+v", st)
	}
	e.do("POST", "/api/runs/stop", "", 200, &run)
	if run.EndedAt == 0 {
		t.Error("stopped run has no end")
	}
	e.do("POST", "/api/runs/stop", "", 409, nil)
	e.do("POST", "/api/runs", `{"profile":"fast"}`, 400, nil)
	e.do("POST", "/api/runs", `{"unknown":1}`, 400, nil)

	e.do("PUT", "/api/profile", `{"profile":"detailed"}`, 200, &st)
	if st.Profile != core.ProfileDetailed {
		t.Error("manual profile switch ignored")
	}
	e.do("PUT", "/api/profile", `{"profile":"x"}`, 400, nil)

	var runs []store.Run
	e.do("GET", "/api/runs", "", 200, &runs)
	if len(runs) != 1 {
		t.Errorf("runs %+v", runs)
	}
}

func TestMarksAPI(t *testing.T) {
	e := newAPIEnv(t)
	now := time.Now().UnixMilli()
	var m store.Mark
	e.do("POST", "/api/marks", `{"note":"hang","source":"mark-page"}`, 201, &m)
	if m.Source != "mark-page@10.0.0.7" || m.TS < now {
		t.Errorf("mark %+v", m)
	}
	e.do("POST", "/api/marks", `{"note":"x","source":"evil"}`, 201, &m)
	if m.Source != "api@10.0.0.7" {
		t.Errorf("unknown source kept: %q", m.Source)
	}
	e.do("POST", "/api/marks", `{"note":"`+strings.Repeat("a", 600)+`"}`, 400, nil)

	var marks []store.Mark
	e.do("GET", "/api/marks", "", 200, &marks) // default range: last hour
	if len(marks) != 2 {
		t.Errorf("%d marks, want 2", len(marks))
	}
	e.do("GET", "/api/marks?from=10&to=5", "", 400, nil)

	rec := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/mark?note=hang&auto=1", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "fbmon mark") {
		t.Errorf("/mark = %d %q", rec.Code, rec.Body.String())
	}
}

// The M1 acceptance check through the API: the demo module's sine appears in
// the metric query, and marks come back for the same range.
func TestDemoSineThroughAPI(t *testing.T) {
	e := newAPIEnv(t)
	time.Sleep(120 * time.Millisecond) // a few collect cycles at 20 ms

	var catalog []store.Metric
	e.do("GET", "/api/metrics", "", 200, &catalog)
	names := map[string]int{}
	for _, m := range catalog {
		names[m.Name]++
	}
	if names["demo.sine"] != 2 || names["demo.saw"] != 1 {
		t.Fatalf("catalog %v", names)
	}

	var set store.SeriesSet
	now := time.Now().UnixMilli()
	e.do("GET", fmt.Sprintf("/api/metrics/query?names=demo.sine&step=1&from=%d&to=%d", now-2000, now+1000), "", 200, &set)
	if len(set.Series) != 2 || len(set.TS) < 3 {
		t.Fatalf("query: %d series, %d buckets", len(set.Series), len(set.TS))
	}
	for i, vals := range set.Values {
		for _, v := range vals {
			if v != nil && (*v < 10 || *v > 90) {
				t.Errorf("series %d: value %v outside 50±40", i, *v)
			}
		}
	}
	e.do("GET", "/api/metrics/query?names=demo.sine&step=-1", "", 400, nil)
	e.do("GET", "/api/metrics/query?names="+strings.Repeat("a,", 60), "", 400, nil)
}

func TestModulesAPI(t *testing.T) {
	e := newAPIEnv(t)
	var mods []moduleResponse
	e.do("GET", "/api/modules", "", 200, &mods)
	if len(mods) != 1 || mods[0].Name != "demo" || !mods[0].Enabled || !mods[0].Running || !mods[0].Available {
		t.Fatalf("modules %+v", mods)
	}
	if mods[0].Light != core.Duration(20*time.Millisecond) {
		t.Errorf("light interval %v", mods[0].Light)
	}

	var m moduleResponse
	e.do("PUT", "/api/modules/demo", `{"enabled":false}`, 200, &m)
	if m.Enabled || m.Running {
		t.Errorf("after disable: %+v", m)
	}
	e.do("PUT", "/api/modules/demo", `{"enabled":true}`, 200, &m)
	if !m.Running {
		t.Errorf("after enable: %+v", m)
	}
	e.do("PUT", "/api/modules/nope", `{"enabled":true}`, 404, nil)
	e.do("PUT", "/api/modules/demo", `{}`, 400, nil)
}

func TestEventsAPI(t *testing.T) {
	e := newAPIEnv(t)
	e.do("POST", "/api/marks", `{"note":"first"}`, 201, nil)
	e.do("POST", "/api/runs", `{"name":"r"}`, 201, nil)

	var tables []store.EventTable
	e.do("GET", "/api/events", "", 200, &tables)
	if len(tables) < 3 || tables[0].ID != "incidents" {
		t.Fatalf("tables %+v", tables)
	}
	var res eventsResponse
	e.do("GET", "/api/events/marks", "", 200, &res)
	if len(res.Rows) != 1 || res.Rows[0]["note"] != "first" || res.Table.TSCol != "ts" {
		t.Errorf("marks rows %+v", res)
	}
	e.do("GET", "/api/events/runs", "", 200, &res)
	if len(res.Rows) != 1 || res.Rows[0]["name"] != "r" {
		t.Errorf("runs rows %+v", res.Rows)
	}
	e.do("GET", "/api/events/incidents", "", 200, &res)
	if len(res.Rows) != 0 {
		t.Errorf("incidents rows %+v", res.Rows)
	}
	e.do("GET", "/api/events/mark", "", 404, nil) // SQL table names are not ids
	e.do("GET", "/api/events/marks?limit=x", "", 400, nil)
}

func TestFirebirdTestWithoutConfig(t *testing.T) {
	e := newAPIEnv(t)
	var got firebirdTestResponse
	e.do("POST", "/api/firebird/test", "", 200, &got)
	if got.OK || got.Error != "no firebird configured" || got.Server != nil {
		t.Errorf("%+v", got)
	}
}

func TestIncidentsAPI(t *testing.T) {
	e := newAPIEnv(t)
	time.Sleep(20 * time.Millisecond) // the detector has subscribed
	var st statusResponse
	e.do("GET", "/api/status", "", http.StatusOK, &st)
	if st.Incident != nil {
		t.Fatalf("incident before any trigger: %+v", st.Incident)
	}
	var m store.Mark
	e.do("POST", "/api/marks", `{"note":"Hang at reception"}`, http.StatusCreated, &m)
	deadline := time.Now().Add(2 * time.Second)
	for st.Incident == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		e.do("GET", "/api/status", "", http.StatusOK, &st)
	}
	if st.Incident == nil || st.Incident.Summary != "mark “Hang at reception”" || st.Profile != core.ProfileDetailed {
		t.Fatalf("status after a hang mark: %+v", st)
	}
	var list []store.Incident
	e.do("GET", "/api/incidents", "", http.StatusOK, &list)
	if len(list) != 1 || list[0].ID != st.Incident.ID || !list[0].Open() {
		t.Fatalf("list %+v", list)
	}
	var one incidentResponse
	e.do("GET", fmt.Sprintf("/api/incidents/%d", list[0].ID), "", http.StatusOK, &one)
	if one.OpenedAt != m.TS || one.From != m.TS-120000 || one.To < m.TS+120000 || len(one.Triggers) != 1 {
		t.Errorf("detail %+v", one)
	}
	e.do("GET", "/api/incidents/999", "", http.StatusNotFound, nil)
	e.do("GET", "/api/incidents/x", "", http.StatusBadRequest, nil)
}

func TestReportsAPI(t *testing.T) {
	e := newAPIEnv(t)
	time.Sleep(20 * time.Millisecond) // the detector has subscribed
	var m store.Mark
	e.do("POST", "/api/marks", `{"note":"hang at reception"}`, http.StatusCreated, &m)
	var st statusResponse
	for i := 0; st.Incident == nil && i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
		e.do("GET", "/api/status", "", http.StatusOK, &st)
	}
	if st.Incident == nil {
		t.Fatal("no incident from the hang mark")
	}
	var win report.Window
	e.do("GET", fmt.Sprintf("/api/incidents/%d/verdicts", st.Incident.ID), "", http.StatusOK, &win)
	if len(win.Verdicts) != len(report.Rules) {
		t.Errorf("verdicts %+v", win)
	}

	var rep store.Report
	e.do("POST", "/api/reports", fmt.Sprintf(`{"scope":"incident","incident_id":%d,"anonymize":true}`, st.Incident.ID), http.StatusCreated, &rep)
	if rep.ID == 0 || rep.Scope != "incident" || !rep.Anonymized || rep.Name != fmt.Sprintf("incident-%d", st.Incident.ID) {
		t.Fatalf("report %+v", rep)
	}
	now := time.Now().UnixMilli()
	e.do("POST", "/api/reports", fmt.Sprintf(`{"scope":"range","from":%d,"to":%d,"name":"my range"}`, now-60000, now), http.StatusCreated, nil)
	e.do("POST", "/api/reports", `{"scope":"range","from":5,"to":1}`, http.StatusBadRequest, nil)
	e.do("POST", "/api/reports", `{"scope":"run","run_id":999}`, http.StatusNotFound, nil)
	var list []store.Report
	e.do("GET", "/api/reports", "", http.StatusOK, &list)
	if len(list) != 2 || list[0].Name != "my range" {
		t.Fatalf("list %+v", list)
	}

	rec := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", fmt.Sprintf("/api/reports/%d/html", rep.ID), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "sql_detail: none") ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Errorf("html %d %.200s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", fmt.Sprintf("/api/reports/%d/zip", rep.ID), nil))
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if rec.Code != http.StatusOK || err != nil {
		t.Fatalf("zip %d %v", rec.Code, err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[path.Base(f.Name)] = true
	}
	if !names["report.html"] || !names["summary.md"] || !names["summary.json"] || names[report.ClientMapFile] {
		t.Errorf("zip files %v", names)
	}
	e.do("DELETE", fmt.Sprintf("/api/reports/%d", rep.ID), "", http.StatusNoContent, nil)
	e.do("GET", fmt.Sprintf("/api/reports/%d/zip", rep.ID), "", http.StatusNotFound, nil)
}
