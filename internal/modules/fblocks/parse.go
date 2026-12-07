package fblocks

import (
	"bufio"
	"regexp"
	"strconv"
	"strings"
)

// Header holds the LOCK_HEADER BLOCK counters. The counters are cumulative
// since the lock table was created (Created changes when it is re-created).
type Header struct {
	Created       string
	Enqs          int64
	Converts      int64
	Rejects       int64
	Blocks        int64
	DeadlockScans int64
	Deadlocks     int64
	Acquires      int64
	AcquireBlocks int64
	MutexWaitPct  float64 // since creation, as printed
	Owners        int
}

// Owner is one OWNER BLOCK.
type Owner struct {
	ID       string
	Type     int
	PID      int64
	Alive    bool
	ThreadID int64
	Flags    string
	Requests int
	Pending  int
}

// Print is a parsed fb_lock_print -o output.
type Print struct {
	Header Header
	Owners []Owner
}

// PendingOwners returns the owners waiting for a lock.
func (p Print) PendingOwners() []Owner {
	var out []Owner
	for _, o := range p.Owners {
		if o.Pending > 0 {
			out = append(out, o)
		}
	}
	return out
}

var (
	rePair    = regexp.MustCompile(`([A-Za-z][A-Za-z ]*?):\s+(\d+(?:\.\d+)?)`)
	reCreated = regexp.MustCompile(`Creation timestamp: (.+?)\s*$`)
	reCount   = regexp.MustCompile(`^(\w[\w ]*?) \((\d+)\):`)
	reProcess = regexp.MustCompile(`Process id:\s+(\d+) \((\w+)\), Thread id:\s+(\d+)`)
	reOwnerID = regexp.MustCompile(`Owner id:\s+(\d+), Type:\s+(\d+)`)
	reFlags   = regexp.MustCompile(`^Flags: (0x[0-9a-fA-F]+)\s*(.*?)\s*$`)
)

// Parse reads fb_lock_print output (-o or -a; sections other than the
// header and owner blocks are skipped).
func Parse(out string) (Print, bool) {
	var p Print
	var cur *Owner
	section := ""
	sawHeader := false
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		raw := sc.Text()
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(raw, "\t") && line != "" {
			// a section title: LOCK_HEADER BLOCK, OWNER BLOCK 78400, LOCK BLOCK ...
			if cur != nil {
				p.Owners = append(p.Owners, *cur)
				cur = nil
			}
			switch {
			case strings.HasPrefix(line, "LOCK_HEADER BLOCK"):
				section, sawHeader = "header", true
			case strings.HasPrefix(line, "OWNER BLOCK"):
				section, cur = "owner", &Owner{}
			default:
				section = ""
			}
			continue
		}
		switch section {
		case "header":
			headerLine(&p.Header, line)
		case "owner":
			ownerLine(cur, line)
		}
	}
	if cur != nil {
		p.Owners = append(p.Owners, *cur)
	}
	return p, sawHeader
}

func headerLine(h *Header, line string) {
	if m := reCreated.FindStringSubmatch(line); m != nil {
		h.Created = m[1]
	}
	if m := reCount.FindStringSubmatch(line); m != nil && m[1] == "Owners" {
		h.Owners, _ = strconv.Atoi(m[2])
		return
	}
	for _, m := range rePair.FindAllStringSubmatch(line, -1) {
		v, _ := strconv.ParseFloat(m[2], 64)
		n := int64(v)
		switch m[1] {
		case "Enqs":
			h.Enqs = n
		case "Converts":
			h.Converts = n
		case "Rejects":
			h.Rejects = n
		case "Blocks":
			h.Blocks = n
		case "Deadlock scans":
			h.DeadlockScans = n
		case "Deadlocks":
			h.Deadlocks = n
		case "Acquires":
			h.Acquires = n
		case "Acquire blocks":
			h.AcquireBlocks = n
		case "Mutex wait":
			h.MutexWaitPct = v
		}
	}
}

func ownerLine(o *Owner, line string) {
	if m := reOwnerID.FindStringSubmatch(line); m != nil {
		o.ID = m[1]
		o.Type, _ = strconv.Atoi(m[2])
	}
	if m := reProcess.FindStringSubmatch(line); m != nil {
		o.PID, _ = strconv.ParseInt(m[1], 10, 64)
		o.Alive = m[2] == "Alive"
		o.ThreadID, _ = strconv.ParseInt(m[3], 10, 64)
	}
	if m := reFlags.FindStringSubmatch(line); m != nil {
		o.Flags = strings.TrimSpace(m[1] + " " + m[2])
	}
	if m := reCount.FindStringSubmatch(line); m != nil {
		n, _ := strconv.Atoi(m[2])
		switch m[1] {
		case "Requests":
			o.Requests = n
		case "Pending":
			o.Pending = n
		}
	}
}
