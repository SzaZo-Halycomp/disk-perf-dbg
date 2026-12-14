// Package hostdisk finds the host's disks and names them by a stable ID
// (ADR 005): a /dev/disk/by-id name, which stays when sdX names move after
// a disk is added or removed. The disks, smart and zfs modules and the
// Disks page use it with the watch list in core.DiskWatch.
package hostdisk

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"fbmon/internal/core"
)

// Disk is one whole disk on the host now.
type Disk struct {
	Dev        string   `json:"dev"` // sdX / nvmeXnY now; it can change at the next boot
	ID         string   `json:"id"`  // the stable ID (preferred by-id name)
	IDs        []string `json:"ids"` // every by-id name of the disk
	Model      string   `json:"model"`
	Serial     string   `json:"serial"`
	SizeGB     float64  `json:"size_gb"`
	Rotational int      `json:"rotational"` // 1 HDD, 0 SSD, -1 unknown
	Kind       string   `json:"kind"`       // smartctl -d type: sat (ATA/SATA, also most USB bridges) or nvme
}

// DiskName matches the whole disks fbmon watches.
var DiskName = regexp.MustCompile(`^(sd[a-z]+|nvme\d+n\d+)$`)

// prefer orders by-id kinds: model + serial first (stable, readable); WWNs
// can be generic (some SSDs report 0x…00000000); USB names carry the
// bridge's serial; NVMe EUIs are last.
var prefer = []string{"ata-", "nvme-", "scsi-SATA_", "scsi-", "wwn-", "usb-", "nvme-eui."}

func rank(id string) int {
	for i, p := range prefer {
		if strings.HasPrefix(id, p) && !(p == "nvme-" && strings.HasPrefix(id, "nvme-eui.")) {
			return i
		}
	}
	return len(prefer)
}

// DevDir is the directory with the host's device nodes: dir (default
// /host/dev) when it exists, else the container's own /dev.
func DevDir(dir string) string {
	if dir == "" {
		dir = "/host/dev"
	}
	if _, err := os.Stat(dir); err == nil {
		return dir
	}
	return "/dev"
}

// Scan lists the whole disks in sys/block with their IDs from
// devDir/disk/by-id. Without by-id links (no udev) the ID comes from sysfs
// (wwid, serial), and as a last resort it is "dev-<name>", which is not stable.
func Scan(sys, devDir string) []Disk {
	byDev := map[string][]string{}
	dir := filepath.Join(devDir, "disk", "by-id")
	if ents, err := os.ReadDir(dir); err == nil {
		for _, e := range ents {
			name := e.Name()
			if strings.Contains(name, "-part") {
				continue
			}
			target, err := os.Readlink(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			dev := filepath.Base(target)
			byDev[dev] = append(byDev[dev], name)
		}
	}
	ents, _ := os.ReadDir(filepath.Join(sys, "block"))
	var out []Disk
	for _, e := range ents {
		dev := e.Name()
		if !DiskName.MatchString(dev) {
			continue
		}
		base := filepath.Join(sys, "block", dev)
		d := Disk{Dev: dev, Rotational: -1, Kind: "sat"}
		if strings.HasPrefix(dev, "nvme") {
			d.Kind = "nvme"
		}
		ids := byDev[dev]
		sort.Slice(ids, func(i, j int) bool {
			if ri, rj := rank(ids[i]), rank(ids[j]); ri != rj {
				return ri < rj
			}
			return ids[i] < ids[j]
		})
		d.IDs = ids
		if len(ids) > 0 {
			d.ID = ids[0]
			d.Model, d.Serial = modelSerial(ids[0])
		}
		if d.Model == "" {
			d.Model = readTrim(filepath.Join(base, "device", "model"))
		}
		if d.Serial == "" {
			d.Serial = readTrim(filepath.Join(base, "device", "serial"))
		}
		if d.ID == "" {
			switch w := readTrim(filepath.Join(base, "device", "wwid")); {
			case d.Serial != "":
				d.ID = "serial-" + strings.ReplaceAll(d.Model, " ", "_") + "_" + d.Serial
			case w != "":
				d.ID = "wwid-" + strings.ReplaceAll(w, " ", "_")
			default:
				d.ID = "dev-" + dev
			}
		}
		if v, err := strconv.Atoi(readTrim(filepath.Join(base, "queue", "rotational"))); err == nil {
			d.Rotational = v
		}
		if v, err := strconv.ParseFloat(readTrim(filepath.Join(base, "size")), 64); err == nil {
			d.SizeGB = float64(int64(v*512/1e9*10+0.5)) / 10
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dev < out[j].Dev })
	return out
}

// modelSerial splits ata-<model>_<serial> or nvme-<model>_<serial>.
func modelSerial(id string) (model, serial string) {
	for _, p := range []string{"ata-", "nvme-", "scsi-SATA_"} {
		if rest, ok := strings.CutPrefix(id, p); ok && !strings.HasPrefix(id, "nvme-eui.") {
			if i := strings.LastIndex(rest, "_"); i > 0 {
				return strings.ReplaceAll(rest[:i], "_", " "), rest[i+1:]
			}
		}
	}
	return "", ""
}

// DefaultName is a disk's name until the user gives one: the model and the
// serial's last 4 characters, e.g. "ST8000VX0022-2EJ112 …MEDL".
func DefaultName(d Disk) string {
	model := d.Model
	if model == "" {
		model = "disk"
	}
	if s := d.Serial; s != "" {
		if len(s) > 4 {
			s = "…" + s[len(s)-4:]
		}
		return model + " " + s
	}
	return model + " " + d.Dev
}

// Watched is a watched disk and where it is now.
type Watched struct {
	core.WatchedDisk
	Disk    Disk // empty when missing
	Present bool
}

// Unique reports whether a by-id name names one disk. USB names carry the
// bridge's serial, which every bay of a multi-disk enclosure shares (seen on
// k3s-1: one usb- name for two disks), so they never identify a disk.
func Unique(id string) bool { return !strings.HasPrefix(id, "usb-") }

// matches reports whether a disk has the ID: its own, or another of its
// unique by-id names.
func matches(d Disk, id string) bool {
	return d.ID == id || (Unique(id) && contains(d.IDs, id))
}

// Resolve matches the watch list to the disks found (by any of their unique IDs).
func Resolve(list []core.WatchedDisk, disks []Disk) []Watched {
	out := make([]Watched, 0, len(list))
	for _, w := range list {
		ww := Watched{WatchedDisk: w}
		for _, d := range disks {
			if matches(d, w.ID) {
				ww.Disk, ww.Present = d, true
				break
			}
		}
		out = append(out, ww)
	}
	return out
}

// Watching returns the watched disks present now, by current device name.
// At the first start it saves every disk found as the watch list.
func Watching(w *core.DiskWatch, sys, devDir string) (map[string]Watched, error) {
	disks := Scan(sys, devDir)
	var err error
	if _, saved := w.List(); !saved {
		found := make([]core.WatchedDisk, 0, len(disks))
		for _, d := range disks {
			found = append(found, core.WatchedDisk{ID: d.ID, Name: DefaultName(d)})
		}
		_, err = w.SaveFirst(found)
	}
	list, _ := w.List()
	out := map[string]Watched{}
	for _, ww := range Resolve(list, disks) {
		if ww.Present {
			out[ww.Disk.Dev] = ww
		}
	}
	return out, err
}

// ByID finds the watched disk with a by-id name (e.g. a ZFS vdev's devid,
// "-partN" removed).
func ByID(watching map[string]Watched, id string) (Watched, bool) {
	id = partSuffix.ReplaceAllString(id, "")
	if id == "" || !Unique(id) {
		return Watched{}, false
	}
	for _, w := range watching {
		if matches(w.Disk, id) {
			return w, true
		}
	}
	return Watched{}, false
}

var partSuffix = regexp.MustCompile(`-part\d+$`)

// WholeDisk is the disk of a partition path: /dev/sdc1 → sdc,
// /dev/nvme0n1p2 → nvme0n1; "" when it is none.
func WholeDisk(path string) string {
	name := filepath.Base(path)
	if m := wholeOf.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return ""
}

var wholeOf = regexp.MustCompile(`^(sd[a-z]+|nvme\d+n\d+)(?:p?\d+)?$`)

// DiskOf is the whole disk of a vdev path. A /dev/disk/by-* link (TrueNAS names
// pool members /dev/disk/by-partuuid/<uuid>, without a devid) is followed in
// devDir, the host's /dev: by-partuuid/<uuid> → ../../sdb2 → sdb.
func DiskOf(devDir, path string) string {
	if d := WholeDisk(path); d != "" {
		return d
	}
	rel, ok := strings.CutPrefix(path, "/dev/")
	if !ok || !strings.HasPrefix(rel, "disk/") {
		return ""
	}
	target, err := os.Readlink(filepath.Join(devDir, rel))
	if err != nil {
		return ""
	}
	return WholeDisk(target)
}

func contains(l []string, s string) bool {
	for _, v := range l {
		if v == s {
			return true
		}
	}
	return false
}

func readTrim(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
