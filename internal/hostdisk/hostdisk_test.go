package hostdisk

import (
	"os"
	"path/filepath"
	"testing"

	"fbmon/internal/core"
)

// fakeHost builds sys/block and dev/disk/by-id like k3s-1's: SATA disks with
// ata- and wwn- names, one behind a USB bridge, an NVMe, a disk without
// udev links, and partitions.
type fakeHost struct{ sys, dev string }

func newHost(t *testing.T) *fakeHost {
	t.Helper()
	h := &fakeHost{sys: t.TempDir(), dev: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(h.dev, "disk", "by-id"), 0o755); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *fakeHost) disk(t *testing.T, dev, model, size string, rot string, ids ...string) {
	t.Helper()
	base := filepath.Join(h.sys, "block", dev)
	for p, v := range map[string]string{"device/model": model, "size": size, "queue/rotational": rot} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(base, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(base, p), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range ids {
		if err := os.Symlink("../../"+dev, filepath.Join(h.dev, "disk", "by-id", id)); err != nil {
			t.Fatal(err)
		}
		_ = os.Symlink("../../"+dev+"1", filepath.Join(h.dev, "disk", "by-id", id+"-part1"))
	}
}

func (h *fakeHost) unplug(t *testing.T, dev string) {
	t.Helper()
	_ = os.RemoveAll(filepath.Join(h.sys, "block", dev))
	ents, _ := os.ReadDir(filepath.Join(h.dev, "disk", "by-id"))
	for _, e := range ents {
		p := filepath.Join(h.dev, "disk", "by-id", e.Name())
		if l, _ := os.Readlink(p); filepath.Base(l) == dev || filepath.Base(l) == dev+"1" {
			_ = os.Remove(p)
		}
	}
}

func TestScanAndNames(t *testing.T) {
	h := newHost(t)
	h.disk(t, "sda", "TOSHIBA DT01ACA0", "976773168", "1", "ata-TOSHIBA_DT01ACA050_26DP10TAS", "wwn-0x5000039fe8c98fa4")
	h.disk(t, "sdb", "SAMSUNG MZ7PD128", "250069680", "0", "wwn-0x5002538500000000", "ata-SAMSUNG_MZ7PD128HCFV-000H1_S1MBNSAG607929")
	h.disk(t, "sdg", "0022-2EJ112", "15628053168", "1", "usb-ST8000VX_0022-2EJ112_000000123AE8-0:0",
		"wwn-0x5000c500af843e96", "ata-ST8000VX0022-2EJ112_ZA19YPD0")
	h.disk(t, "nvme0n1", "Samsung SSD 980", "1953525168", "0", "nvme-eui.002538b111b2c3d4", "nvme-Samsung_SSD_980_1TB_S64ANS0T123456")
	h.disk(t, "sdh", "Virtual disk", "2097152", "1") // no udev links
	h.disk(t, "zd0", "", "100", "0")                 // a zvol: not a disk
	disks := Scan(h.sys, h.dev)
	if len(disks) != 5 {
		t.Fatalf("%d disks: %+v", len(disks), disks)
	}
	by := map[string]Disk{}
	for _, d := range disks {
		by[d.Dev] = d
	}
	for dev, want := range map[string][3]string{
		"sda":     {"ata-TOSHIBA_DT01ACA050_26DP10TAS", "TOSHIBA DT01ACA050 …0TAS", "sat"},
		"sdb":     {"ata-SAMSUNG_MZ7PD128HCFV-000H1_S1MBNSAG607929", "SAMSUNG MZ7PD128HCFV-000H1 …7929", "sat"},
		"sdg":     {"ata-ST8000VX0022-2EJ112_ZA19YPD0", "ST8000VX0022-2EJ112 …YPD0", "sat"},
		"nvme0n1": {"nvme-Samsung_SSD_980_1TB_S64ANS0T123456", "Samsung SSD 980 1TB …3456", "nvme"},
		"sdh":     {"dev-sdh", "Virtual disk sdh", "sat"},
	} {
		d := by[dev]
		if d.ID != want[0] || DefaultName(d) != want[1] || d.Kind != want[2] {
			t.Errorf("%s: id %q name %q kind %q, want %v", dev, d.ID, DefaultName(d), d.Kind, want)
		}
	}
	if d := by["sda"]; d.SizeGB != 500.1 || d.Rotational != 1 || len(d.IDs) != 2 {
		t.Errorf("sda %+v", d)
	}
}

// sdc is unplugged: after a reboot the others move up a letter. The watch
// list follows them by ID, and the unplugged disk is missing, not an error.
func TestWatchingFollowsDisksAcrossNames(t *testing.T) {
	h := newHost(t)
	h.disk(t, "sdc", "ST8000VX0022", "15628053168", "1", "ata-ST8000VX0022-2EJ112_ZA19MEDL")
	h.disk(t, "sdd", "ST8000VX0022", "15628053168", "1", "ata-ST8000VX0022-2EJ112_ZA19YASV")
	w := core.NewDiskWatch(nil)
	var saved []core.WatchedDisk
	w.SetPersist(func(l []core.WatchedDisk) error { saved = l; return nil })
	got, err := Watching(w, h.sys, h.dev)
	if err != nil || len(got) != 2 || len(saved) != 2 {
		t.Fatalf("first start: %v %v saved %v", got, err, saved)
	}
	// the user renames one
	saved[1].Name = "db disk"
	if err := w.Set(saved); err != nil {
		t.Fatal(err)
	}
	h.unplug(t, "sdc")
	h.unplug(t, "sdd")
	h.disk(t, "sdc", "ST8000VX0022", "15628053168", "1", "ata-ST8000VX0022-2EJ112_ZA19YASV") // was sdd
	h.disk(t, "sdd", "NEW DISK", "100", "1", "ata-NEW_DISK_X1")                              // a new disk
	got, _ = Watching(w, h.sys, h.dev)
	if len(got) != 1 || got["sdc"].Name != "db disk" || got["sdc"].ID != "ata-ST8000VX0022-2EJ112_ZA19YASV" {
		t.Fatalf("after the move: %+v", got)
	}
	list, _ := w.List()
	res := Resolve(list, Scan(h.sys, h.dev))
	if res[0].Present || !res[1].Present || res[1].Disk.Dev != "sdc" {
		t.Errorf("resolve %+v", res)
	}
	if len(list) != 2 {
		t.Errorf("a new disk was added to a saved list: %v", list)
	}
	if ww, ok := ByID(got, "ata-ST8000VX0022-2EJ112_ZA19YASV-part1"); !ok || ww.Name != "db disk" {
		t.Errorf("ByID partition %v %v", ww, ok)
	}
}

func TestDevDir(t *testing.T) {
	d := t.TempDir()
	if DevDir(d) != d || DevDir(filepath.Join(d, "nope")) != "/dev" {
		t.Error("DevDir")
	}
}

// Two disks in one USB enclosure share the bridge's usb- name: it must not
// tie a ZFS device to the wrong disk.
func TestUSBNamesAreNotUnique(t *testing.T) {
	h := newHost(t)
	h.disk(t, "sdg", "ST8000VX0022", "100", "1", "ata-ST8000VX0022-2EJ112_ZA19YPD0", "usb-ST8000VX_0022-2EJ112_000000123AE8-0:0")
	w := core.NewDiskWatch(&[]core.WatchedDisk{{ID: "ata-ST8000VX0022-2EJ112_ZA19YPD0", Name: "g"}})
	got, _ := Watching(w, h.sys, h.dev)
	if _, ok := ByID(got, "usb-ST8000VX_0022-2EJ112_000000123AE8-0:0-part1"); ok {
		t.Error("a usb- devid matched a disk")
	}
	if ww, ok := ByID(got, "ata-ST8000VX0022-2EJ112_ZA19YPD0-part1"); !ok || ww.Name != "g" {
		t.Error("ata- devid did not match")
	}
	if _, ok := ByID(got, ""); ok {
		t.Error("empty devid matched")
	}
	for p, want := range map[string]string{"/dev/sdc1": "sdc", "/dev/sdab": "sdab", "/dev/nvme0n1p2": "nvme0n1", "/dev/zd0": "", "": ""} {
		if WholeDisk(p) != want {
			t.Errorf("WholeDisk(%q) = %q", p, WholeDisk(p))
		}
	}
	// TrueNAS: pool members are by-partuuid links and have no devid.
	links := filepath.Join(h.dev, "disk", "by-partuuid")
	if err := os.MkdirAll(links, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../sdg2", filepath.Join(links, "7f2b967d-6c87-47c7-804f-8687d8995ce1")); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{
		"/dev/sdc1": "sdc",
		"/dev/disk/by-partuuid/7f2b967d-6c87-47c7-804f-8687d8995ce1": "sdg",
		"/dev/disk/by-partuuid/missing":                              "",
		"/etc/passwd":                                                "",
		"":                                                           "",
	} {
		if got := DiskOf(h.dev, p); got != want {
			t.Errorf("DiskOf(%q) = %q, want %q", p, got, want)
		}
	}
}
