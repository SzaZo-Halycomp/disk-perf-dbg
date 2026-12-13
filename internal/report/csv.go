package report

import (
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fbmon/internal/store"
)

// Tables whose raw rows stay out of the export with sql_detail none (SPEC
// §7.4): the full lock dumps and the MON$ snapshots. Summaries replace them.
var noRawExport = map[string]bool{"fb_lock_dump": true, "fb_attachment": true, "fb_transaction": true,
	"fb_statement": true, "fb_log_cursor": true}

// Columns never exported, and columns whose text loses its values.
var (
	// disk_id carries a disk's full serial number (ADR 005); the name stays
	dropColumns     = map[string]bool{"plan": true, "params": true, "disk_id": true}
	sanitizeColumns = map[string]bool{"error": true, "message": true, "last_error": true, "summary": true,
		"triggers": true, "last_message": true}
	timeColumns = map[string]bool{"ts": true, "opened_at": true, "closed_at": true, "started_at": true,
		"ended_at": true, "created_at": true, "ts_start": true, "ts_end": true}
)

func isoTime(ms int64) string {
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func cell(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case float64:
		return fmt.Sprintf("%g", x)
	}
	return fmt.Sprint(v)
}

// csvFile writes one CSV file; it returns the file name.
func csvFile(dir, name string, header []string, rows [][]string) (string, error) {
	fh, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		return "", err
	}
	w := csv.NewWriter(fh)
	_ = w.Write(header)
	_ = w.WriteAll(rows)
	w.Flush()
	if err := w.Error(); err != nil {
		fh.Close()
		return "", err
	}
	return name, fh.Close()
}

// exportCSV writes ai/data/*.csv: every event table's rows in range (with
// the privacy rules), the MON$ summaries, metric 1-minute rollups for the
// range and raw points in the incident windows.
func exportCSV(ctx context.Context, d *Data, dir string, from, to int64, windows [][2]int64,
	tables []store.EventTable, anon *Anonymizer) ([]string, error) {
	var files []string
	for _, t := range tables {
		if noRawExport[t.Table] || !d.Has(t.Table) {
			continue
		}
		rows, err := d.Rows(ctx, "SELECT * FROM "+t.Table+" WHERE "+t.TSCol+" BETWEEN ? AND ? ORDER BY "+t.TSCol, from, to)
		if err != nil {
			return files, fmt.Errorf("%s: %w", t.Table, err)
		}
		if len(rows) == 0 {
			continue
		}
		cols := tableColumns(rows[0])
		var header []string
		for _, c := range cols {
			if c == "sql" {
				header = append(header, "stmt_kind", "stmt_object", "stmt_fingerprint")
				continue
			}
			header = append(header, c)
		}
		out := make([][]string, 0, len(rows))
		for _, r := range rows {
			var rec []string
			for _, c := range cols {
				v := r[c]
				switch {
				case c == "sql":
					sql := txt(v)
					obj := Object(sql)
					if obj == "" {
						obj = txt(r["object"])
					}
					rec = append(rec, Kind(sql), obj, Fingerprint(sql))
				case timeColumns[c] || c == t.TSCol:
					rec = append(rec, isoTime(i64(v)))
				case sanitizeColumns[c]:
					rec = append(rec, anon.Text(SanitizeError(txt(v))))
				default:
					rec = append(rec, anon.Text(cell(v)))
				}
			}
			out = append(out, rec)
		}
		name, err := csvFile(dir, t.Table+".csv", header, out)
		if err != nil {
			return files, err
		}
		files = append(files, name)
	}
	if d.Has("fb_transaction") {
		rows, err := d.Rows(ctx, `SELECT tra_id, ip, user_name, isolation, read_only, MIN(ts) first, MAX(ts) last,
			MAX(age_s) age FROM fb_transaction WHERE ts BETWEEN ? AND ? GROUP BY tra_id ORDER BY age DESC LIMIT 1000`, from, to)
		if err != nil {
			return files, err
		}
		var out [][]string
		for _, r := range rows {
			out = append(out, []string{cell(r["tra_id"]), anon.IP(clientAddr(txt(r["ip"]))), txt(r["user_name"]),
				txt(r["isolation"]), cell(r["read_only"]), isoTime(i64(r["first"])), isoTime(i64(r["last"])), cell(r["age"])})
		}
		if len(out) > 0 {
			name, err := csvFile(dir, "mon_transactions_summary.csv",
				[]string{"tra_id", "client", "user", "isolation", "read_only", "first_seen", "last_seen", "max_age_s"}, out)
			if err != nil {
				return files, err
			}
			files = append(files, name)
		}
	}
	if d.Has("fb_statement") {
		rows, err := d.Rows(ctx, `SELECT sql, '' AS object, 0 AS failed, duration_ms, 0 AS reads, 0 AS writes,
			0 AS fetches, plan, ip FROM fb_statement WHERE ts BETWEEN ? AND ?`, from, to)
		if err != nil {
			return files, err
		}
		groups := groupStatements(rows, anon, func(r map[string]any) float64 { return f64(r["duration_ms"]) })
		var out [][]string
		for _, g := range groups {
			out = append(out, []string{g.Kind, g.Object, g.Fingerprint, fmt.Sprint(g.Count), fmt.Sprintf("%g", g.MaxMs),
				fmt.Sprintf("%t", g.FullScan), g.Clients})
		}
		if len(out) > 0 {
			name, err := csvFile(dir, "mon_statements_summary.csv",
				[]string{"stmt_kind", "stmt_object", "stmt_fingerprint", "samples", "max_running_ms", "full_table_scan", "clients"}, out)
			if err != nil {
				return files, err
			}
			files = append(files, name)
		}
	}
	name, err := metricsCSV(ctx, d, dir, "metrics_1m.csv", `SELECT m.module, m.name, m.labels, COALESCE(m.unit, '') unit,
		(p.ts / 60000) * 60000 AS ts, MIN(p.value) mn, AVG(p.value) av, MAX(p.value) mx, COUNT(*) n
		FROM metric m JOIN point p ON p.metric_id = m.id WHERE p.ts BETWEEN ? AND ?
		GROUP BY m.id, (p.ts / 60000) ORDER BY m.name, m.labels, ts`, []any{from, to},
		[]string{"module", "name", "labels", "unit", "minute", "min", "avg", "max", "samples"}, anon, true)
	if err != nil {
		return files, err
	}
	files = append(files, name)
	for i, w := range windows {
		name, err := metricsCSV(ctx, d, dir, fmt.Sprintf("metrics_incident_%d.csv", i+1), `SELECT m.module, m.name, m.labels,
			COALESCE(m.unit, '') unit, p.ts, p.value FROM metric m JOIN point p ON p.metric_id = m.id
			WHERE p.ts BETWEEN ? AND ? ORDER BY m.name, m.labels, p.ts`, []any{w[0], w[1]},
			[]string{"module", "name", "labels", "unit", "ts", "value"}, anon, false)
		if err != nil {
			return files, err
		}
		files = append(files, name)
	}
	return files, nil
}

func tableColumns(r map[string]any) []string {
	var cols []string
	for c := range r {
		if !dropColumns[c] {
			cols = append(cols, c)
		}
	}
	// ts first, then the rest by name: a stable layout
	sort.Slice(cols, func(i, j int) bool {
		if (cols[i] == "ts") != (cols[j] == "ts") {
			return cols[i] == "ts"
		}
		return cols[i] < cols[j]
	})
	return cols
}

func metricsCSV(ctx context.Context, d *Data, dir, name, q string, args []any, header []string, anon *Anonymizer, rollup bool) (string, error) {
	rows, err := d.Rows(ctx, q, args...)
	if err != nil {
		return "", err
	}
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		rec := []string{txt(r["module"]), txt(r["name"]), anon.Text(txt(r["labels"])), txt(r["unit"]), isoTime(i64(r["ts"]))}
		if rollup {
			rec = append(rec, cell(r["mn"]), fmt.Sprintf("%.4g", f64(r["av"])), cell(r["mx"]), cell(r["n"]))
		} else {
			rec = append(rec, cell(r["value"]))
		}
		out = append(out, rec)
	}
	return csvFile(dir, name, header, out)
}

func readme(rep Report, files []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s: files for analysis\n\n", rep.Title)
	fmt.Fprintf(&b, "Generated by fbmon %s. Privacy level `sql_detail: %s`", rep.Version, rep.SQLDetail)
	if rep.Anonymized {
		b.WriteString(", client addresses replaced by PC-1, PC-2, …")
	}
	b.WriteString(".\n\n")
	b.WriteString(`## Files

- ` + "`summary.md`" + `: the report as compact text: verdicts with evidence, system facts, incidents,
  slow statements, disks, network per client, Firebird.
- ` + "`summary.json`" + `: the same, structured.
- ` + "`data/*.csv`" + `: raw rows in the report's range (times in UTC, ISO 8601).

## What is not here

No SQL text, no plans, no parameters: statements are named by ` + "`stmt_kind`" + ` (SELECT, UPDATE,
EXECUTE PROCEDURE …), ` + "`stmt_object`" + ` (only procedures and triggers) and ` + "`stmt_fingerprint`" + `
(a hash of the statement with its values removed: the same statement has the same fingerprint
in every report). Quoted values in error messages are replaced by '?'. The full lock table dumps
and the MON$ snapshots (attachments, transactions, running statements) are not exported; their
summaries are (` + "`mon_*_summary.csv`" + `).

## Data files

`)
	desc := map[string]string{
		"metrics_1m.csv":               "every metric per minute: min, avg, max, samples. labels is JSON (dev, ip, port, resource).",
		"net_stall.csv":                "kind server: the server took duration_ms to answer a request; kind client: the client sent nothing for duration_ms after an answer (think time, kept only around incidents and marks). bytes_before/after: payload sizes around the wait.",
		"net_hist_1m.csv":              "server response time histogram per client and minute: b0 <10 ms, b1 <50, b2 <100, b3 <250, b4 <500, b5 <1 s, b6 <2.5 s, b7 <5 s, b8 <30 s, b9 ≥30 s; count, sum_ms, max_ms, retransmits.",
		"tcp_conn.csv":                 "TCP connections to Firebird per sample: rtt_ms, retransmits, unacked segments, send/receive queues.",
		"fb_trace_event.csv":           "Firebird trace: slow statements, commits/rollbacks over the commit threshold, attach/detach, errors; duration_ms, reads, writes, fetches, marks, records.",
		"fb_probe_slow.csv":            "fb-probe steps (connect, select, insert, commit) over their threshold, on fbmon's own probe database.",
		"fsync_slow.csv":               "single fsync calls of fsync-probe over the threshold.",
		"fb_lock_pending.csv":          "lock owners waiting for a lock, per fb_lock_print sample.",
		"fb_log.csv":                   "firebird.log entries (values removed).",
		"config_change.csv":            "settings as first seen and every change (forced writes, page size, firebird.conf keys, ZFS pool state …).",
		"zfs_txg.csv":                  "every ZFS transaction group: pool, txg, dirty and written bytes, open/quiesce/wait/sync ms; ts = when it finished syncing.",
		"zfs_vdev.csv":                 "ZFS pool devices from zpool status, a row when state or counters change: read/write/checksum errors and slow I/Os since import or zpool clear.",
		"smart_snapshot.csv":           "SMART readings per disk (hourly): model, SMR and why, temperature, power-on hours, load cycles and their rate per hour, reallocated/pending sectors, CRC errors, APM, alerts.",
		"net_outage.csv":               "outages of the configured ping targets (Network page): down after 3 lost rounds in a row, back after 2 answered; target name, address, layer (lan, router, isp, internet), the target it is behind, lost rounds and echoes. ts_end empty: still down.",
		"net_path_change.csv":          "net-path: this machine's link (up/down, speed), its addresses, the default gateway, and the traceroute hops (first one, then each change); old and new value.",
		"truenas_job.csv":              "TrueNAS jobs and pool scrubs/resilvers: start, end, method, description, state; heavy = loads the pools.",
		"disk_info.csv":                "block devices when first seen or changed: disk name and stable ID (watched disks), current device (sdX), model, rotational, size.",
		"incident.csv":                 "incidents: open/close time, summary, triggers (JSON: count, first, last, max, threshold per trigger).",
		"mark.csv":                     "manual marks (e.g. \"hang\" pressed at a client).",
		"run.csv":                      "test runs.",
		"mon_transactions_summary.csv": "transactions seen in MON$TRANSACTIONS: client, user, isolation, first/last seen, max age.",
		"mon_statements_summary.csv":   "statements seen running in MON$STATEMENTS for at least 1 s, by fingerprint: samples, longest running time.",
	}
	for _, f := range files {
		dsc := desc[f]
		if strings.HasPrefix(f, "metrics_incident_") {
			dsc = "every metric point at full detail from 2 min before an incident to 2 min after it (order as in summary.md)."
		}
		if dsc == "" {
			dsc = "module table."
		}
		fmt.Fprintf(&b, "- `data/%s`: %s\n", f, dsc)
	}
	b.WriteString("\nUnits: ms milliseconds, s seconds, /s per second, % percent, MiB mebibytes.\n")
	return b.String()
}
