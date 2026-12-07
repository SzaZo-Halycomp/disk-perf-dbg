package fbtrace

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Event is one parsed trace block.
type Event struct {
	TS     time.Time // server wall time as written in the trace, in UTC (see module: offset)
	Kind   string    // EXECUTE_STATEMENT_FINISH, COMMIT_TRANSACTION, ERROR AT JStatement::execute ...
	Failed bool      // "FAILED <kind>" (also UNAUTHORIZED <kind>)

	Database  string
	AttID     int64
	User      string
	Role      string
	Charset   string
	Protocol  string // TCPv4, TCPv6, XNET, <internal>
	Address   string // client address with port, e.g. 10.0.0.5/50012
	Process   string // remote process path
	PID       int64
	TraID     int64
	Isolation string // CONCURRENCY | WAIT | READ_WRITE ...

	Object         string // procedure, function or trigger name
	StmtID         int64
	SQL            string
	Plan           string
	Params         []string // only when the parser keeps them
	RecordsFetched int64

	DurationMs int64
	Reads      int64
	Writes     int64
	Fetches    int64
	Marks      int64
	Records    int64 // sum of the per-table counters

	ErrorCodes []int64
	ErrorText  string
}

// IP is the client address without its port.
func (e *Event) IP() string {
	if i := strings.LastIndexByte(e.Address, '/'); i > 0 {
		return e.Address[:i]
	}
	return e.Address
}

var (
	reHeader   = regexp.MustCompile(`^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{4}) \(\d+:0x[0-9a-fA-F]+\) (.+?)\s*$`)
	reAtt      = regexp.MustCompile(`^\t(.*) \(ATT_(\d+), ([^,]*), ([^,]*), ([^)]*)\)\s*$`)
	reProcess  = regexp.MustCompile(`^\t([^\t].*):(\d+)\s*$`)
	reTra      = regexp.MustCompile(`^\t\t\(TRA_(\d+), (.*)\)\s*$`)
	reStmt     = regexp.MustCompile(`^Statement (\d+):\s*$`)
	reObject   = regexp.MustCompile(`^(Procedure|Function|Trigger) (.+):\s*$`)
	reParam    = regexp.MustCompile(`^param\d+ = `)
	reFetched  = regexp.MustCompile(`^(\d+) records fetched\s*$`)
	rePerf     = regexp.MustCompile(`^\s+(\d+) ms(.*)$`)
	rePerfPart = regexp.MustCompile(`(\d+) (read|write|fetch|mark)\(`)
	reError    = regexp.MustCompile(`^(\d{9}) : (.*)$`)
	reNumbers  = regexp.MustCompile(`\d+`)
)

const tsLayout = "2006-01-02T15:04:05.0000"

type section int

const (
	secHead  section = iota // context lines after the header
	secBody                 // free lines (object name, params, counters)
	secSQL                  // statement text
	secPlan                 // plan text
	secTable                // per-table counters
)

// Parser turns trace output, fed line by line, into events. A block is
// complete when the next header arrives (or on Flush).
type Parser struct {
	KeepParams bool // store "paramN = ..." lines (off: they may hold patient data)

	cur     *Event
	sec     section
	sql     []string
	plan    []string
	errText []string
}

// Feed adds one line (without its newline) and returns the event it
// completed, if any.
func (p *Parser) Feed(line string) *Event {
	line = strings.TrimRight(line, "\r")
	if m := reHeader.FindStringSubmatch(line); m != nil {
		done := p.Flush()
		ts, err := time.Parse(tsLayout, m[1])
		if err != nil {
			return done
		}
		kind := m[2]
		ev := &Event{TS: ts, Kind: kind}
		for _, prefix := range []string{"FAILED ", "UNAUTHORIZED "} {
			if strings.HasPrefix(kind, prefix) {
				ev.Kind, ev.Failed = strings.TrimPrefix(kind, prefix), true
			}
		}
		p.cur, p.sec = ev, secHead
		return done
	}
	if p.cur == nil {
		return nil // before the first header ("Trace session ID 1 started")
	}
	p.line(line)
	return nil
}

func (p *Parser) line(line string) {
	ev := p.cur
	if p.sec == secHead {
		if m := reAtt.FindStringSubmatch(line); m != nil {
			ev.Database = m[1]
			ev.AttID, _ = strconv.ParseInt(m[2], 10, 64)
			ev.User, ev.Role, _ = strings.Cut(m[3], ":")
			ev.Charset = m[4]
			ev.Protocol, ev.Address, _ = strings.Cut(m[5], ":")
			return
		}
		if m := reTra.FindStringSubmatch(line); m != nil {
			ev.TraID, _ = strconv.ParseInt(m[1], 10, 64)
			ev.Isolation = m[2]
			return
		}
		if ev.AttID != 0 && ev.Process == "" {
			if m := reProcess.FindStringSubmatch(line); m != nil {
				ev.Process = m[1]
				ev.PID, _ = strconv.ParseInt(m[2], 10, 64)
				return
			}
		}
		if strings.HasPrefix(line, "\t") || strings.TrimSpace(line) == "" {
			return // session name of TRACE_INIT and similar
		}
		p.sec = secBody
	}

	switch p.sec {
	case secSQL:
		if strings.HasPrefix(line, "^^^^") {
			p.sec = secPlan
			return
		}
		if !p.endOfText(line) {
			p.sql = append(p.sql, line)
			return
		}
	case secPlan:
		if !p.endOfText(line) {
			p.plan = append(p.plan, line)
			return
		}
	case secTable:
		if strings.TrimSpace(line) == "" {
			p.sec = secBody
			return
		}
		if strings.HasPrefix(line, "****") {
			return
		}
		// "TRC     1     2000": the name is the first field; numbers after it.
		if f := strings.Fields(line); len(f) > 1 {
			for _, n := range reNumbers.FindAllString(strings.Join(f[1:], " "), -1) {
				v, _ := strconv.ParseInt(n, 10, 64)
				ev.Records += v
			}
		}
		return
	}

	// secBody, or the line that ended the SQL or plan text.
	p.sec = secBody
	switch {
	case strings.TrimSpace(line) == "":
	case strings.HasPrefix(line, "-----"):
		// The SQL text follows. "Statement N:" usually comes first, but DDL
		// has only the dashes.
		p.sec = secSQL
	case reStmt.MatchString(line):
		ev.StmtID, _ = strconv.ParseInt(reStmt.FindStringSubmatch(line)[1], 10, 64)
	case reObject.MatchString(line):
		ev.Object = reObject.FindStringSubmatch(line)[2]
	case reParam.MatchString(line):
		if p.KeepParams {
			ev.Params = append(ev.Params, line)
		}
	case reFetched.MatchString(line):
		ev.RecordsFetched, _ = strconv.ParseInt(reFetched.FindStringSubmatch(line)[1], 10, 64)
	case rePerf.MatchString(line):
		m := rePerf.FindStringSubmatch(line)
		ev.DurationMs, _ = strconv.ParseInt(m[1], 10, 64)
		for _, part := range rePerfPart.FindAllStringSubmatch(m[2], -1) {
			v, _ := strconv.ParseInt(part[1], 10, 64)
			switch part[2] {
			case "read":
				ev.Reads = v
			case "write":
				ev.Writes = v
			case "fetch":
				ev.Fetches = v
			case "mark":
				ev.Marks = v
			}
		}
	case strings.HasPrefix(line, "Table ") && strings.Contains(line, "Natural"):
		p.sec = secTable
	case reError.MatchString(line):
		m := reError.FindStringSubmatch(line)
		code, _ := strconv.ParseInt(m[1], 10, 64)
		ev.ErrorCodes = append(ev.ErrorCodes, code)
		p.errText = append(p.errText, strings.TrimSpace(m[2]))
	}
}

// endOfText reports whether line ends a statement's SQL or plan text.
func (p *Parser) endOfText(line string) bool {
	return reFetched.MatchString(line) || rePerf.MatchString(line) || reParam.MatchString(line) ||
		(strings.HasPrefix(line, "Table ") && strings.Contains(line, "Natural"))
}

// Flush returns the event being built, if any.
func (p *Parser) Flush() *Event {
	ev := p.cur
	if ev == nil {
		return nil
	}
	ev.SQL = strings.TrimSpace(strings.Join(p.sql, "\n"))
	ev.Plan = strings.TrimSpace(strings.Join(p.plan, "\n"))
	ev.ErrorText = strings.Join(p.errText, "; ")
	p.cur, p.sql, p.plan, p.errText = nil, nil, nil, nil
	return ev
}

// Pending reports whether a block is waiting for its end.
func (p *Parser) Pending() bool { return p.cur != nil }
