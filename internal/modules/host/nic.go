package host

// Network interface throughput against link speed: a copy that fills a
// 1 Gbit/s link makes everything else on it wait, and no latency module
// says why. Physical interfaces and bonds only (not bridges, veths, lo).

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type nicCounters struct {
	rxBytes, txBytes, drops uint64
}

// readNetDev parses /proc/<pid>/net/dev.
func readNetDev(path string) (map[string]nicCounters, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]nicCounters{}
	sc := bufio.NewScanner(f)
	for n := 0; sc.Scan(); n++ {
		if n < 2 {
			continue // two header lines
		}
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		fl := strings.Fields(rest)
		if len(fl) < 16 {
			return nil, fmt.Errorf("%s: %d fields for %s", path, len(fl), strings.TrimSpace(name))
		}
		v := make([]uint64, 16)
		for i := range v {
			v[i], _ = strconv.ParseUint(fl[i], 10, 64)
		}
		// receive: bytes packets errs drop …; transmit from field 8: bytes packets errs drop …
		out[strings.TrimSpace(name)] = nicCounters{rxBytes: v[0], txBytes: v[8], drops: v[3] + v[11]}
	}
	return out, sc.Err()
}

// nicSpeed returns an interface's link speed in Mbit/s, and whether it is
// physical (has a device) or a bond. Speed is 0 when unknown (link down,
// virtual NICs report -1).
func nicSpeed(sys, name string) (mbit float64, measured bool) {
	dir := filepath.Join(sys, "class", "net", name)
	_, errDev := os.Stat(filepath.Join(dir, "device"))
	_, errBond := os.Stat(filepath.Join(dir, "bonding"))
	if errDev != nil && errBond != nil {
		return 0, false
	}
	b, err := os.ReadFile(filepath.Join(dir, "speed"))
	if err != nil {
		return 0, true
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil || v <= 0 {
		return 0, true
	}
	return v, true
}

// netDevPath is the host's net/dev: pid 1's network namespace, so it is the
// host's even when fbmon does not run with the host network.
func netDevPath(proc string) string {
	p := filepath.Join(proc, "1", "net", "dev")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return filepath.Join(proc, "net", "dev")
}
