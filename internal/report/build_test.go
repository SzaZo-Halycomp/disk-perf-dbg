package report

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fbmon/internal/core"
	"fbmon/internal/modules"
	"fbmon/internal/store"
)

// Values that must never leave fbmon in a report (SPEC §7.4).
var secrets = []string{
	"Kovács Anna", "TAJ-123456789", "1985-04-12", // literal values
	"SELECT * FROM PATIENT", "UPDATE PATIENT SET", "WHERE NAME", // SQL text
	"PLAN (", "NATURAL", "INDEX (PK_PATIENT", // plans
	"param0", "LOCK_HEADER BLOCK", // parameters, lock dump
}

func eventTables(cfg *core.Config) []store.EventTable {
	var out []store.EventTable
	for _, m := range modules.All(cfg, nil, nil) {
		out = append(out, m.Describe().EventTables...)
	}
	return append(out,
		store.EventTable{ID: "incidents", Table: "incident", TSCol: "opened_at"},
		store.EventTable{ID: "marks", Table: "mark", TSCol: "ts"})
}

func privacyFixture(t *testing.T) *fx {
	f := newFx(t)
	f.baseline()
	f.series("fb-probe", "fbprobe.commit_ms", "ms", nil, 305, 10, 4200, 8100)
	f.series("fsync-probe", "fsync.p95_ms", "ms", nil, 305, 10, 400, 820)
	f.series("fb-mon", "fb.client_attachments", "", map[string]string{"ip": "10.0.0.5"}, 0, 60, 3, 3, 4)
	sql := "SELECT * FROM PATIENT WHERE NAME = 'Kovács Anna' AND TAJ = 'TAJ-123456789'"
	f.exec(`INSERT INTO fb_trace_event(ts, event, failed, ip, duration_ms, reads, fetches, sql, plan, params, error)
		VALUES (?, 'statement', 0, '10.0.0.5', 2500, 20000, 4000000, ?, 'PLAN (PATIENT NATURAL)', 'param0 = varchar(20), "Kovács Anna"', NULL)`, f.at(310), sql)
	f.exec(`INSERT INTO fb_trace_event(ts, event, failed, ip, duration_ms, sql, plan, error) VALUES (?, 'statement', 1, '10.0.0.6', 900,
		'UPDATE PATIENT SET BIRTH = ''1985-04-12'' WHERE ID = 7', 'PLAN (PATIENT INDEX (PK_PATIENT))',
		'violation of PRIMARY or UNIQUE KEY constraint "PK_PAT" on table "PATIENT" ; Problematic key value is ("TAJ" = ''TAJ-123456789'')')`, f.at(312))
	f.exec(`INSERT INTO fb_statement(ts, stmt_id, att_id, ip, process, state, duration_ms, sql, plan) VALUES (?, 1, 2, '10.0.0.5/50000', 'pts.exe', 'active', 12000, ?, 'PLAN (PATIENT NATURAL)')`, f.at(311), sql)
	f.exec(`INSERT INTO fb_transaction(ts, tra_id, att_id, ip, user_name, age_s) VALUES (?, 77, 2, '10.0.0.5/50000', 'PTS', 30)`, f.at(311))
	f.exec(`INSERT INTO fb_attachment(ts, att_id, user_name, ip, process) VALUES (?, 2, 'PTS', '10.0.0.5/50000', 'pts.exe')`, f.at(311))
	f.exec(`INSERT INTO fb_lock_dump(ts, incident_id, text) VALUES (?, 1, 'LOCK_HEADER BLOCK ...')`, f.at(312))
	f.exec(`INSERT INTO fb_log(ts, severity, message) VALUES (?, 'ERROR', 'conversion error from string ''Kovács Anna''')`, f.at(313))
	f.exec(`INSERT INTO net_stall(ts, client_ip, client_port, server_port, kind, duration_ms) VALUES (?, '10.0.0.5', 50000, 3050, 'server', 8000)`, f.at(306))
	f.exec(`INSERT INTO net_hist_1m(ts, client_ip, server_port, b0, b1, b8, count, sum_ms, max_ms, retrans) VALUES (?, '10.0.0.5', 3050, 90, 9, 1, 100, 9000, 8000, 0)`, f.at(300))
	if _, err := f.st.SaveIncident(f.ctx, store.Incident{OpenedAt: f.at(305), ClosedAt: f.at(330), Summary: "probe commit 8.1 s",
		Triggers: []store.Trigger{{Name: "probe_commit", Title: "fb-probe commit", Count: 2, Max: 8100, Unit: "ms", Threshold: 2000,
			LastMessage: "conversion error from string 'Kovács Anna'", Detail: "10.0.0.5:50000 → 3050"}}}); err != nil {
		t.Fatal(err)
	}
	return f
}

func buildZip(t *testing.T, f *fx, anon bool) (map[string]string, store.Report) {
	t.Helper()
	b := NewBuilder(f.st, f.cfg, core.SystemClock, NewEngine(f.st, f.cfg, core.SystemClock, quietLog()))
	dir := t.TempDir()
	rep, err := b.Build(f.ctx, Options{Scope: Scope{Kind: "range", From: f.t0, To: f.at(600)}, Anonymize: anon,
		Tables: eventTables(f.cfg), Dir: dir, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := WriteZip(&buf, rep.Path, "r"); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, zf := range zr.File {
		rc, _ := zf.Open()
		data, _ := io.ReadAll(rc)
		rc.Close()
		files[zf.Name] = string(data)
	}
	return files, rep
}

func TestReportPrivacy(t *testing.T) {
	f := privacyFixture(t)
	files, rep := buildZip(t, f, false)
	for _, want := range []string{"r/report.html", "r/ai/summary.md", "r/ai/summary.json", "r/ai/README.md",
		"r/ai/data/fb_trace_event.csv", "r/ai/data/metrics_1m.csv", "r/ai/data/metrics_incident_1.csv",
		"r/ai/data/mon_statements_summary.csv", "r/ai/data/mon_transactions_summary.csv", "r/ai/data/incident.csv"} {
		if _, ok := files[want]; !ok {
			t.Errorf("missing %s (have %d files)", want, len(files))
		}
	}
	for name, data := range files {
		for _, s := range secrets {
			if strings.Contains(data, s) {
				t.Errorf("%s contains %q", name, s)
			}
		}
	}
	for _, name := range []string{"r/ai/data/fb_lock_dump.csv", "r/ai/data/fb_statement.csv", "r/ai/data/fb_attachment.csv"} {
		if _, ok := files[name]; ok {
			t.Errorf("%s exported", name)
		}
	}
	fp := Fingerprint("SELECT * FROM PATIENT WHERE NAME = 'x' AND TAJ = 'y'")
	if !strings.Contains(files["r/ai/data/fb_trace_event.csv"], fp) || !strings.Contains(files["r/report.html"], fp) {
		t.Errorf("fingerprint %s missing", fp)
	}
	if !strings.Contains(files["r/report.html"], "sql_detail: none") || !strings.Contains(files["r/report.html"], "R1 Disk sync bottleneck") {
		t.Error("report header or top verdict missing")
	}
	if !strings.Contains(files["r/ai/summary.md"], "10.0.0.5") {
		t.Error("client address missing without anonymization")
	}
	if rep.TopVerdict != "R3 Slow query" { // the 4M-fetch full scan beats the slow probe commit
		t.Errorf("top %q", rep.TopVerdict)
	}
	got, err := f.st.ListReports(f.ctx, 10)
	if err != nil || len(got) != 1 || got[0].Path != rep.Path {
		t.Errorf("stored %+v %v", got, err)
	}
}

func TestReportAnonymized(t *testing.T) {
	f := privacyFixture(t)
	files, rep := buildZip(t, f, true)
	for name, data := range files {
		for _, ip := range []string{"10.0.0.5", "10.0.0.6"} {
			if strings.Contains(data, ip) {
				t.Errorf("%s contains %s", name, ip)
			}
		}
	}
	if !strings.Contains(files["r/ai/summary.md"], "PC-1") {
		t.Error("no PC-1 in summary")
	}
	if _, ok := files["r/"+ClientMapFile]; ok {
		t.Error("client map in the ZIP")
	}
	if _, err := os.Stat(filepath.Join(rep.Path, ClientMapFile)); err != nil {
		t.Errorf("client map not kept locally: %v", err)
	}
}

func TestReportPlatformSection(t *testing.T) {
	f := newFx(t)
	f.baseline() // a pool, a CMR disk and the fb-dev container
	f.series("cgroup", "cg.cpu_pct", "%", fbdev, 300, 10, 80, 95, 60)
	f.exec(`INSERT INTO truenas_job(ts_start, ts_end, job_id, method, description, state, heavy)
		VALUES (?, NULL, 'pool:tank:scrub:1', 'pool.scan.scrub', 'scrub of pool tank', 'SCANNING', 1)`, f.at(100))
	f.exec(`INSERT INTO zfs_vdev(ts, pool, vdev, state, read_errors, write_errors, checksum_errors, slow_ios, leaf)
		VALUES (?, 'tank', 'sdd', 'ONLINE', 0, 0, 2, 0, 1)`, f.at(-60))
	// a test pool destroyed days ago: not part of this range's system facts
	f.exec(`INSERT INTO config_change(ts, module, key, old, new) VALUES (?, 'zfs', 'zfs pool fbmontest state', '', 'ONLINE')`, f.at(-86400))
	f.exec(`INSERT INTO config_change(ts, module, key, old, new) VALUES (?, 'zfs', 'zfs pool tank state', '', 'ONLINE')`, f.at(-86400))
	files, rep := buildZip(t, f, false)
	var html, md string
	for name, body := range files {
		switch {
		case strings.HasSuffix(name, "report.html"):
			html = body
		case strings.HasSuffix(name, "summary.md"):
			md = body
		}
	}
	for _, want := range []string{"NAS: ZFS, disk health, containers, jobs", "tank", "WDC WD40EFRX-68N32N0", "fb-dev",
		"scrub of pool tank", "zfs pool tank state"} {
		if !strings.Contains(html, want) || !strings.Contains(md, want) {
			t.Errorf("%q missing (html %v, md %v)", want, strings.Contains(html, want), strings.Contains(md, want))
		}
	}
	if strings.Contains(md, "%!") || strings.Contains(html, "%!") {
		t.Error("format verb error in the output")
	}
	if strings.Contains(md, "fbmontest") {
		t.Error("a pool not seen in the range is listed")
	}
	if !strings.Contains(md, "pool tank device sdd: ONLINE, errors read 0 / write 0 / checksum 2") ||
		!strings.Contains(html, "<td>sdd</td>") {
		t.Errorf("device table missing (report %d)", rep.ID)
	}
}
