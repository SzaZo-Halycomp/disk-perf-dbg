package report

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// SPEC §7.4, sql_detail none: a statement is named by its kind, the object
// for procedures and triggers, and a fingerprint of its normalized text.
// No SQL text, plan or parameter leaves fbmon in a report.

var (
	reBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	reLineComment  = regexp.MustCompile(`--[^\n]*`)
	reString       = regexp.MustCompile(`'(?:[^']|'')*'`)
	reNumber       = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:[eE][-+]?\d+)?\b`)
	reHexLit       = regexp.MustCompile(`(?i)\bx'[0-9a-f]*'`)
	reSpace        = regexp.MustCompile(`\s+`)
	reInList       = regexp.MustCompile(`\(\s*\?(?:\s*,\s*\?)*\s*\)`)
	reIdent        = regexp.MustCompile(`^"?([A-Za-z_$][A-Za-z0-9_$]*)"?`)
)

// Normalize strips comments and literals from sql and collapses white space:
// the same statement with other values gives the same text.
func Normalize(sql string) string {
	s := reBlockComment.ReplaceAllString(sql, " ")
	s = reLineComment.ReplaceAllString(s, " ")
	s = reHexLit.ReplaceAllString(s, "?")
	s = reString.ReplaceAllString(s, "?")
	s = reNumber.ReplaceAllString(s, "?")
	s = reInList.ReplaceAllString(s, "(?)")
	s = reSpace.ReplaceAllString(strings.TrimSpace(s), " ")
	return strings.ToUpper(s)
}

// Fingerprint is a short stable hash of the normalized statement.
func Fingerprint(sql string) string {
	if strings.TrimSpace(sql) == "" {
		return ""
	}
	h := sha256.Sum256([]byte(Normalize(sql)))
	return hex.EncodeToString(h[:6])
}

// Kind is the statement kind: SELECT, INSERT, UPDATE, DELETE, MERGE,
// UPDATE OR INSERT, EXECUTE PROCEDURE, EXECUTE BLOCK, COMMIT, … or OTHER.
func Kind(sql string) string {
	w := strings.Fields(Normalize(sql))
	if len(w) == 0 {
		return ""
	}
	two := func() string {
		if len(w) > 1 {
			return w[0] + " " + w[1]
		}
		return w[0]
	}
	switch w[0] {
	case "SELECT", "INSERT", "DELETE", "MERGE", "COMMIT", "ROLLBACK", "SAVEPOINT", "RELEASE", "GRANT", "REVOKE":
		return w[0]
	case "WITH":
		return "SELECT"
	case "UPDATE":
		if len(w) > 2 && w[1] == "OR" && w[2] == "INSERT" {
			return "UPDATE OR INSERT"
		}
		return "UPDATE"
	case "EXECUTE":
		if len(w) > 1 && (w[1] == "PROCEDURE" || w[1] == "BLOCK" || w[1] == "STATEMENT") {
			return two()
		}
		return "EXECUTE"
	case "SET":
		return two()
	case "CREATE", "ALTER", "DROP", "RECREATE":
		return "DDL"
	}
	return "OTHER"
}

// Object is the procedure name of EXECUTE PROCEDURE, or of SELECT … FROM a
// selectable procedure called with arguments; "" otherwise. Table names are
// not reported.
func Object(sql string) string {
	n := Normalize(sql)
	if rest, ok := strings.CutPrefix(n, "EXECUTE PROCEDURE "); ok {
		if m := reIdent.FindStringSubmatch(rest); m != nil {
			return m[1]
		}
	}
	return ""
}

var (
	reKeyValue = regexp.MustCompile(`(?i)(Problematic key value is )\([^)]*\)`)
	reColValue = regexp.MustCompile(`(?i)value "[^"]*"`)
)

// SanitizeError removes values from a Firebird error message: quoted
// strings and the key values of constraint violations. Object names,
// error codes and transaction numbers stay.
func SanitizeError(msg string) string {
	s := reString.ReplaceAllString(msg, "'?'")
	s = reKeyValue.ReplaceAllString(s, "${1}(?)")
	s = reColValue.ReplaceAllString(s, `value "?"`)
	return s
}

// Anonymizer maps client IP addresses to PC-1, PC-2, … (SPEC §7.4,
// report.anonymize_clients). A disabled one returns its input.
type Anonymizer struct {
	on  bool
	ips map[string]string
}

var reIPv4 = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)

// NewAnonymizer numbers the client addresses in sorted order, so the same
// set gives the same names.
func NewAnonymizer(on bool, clients []string) *Anonymizer {
	a := &Anonymizer{on: on, ips: map[string]string{}}
	if !on {
		return a
	}
	cl := append([]string(nil), clients...)
	sort.Slice(cl, func(i, j int) bool { return ipLess(cl[i], cl[j]) })
	n := 0
	for _, ip := range cl {
		if ip == "" || a.ips[ip] != "" {
			continue
		}
		n++
		a.ips[ip] = "PC-" + strconv.Itoa(n)
	}
	return a
}

func ipLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	if len(pa) == 4 && len(pb) == 4 {
		for i := range 4 {
			x, _ := strconv.Atoi(pa[i])
			y, _ := strconv.Atoi(pb[i])
			if x != y {
				return x < y
			}
		}
		return false
	}
	return a < b
}

// On reports whether addresses are replaced.
func (a *Anonymizer) On() bool { return a.on }

// Mapping returns address → name (kept only locally).
func (a *Anonymizer) Mapping() map[string]string { return a.ips }

// IP returns the name of a client address.
func (a *Anonymizer) IP(ip string) string {
	if !a.on {
		return ip
	}
	if n, ok := a.ips[ip]; ok {
		return n
	}
	return ip
}

// Text replaces every known client address in s.
func (a *Anonymizer) Text(s string) string {
	if !a.on || len(a.ips) == 0 {
		return s
	}
	s = reIPv4.ReplaceAllStringFunc(s, func(ip string) string {
		if n, ok := a.ips[ip]; ok {
			return n
		}
		return ip
	})
	for ip, n := range a.ips { // IPv6 clients
		if strings.Contains(ip, ":") {
			s = strings.ReplaceAll(s, ip, n)
		}
	}
	return s
}
