package report

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"fbmon/internal/store"
)

// recordTables are the module tables a fixture keeps (not the lock dumps:
// large, and no rule reads them).
var recordTables = []string{"net_stall", "net_hist_1m", "tcp_conn", "fb_trace_event", "fb_transaction", "fb_statement",
	"fb_attachment", "fb_lock_pending", "fb_probe_slow", "fsync_slow", "fb_log", "disk_info", "zfs_txg", "smart_snapshot"}

// TestRecordFixture writes testdata/report/<name>.json.gz from a copy of a
// test environment's fbmon.db. It runs only when asked:
//
//	FBMON_RECORD_DB=/path/fbmon.db FBMON_RECORD_FROM=<ms> FBMON_RECORD_TO=<ms>
//	FBMON_RECORD_NAME=disk_throttle FBMON_RECORD_EXPECT=R1
//	FBMON_RECORD_NOTE="..." FBMON_RECORD_CONFIG=/path/fbmon.yaml go test -run TestRecordFixture ./internal/report/
func TestRecordFixture(t *testing.T) {
	dbPath := os.Getenv("FBMON_RECORD_DB")
	if dbPath == "" {
		t.Skip("set FBMON_RECORD_DB and the other FBMON_RECORD_* variables")
	}
	from, _ := strconv.ParseInt(os.Getenv("FBMON_RECORD_FROM"), 10, 64)
	to, _ := strconv.ParseInt(os.Getenv("FBMON_RECORD_TO"), 10, 64)
	name := os.Getenv("FBMON_RECORD_NAME")
	if from <= 0 || to <= from || name == "" {
		t.Fatal("FBMON_RECORD_FROM, _TO and _NAME are required")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	d, err := NewData(ctx, st.DB())
	if err != nil {
		t.Fatal(err)
	}
	fix := fixture{Name: name, Note: os.Getenv("FBMON_RECORD_NOTE"), From: from, To: to,
		Expect: os.Getenv("FBMON_RECORD_EXPECT"), Tables: map[string][]map[string]any{}}
	if p := os.Getenv("FBMON_RECORD_CONFIG"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		fix.Config = string(b)
	}
	rows, err := d.Rows(ctx, `SELECT m.module, m.name, COALESCE(m.unit, '') unit, m.labels, p.ts, p.value
		FROM metric m JOIN point p ON p.metric_id = m.id WHERE p.ts BETWEEN ? AND ? AND m.module <> 'demo'
		ORDER BY m.id, p.ts`, from, to)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		fix.Points = append(fix.Points, []any{r["module"], r["name"], r["unit"], r["labels"], r["ts"], f64(r["value"])})
	}
	for _, table := range recordTables {
		if !d.Has(table) {
			continue
		}
		rows, err := d.Rows(ctx, "SELECT * FROM "+table+" WHERE ts BETWEEN ? AND ?", from, to)
		if err != nil {
			t.Fatal(err)
		}
		fix.Tables[table] = rows
	}
	// the latest setting of each config key before the end
	if rows, err = d.Rows(ctx, `SELECT ts, module, key, old, new FROM config_change c WHERE ts = (SELECT MAX(ts)
		FROM config_change WHERE key = c.key AND ts <= ?)`, to); err == nil {
		fix.Tables["config_change"] = rows
	}
	if fix.Incidents, err = st.ListIncidents(ctx, from, to, 0); err != nil {
		t.Fatal(err)
	}
	if fix.Marks, err = st.ListMarks(ctx, from, to); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join("..", "..", "testdata", "report", name+".json.gz")
	fh, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	zw := gzip.NewWriter(fh)
	enc := json.NewEncoder(zw)
	if err := enc.Encode(fix); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := fh.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s: %d points, tables %v", out, len(fix.Points), tableSizes(fix.Tables))
}

func tableSizes(m map[string][]map[string]any) string {
	var parts []string
	for k, v := range m {
		parts = append(parts, k+"="+strconv.Itoa(len(v)))
	}
	return strings.Join(parts, " ")
}
