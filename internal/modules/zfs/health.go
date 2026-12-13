package zfs

// Pool health from `zpool status -j` (needs the zpool binary in the image and
// /dev/zfs; ADR 004): pool state, per-device read/write/checksum errors and
// slow I/Os, and the last scrub or resilver. The kstats have none of these.
// And the write throttle from the dmu_tx kstat.

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// healthEvery is how often zpool status runs: error counters move slowly,
// and the command walks every pool.
const healthEvery = time.Minute

const zpoolTimeout = 15 * time.Second

// msgHostID is the status zpool reports in a container without the host's
// /etc/hostid: true of the container, not of the pool.
const msgHostID = "ZFS-8000-EY"

// PoolHealth is one pool from zpool status.
type PoolHealth struct {
	Name, State string
	Status      string // zpool's status line, "" when healthy
	MsgID       string
	Scan        Scan
	Vdevs       []Vdev // leaves, and inner vdevs that are not ONLINE
}

// Scan is a pool's last (or running) scrub or resilver.
type Scan struct {
	Function, State   string // SCRUB|RESILVER, SCANNING|FINISHED|CANCELED
	Start, End        int64  // epoch ms
	Repaired, Errors  uint64 // bytes repaired, unrepairable errors
	Examined, ToCheck uint64
}

// Summary is the scan in words, e.g. "scrub finished 2026-12-13 01:29 UTC:
// repaired 176 KiB, 0 errors".
func (s Scan) Summary() string {
	if s.Function == "" {
		return ""
	}
	fn := strings.ToLower(s.Function)
	switch s.State {
	case "SCANNING":
		pct := 0.0
		if s.ToCheck > 0 {
			pct = 100 * float64(s.Examined) / float64(s.ToCheck)
		}
		return fmt.Sprintf("%s running since %s (%.0f %%)", fn, utc(s.Start), pct)
	case "FINISHED":
		return fmt.Sprintf("%s finished %s: repaired %s, %d errors", fn, utc(s.End), bytesText(s.Repaired), s.Errors)
	default:
		return fmt.Sprintf("%s %s %s", fn, strings.ToLower(s.State), utc(s.End))
	}
}

// Vdev is one device of a pool with its error counters (since import or
// the last zpool clear).
type Vdev struct {
	Name, Type, State             string
	Devid                         string // by-id name of a disk (with -partN) when imported, "" for others
	Path                          string // the device now, e.g. /dev/sdc1
	Leaf                          bool
	Read, Write, Checksum, SlowIO uint64
}

// Errors is read + write + checksum errors.
func (v Vdev) Errors() uint64 { return v.Read + v.Write + v.Checksum }

// num reads a JSON number that zpool prints as a number (--json-int) or as
// a string.
type num uint64

func (n *num) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" || s == "-" {
		*n = 0
		return nil
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return nil // a value zpool does not print as a count: ignore
	}
	*n = num(v)
	return nil
}

type jsonVdev struct {
	Name     string              `json:"name"`
	Devid    string              `json:"devid"`
	Path     string              `json:"path"`
	Type     string              `json:"vdev_type"`
	State    string              `json:"state"`
	Read     num                 `json:"read_errors"`
	Write    num                 `json:"write_errors"`
	Checksum num                 `json:"checksum_errors"`
	SlowIOs  num                 `json:"slow_ios"`
	Vdevs    map[string]jsonVdev `json:"vdevs"`
}

type jsonPool struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Status string `json:"status"`
	MsgID  string `json:"msgid"`
	Scan   *struct {
		Function  string `json:"function"`
		State     string `json:"state"`
		Start     num    `json:"start_time"`
		End       num    `json:"end_time"`
		Processed num    `json:"processed"`
		Errors    num    `json:"errors"`
		Examined  num    `json:"examined"`
		ToExamine num    `json:"to_examine"`
	} `json:"scan_stats"`
	Vdevs   map[string]jsonVdev `json:"vdevs"`
	Logs    map[string]jsonVdev `json:"logs"`
	Spares  map[string]jsonVdev `json:"spares"`
	L2cache map[string]jsonVdev `json:"l2cache"`
	Special map[string]jsonVdev `json:"special"`
	Dedup   map[string]jsonVdev `json:"dedup"`
}

// ParseZpoolStatus parses `zpool status -j --json-int -p`.
func ParseZpoolStatus(b []byte) ([]PoolHealth, error) {
	var doc struct {
		Pools map[string]jsonPool `json:"pools"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("zpool status: %w", err)
	}
	var out []PoolHealth
	for name, p := range doc.Pools {
		ph := PoolHealth{Name: name, State: p.State, MsgID: p.MsgID}
		if p.MsgID != msgHostID {
			ph.Status = firstLine(p.Status)
		} else {
			ph.MsgID = ""
		}
		if s := p.Scan; s != nil {
			ph.Scan = Scan{Function: s.Function, State: s.State, Start: int64(s.Start) * 1000, End: int64(s.End) * 1000,
				Repaired: uint64(s.Processed), Errors: uint64(s.Errors), Examined: uint64(s.Examined), ToCheck: uint64(s.ToExamine)}
		}
		for _, m := range []map[string]jsonVdev{p.Vdevs, p.Logs, p.Spares, p.L2cache, p.Special, p.Dedup} {
			for _, v := range sorted(m) {
				walk(v, name, &ph.Vdevs)
			}
		}
		out = append(out, ph)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// walk collects the leaves and every inner vdev that is not ONLINE; the
// pool's root vdev (named like the pool) only when it is not ONLINE.
func walk(v jsonVdev, pool string, out *[]Vdev) {
	leaf := len(v.Vdevs) == 0
	if leaf || (v.State != "" && v.State != "ONLINE") {
		*out = append(*out, Vdev{Name: v.Name, Type: v.Type, State: v.State, Leaf: leaf, Devid: v.Devid, Path: v.Path,
			Read: uint64(v.Read), Write: uint64(v.Write), Checksum: uint64(v.Checksum), SlowIO: uint64(v.SlowIOs)})
	}
	for _, c := range sorted(v.Vdevs) {
		walk(c, pool, out)
	}
}

func sorted(m map[string]jsonVdev) []jsonVdev {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]jsonVdev, len(keys))
	for i, k := range keys {
		out[i] = m[k]
	}
	return out
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(s)
}

func utc(ms int64) string {
	if ms == 0 {
		return "?"
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 UTC")
}

func bytesText(b uint64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.0f KiB", float64(b)/(1<<10))
	}
	return fmt.Sprintf("%d B", b)
}

// runZpool runs zpool status as JSON.
func runZpool(ctx context.Context, bin string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, zpoolTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "status", "-j", "--json-int", "-p").Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("zpool status: %s", firstLine(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("zpool status: %w", err)
	}
	return out, nil
}

// dmuTx is the write throttle counters of the dmu_tx kstat.
type dmuTx struct{ delay, throttle, overMax uint64 }

func readDmuTx(path string) (dmuTx, error) {
	kv, err := readKstat(path)
	if err != nil {
		return dmuTx{}, err
	}
	return dmuTx{delay: kv["dmu_tx_dirty_delay"], throttle: kv["dmu_tx_dirty_throttle"], overMax: kv["dmu_tx_dirty_over_max"]}, nil
}
