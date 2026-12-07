package fbtrace

import (
	"bufio"
	"os"
	"reflect"
	"strings"
	"testing"
)

// parseFile feeds a fixture line by line, like the live stream.
func parseFile(t *testing.T, name string, keepParams bool) []*Event {
	t.Helper()
	f, err := os.Open("../../../testdata/firebird/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p := &Parser{KeepParams: keepParams}
	var out []*Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if ev := p.Feed(sc.Text()); ev != nil {
			out = append(out, ev)
		}
	}
	if ev := p.Flush(); ev != nil {
		out = append(out, ev)
	}
	return out
}

func find(evs []*Event, ok func(*Event) bool) *Event {
	for _, e := range evs {
		if ok(e) {
			return e
		}
	}
	return nil
}

func TestParseRealTrace(t *testing.T) {
	evs := parseFile(t, "trace_fb5.txt", false)
	if len(evs) != 387 { // every header line of the capture
		t.Fatalf("%d events, want 387", len(evs))
	}
	kinds := map[string]int{}
	for _, e := range evs {
		k := e.Kind
		if e.Failed {
			k = "FAILED " + k
		}
		kinds[k]++
	}
	for k, n := range map[string]int{"ATTACH_DATABASE": 5, "DETACH_DATABASE": 5, "COMMIT_TRANSACTION": 72, "START_TRANSACTION": 77, "EXECUTE_STATEMENT_FINISH": 151,
		"ROLLBACK_TRANSACTION": 5, "EXECUTE_PROCEDURE_FINISH": 1, "EXECUTE_TRIGGER_FINISH": 54,
		"FAILED EXECUTE_STATEMENT_FINISH": 3, "ERROR AT JStatement::execute": 3} {
		if kinds[k] != n {
			t.Errorf("%s: %d, want %d", k, kinds[k], n)
		}
	}

	// The lock conflict: waited 3329 ms, then failed.
	lc := find(evs, func(e *Event) bool { return e.Failed && e.DurationMs > 1000 })
	if lc == nil {
		t.Fatal("lock-conflict statement not found")
	}
	want := Event{TS: lc.TS, Kind: "EXECUTE_STATEMENT_FINISH", Failed: true,
		Database: "/var/lib/firebird/data/test.fdb", AttID: 531, User: "SYSDBA", Role: "NONE", Charset: "NONE",
		Protocol: "TCPv4", Address: "127.0.0.1/55606", Process: "/opt/firebird/bin/isql", PID: 4213,
		TraID: 10223, Isolation: "CONCURRENCY | WAIT 3 | READ_WRITE", StmtID: 49824,
		SQL: "UPDATE TRC SET QTY = 9 WHERE ID = 7", Plan: "PLAN (TRC INDEX (RDB$PRIMARY2))",
		DurationMs: 3329, Fetches: 18, Marks: 2, Records: 3}
	if !reflect.DeepEqual(*lc, want) {
		t.Errorf("lock conflict\n got %+v\nwant %+v", *lc, want)
	}
	if lc.IP() != "127.0.0.1" || lc.TS.Format(tsLayout) != "2026-12-07T12:31:58.8800" {
		t.Errorf("ip %q ts %v", lc.IP(), lc.TS)
	}

	errAt := find(evs, func(e *Event) bool { return strings.HasPrefix(e.Kind, "ERROR AT") && e.AttID == 531 })
	if errAt == nil || !reflect.DeepEqual(errAt.ErrorCodes, []int64{335544336, 335544451, 335544878}) ||
		!strings.Contains(errAt.ErrorText, "update conflicts with concurrent update") {
		t.Errorf("error event %+v", errAt)
	}

	proc := find(evs, func(e *Event) bool { return e.Kind == "EXECUTE_PROCEDURE_FINISH" })
	if proc.Object != "TRC_FILL" || proc.DurationMs != 24 || proc.Writes != 3 || proc.Fetches != 10128 ||
		proc.Marks != 4091 || proc.Records != 2000 || proc.Params != nil {
		t.Errorf("procedure %+v", proc)
	}

	trig := find(evs, func(e *Event) bool { return e.Kind == "EXECUTE_TRIGGER_FINISH" })
	if trig.Object != "TRC_BU FOR TRC (BEFORE UPDATE)" {
		t.Errorf("trigger object %q", trig.Object)
	}

	rb := find(evs, func(e *Event) bool { return e.Kind == "ROLLBACK_TRANSACTION" && e.Records == 50 })
	if rb == nil || rb.DurationMs != 6 || rb.Writes != 4 || rb.TraID != 10211 {
		t.Errorf("rollback with 50 backouts: %+v", rb)
	}

	// fbmon's own multi-line MON$ query, with its plan.
	own := find(evs, func(e *Event) bool { return e.StmtID == 49187 })
	if own == nil || own.Process != "/usr/local/bin/fbmon" || own.Plan != "PLAN (A NATURAL)" ||
		own.RecordsFetched != 2 || !strings.HasPrefix(own.SQL, "SELECT a.MON$ATTACHMENT_ID") ||
		!strings.HasSuffix(own.SQL, "WHERE a.MON$ATTACHMENT_ID <> CURRENT_CONNECTION") || strings.Count(own.SQL, "\n") != 5 {
		t.Errorf("own statement %+v", own)
	}

	// DDL: no "Statement N:" line, only dashes.
	ddl := find(evs, func(e *Event) bool { return strings.HasPrefix(e.SQL, "RECREATE TABLE TRC") })
	if ddl == nil || ddl.Reads != 2 || ddl.Fetches != 469 || ddl.Marks != 63 || ddl.DurationMs != 1 {
		t.Errorf("ddl %+v", ddl)
	}

	att := find(evs, func(e *Event) bool { return e.Kind == "ATTACH_DATABASE" && e.AttID == 529 })
	if att == nil || att.Process != "/opt/firebird/bin/isql" || att.PID != 4195 || att.TraID != 0 {
		t.Errorf("attach %+v", att)
	}
	for _, e := range evs {
		if strings.Contains(e.SQL, "param0") || strings.Contains(e.Plan, "param0") {
			t.Fatalf("a parameter leaked into the text: %+v", e)
		}
	}
}

func TestKeepParams(t *testing.T) {
	proc := find(parseFile(t, "trace_fb5.txt", true), func(e *Event) bool { return e.Kind == "EXECUTE_PROCEDURE_FINISH" })
	if !reflect.DeepEqual(proc.Params, []string{`param0 = integer, "2000"`}) {
		t.Errorf("params %q", proc.Params)
	}
}

// TestChunkedFeed: the stream may cut a block anywhere between lines; only
// complete blocks come out, and Pending tells there is one in progress.
func TestChunkedFeed(t *testing.T) {
	p := &Parser{}
	lines := []string{
		"Trace session ID 3 started",
		"2026-12-07T12:31:54.3920 (40:0x7ff615e95b40) ROLLBACK_TRANSACTION",
		"\t/db/x.fdb (ATT_9, PTS:NONE, UTF8, TCPv4:10.1.2.3/5000)",
		"\tC:\\PTS\\pts.exe:812",
		"\t\t(TRA_77, READ_COMMITTED | NO_REC_VERSION | WAIT | READ_WRITE)",
		"      6 ms, 4 write(s)",
	}
	for _, l := range lines {
		if ev := p.Feed(l); ev != nil {
			t.Fatalf("event before its end: %+v", ev)
		}
	}
	if !p.Pending() {
		t.Fatal("no pending block")
	}
	// the live stream keeps trailing spaces on error lines
	p.Feed("335544336 : deadlock ")
	ev := p.Feed("2026-12-07T12:31:55.0000 (40:0x7ff615e95b40) DETACH_DATABASE")
	if ev != nil && ev.ErrorText != "deadlock" {
		t.Errorf("error text %q", ev.ErrorText)
	}
	if ev == nil || ev.Process != `C:\PTS\pts.exe` || ev.PID != 812 || ev.IP() != "10.1.2.3" || ev.User != "PTS" ||
		ev.Writes != 4 || ev.TraID != 77 {
		t.Fatalf("event %+v", ev)
	}
}
