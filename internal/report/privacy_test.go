package report

import (
	"strings"
	"testing"
)

func TestKindObjectFingerprint(t *testing.T) {
	cases := []struct{ sql, kind, obj string }{
		{"select * from PATIENT where NAME = 'Kovács Anna'", "SELECT", ""},
		{"  /* hint */ WITH x AS (SELECT 1 FROM RDB$DATABASE) SELECT * FROM x", "SELECT", ""},
		{"update or insert into T (A) values (1) matching (A)", "UPDATE OR INSERT", ""},
		{"UPDATE TRC SET QTY = 9 WHERE ID = 12", "UPDATE", ""},
		{"execute procedure GET_MAX_EXAM_CHANGE_ID(12, 'x')", "EXECUTE PROCEDURE", "GET_MAX_EXAM_CHANGE_ID"},
		{"EXECUTE BLOCK AS BEGIN END", "EXECUTE BLOCK", ""},
		{"-- c\ninsert into T values (1)", "INSERT", ""},
		{"SET TRANSACTION READ COMMITTED", "SET TRANSACTION", ""},
		{"RECREATE TABLE X (A INT)", "DDL", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		if k, o := Kind(c.sql), Object(c.sql); k != c.kind || o != c.obj {
			t.Errorf("%q: kind %q object %q", c.sql, k, o)
		}
	}
	a := Fingerprint("SELECT * FROM PATIENT WHERE NAME = 'Kovács Anna' AND ID IN (1, 2, 3)")
	b := Fingerprint("select *  from patient\nwhere name = 'Nagy Béla' and id in (7)")
	if a == "" || a != b || len(a) != 12 {
		t.Errorf("fingerprints %q %q", a, b)
	}
	if a == Fingerprint("SELECT * FROM PATIENT WHERE CITY = 'x'") {
		t.Error("different statements, same fingerprint")
	}
}

func TestSanitizeError(t *testing.T) {
	in := `violation of PRIMARY or UNIQUE KEY constraint "PK_PAT" on table "PATIENT" ; Problematic key value is ("TAJ" = '123456789') ; conversion error from string 'Kovács'`
	out := SanitizeError(in)
	for _, leak := range []string{"123456789", "Kovács"} {
		if strings.Contains(out, leak) {
			t.Errorf("%q leaks %q", out, leak)
		}
	}
	if !strings.Contains(out, `"PK_PAT"`) {
		t.Errorf("constraint name lost: %q", out)
	}
}

func TestAnonymizer(t *testing.T) {
	a := NewAnonymizer(true, []string{"192.168.1.20", "192.168.1.3", "10.0.0.1"})
	if a.IP("10.0.0.1") != "PC-1" || a.IP("192.168.1.3") != "PC-2" || a.IP("192.168.1.20") != "PC-3" {
		t.Errorf("mapping %v", a.Mapping())
	}
	if got := a.Text("client 192.168.1.3 and 192.168.1.30, 192.168.1.20:5000"); got != "client PC-2 and 192.168.1.30, PC-3:5000" {
		t.Errorf("text %q", got)
	}
	off := NewAnonymizer(false, []string{"10.0.0.1"})
	if off.Text("10.0.0.1") != "10.0.0.1" {
		t.Error("disabled anonymizer changed text")
	}
}
