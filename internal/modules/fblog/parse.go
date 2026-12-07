package fblog

import (
	"bytes"
	"regexp"
	"strings"
	"time"
)

// Entry is one firebird.log entry: a "host<TAB>date" line, then the message
// lines indented with a tab.
type Entry struct {
	TS       time.Time
	Host     string
	Message  string
	Severity string // error | warning | info (a guess from the text)
}

var reHeader = regexp.MustCompile(`^(\S+)\t+(\w{3} \w{3} +\d{1,2} \d\d:\d\d:\d\d \d{4})\s*$`)

const dateLayout = "Mon Jan _2 15:04:05 2006"

// ParseLog splits log text into entries; times are read in loc (firebird.log
// has the server's local time without a zone). Lines before the first
// header (the tail of an entry cut by the read window) are skipped.
func ParseLog(text string, loc *time.Location) []Entry {
	var out []Entry
	var cur *Entry
	var msg []string
	done := func() {
		if cur != nil {
			cur.Message = strings.TrimSpace(strings.Join(msg, "\n"))
			cur.Severity = Severity(cur.Message)
			if cur.Message != "" {
				out = append(out, *cur)
			}
		}
		cur, msg = nil, nil
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if m := reHeader.FindStringSubmatch(line); m != nil {
			done()
			ts, err := time.ParseInLocation(dateLayout, strings.Join(strings.Fields(m[2]), " "), loc)
			if err != nil {
				continue
			}
			cur = &Entry{TS: ts, Host: m[1]}
			continue
		}
		if cur != nil {
			msg = append(msg, strings.TrimSpace(line))
		}
	}
	done()
	return out
}

var (
	reError = regexp.MustCompile(`(?i)\berror\b|failed|failure|corrupt|bugcheck|wrong page|consistency check|internal (gds )?software consistency|terminated abnormally|abnormal|cannot|can't|unable|lost|i/o error|inet/inet_error|operating system directive .* failed|out of memory|no space`)
	reWarn  = regexp.MustCompile(`(?i)warning|shutdown|shutting down|deadlock|lock time-?out|connection rejected|too many|exceeded|slow`)
)

// Severity guesses how bad a message is. Sweep, guardian and startup
// messages are info.
func Severity(msg string) string {
	first := msg
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		first = msg[:i]
	}
	switch {
	case reError.MatchString(msg) && !strings.HasPrefix(first, "setsockopt: error setting IPV6_V6ONLY"):
		return "error"
	case reWarn.MatchString(msg):
		return "warning"
	}
	return "info"
}

// NewData returns the part of chunk after anchor (the end of the previous
// read). ok is false when the anchor is not in chunk: the file was rotated,
// truncated, or grew past the read window, so all of chunk is new and some
// lines may have been missed.
func NewData(chunk []byte, anchor []byte) (data []byte, ok bool) {
	if len(anchor) == 0 {
		return chunk, true
	}
	if i := bytes.LastIndex(chunk, anchor); i >= 0 {
		return chunk[i+len(anchor):], true
	}
	return chunk, false
}

// Anchor is what to remember of chunk for the next NewData call.
func Anchor(chunk []byte) []byte {
	const n = 512
	if len(chunk) > n {
		chunk = chunk[len(chunk)-n:]
	}
	return append([]byte(nil), chunk...)
}

// ConfSettings returns the active (uncommented) settings of a firebird.conf.
func ConfSettings(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if i := strings.Index(v, "#"); i >= 0 { // trailing comment
			v = v[:i]
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out
}
