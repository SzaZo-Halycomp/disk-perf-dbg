// Package smart reads the watched disks' SMART data with smartctl (SPEC §5.2,
// ADR 005: disks by stable ID, through the host's /dev mounted read-only):
// model, SMR flag, temperature, power-on hours, load cycles (and their rate
// per hour), reallocated and pending sectors, CRC errors and the APM level.
// A disk in standby is left asleep (smartctl -n standby). smartctl only
// reads (-i -A -g apm); it never starts a self-test or changes a setting.
package smart

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/hostdisk"
	"fbmon/internal/store"
)

// LoadCycleAlertPerH: more load cycles per hour than this is an alert
// (SPEC §5.2; head parking wears disks and stalls I/O while they unpark).
const LoadCycleAlertPerH = 20

// minRateHours: the load-cycle rate needs this much time between snapshots.
const minRateHours = 0.25

const runTimeout = 30 * time.Second

// Module is the smart module.
type Module struct {
	sys, dev  string
	watch     *core.DiskWatch
	smartctl  string
	run       func(ctx context.Context, path, kind string) ([]byte, error) // tests replace it
	env       core.ModuleEnv
	prev      map[string]prevSnap // by disk ID
	lastAlert map[string]string   // by disk ID
	kind      map[string]string   // by disk ID: the smartctl -d type that worked
}

type prevSnap struct {
	ts                     int64
	loadCycles, realloc, p int64 // -1 = unknown
}

// New returns the smart module.
func New(cfg *core.Config) *Module {
	mc, _ := cfg.Module("smart")
	m := &Module{sys: cfg.Host.Sys, dev: mc.String("dev_dir", cfg.Disks.DevDir), watch: cfg.Watch,
		smartctl: mc.String("smartctl", "smartctl")}
	m.run = m.runSmartctl
	return m
}

func (*Module) Name() string  { return "smart" }
func (*Module) Group() string { return "storage" }

var eventTables = []store.EventTable{{
	ID: "smart", Title: "SMART", Table: "smart_snapshot", TSCol: "ts", Retention: store.RetainLong,
	Columns: []store.EventColumn{
		{Name: "ts", Title: "Read", Type: "time"},
		{Name: "name", Title: "Disk", Type: "text"},
		{Name: "dev", Title: "Device", Type: "text"},
		{Name: "state", Title: "State", Type: "text"},
		{Name: "model", Title: "Model", Type: "text"},
		{Name: "family", Title: "Family", Type: "text"},
		{Name: "smr", Title: "SMR", Type: "number"},
		{Name: "smr_reason", Title: "SMR because", Type: "text"},
		{Name: "rotation", Title: "RPM", Type: "number"},
		{Name: "temp", Title: "°C", Type: "number"},
		{Name: "poh", Title: "Power-on h", Type: "number"},
		{Name: "load_cycles", Title: "Load cycles", Type: "number"},
		{Name: "load_cycles_h", Title: "Load cycles/h", Type: "number"},
		{Name: "realloc", Title: "Reallocated", Type: "number"},
		{Name: "pending", Title: "Pending", Type: "number"},
		{Name: "crc", Title: "CRC errors", Type: "number"},
		{Name: "apm", Title: "APM", Type: "text"},
		{Name: "alert", Title: "Alert", Type: "text"},
		{Name: "message", Title: "Message", Type: "text"},
	},
}}

func (*Module) Describe() core.ModuleInfo {
	const lbl = "label disk (the watched disk's name)"
	return core.ModuleInfo{
		Title: "SMART",
		Description: "smartctl -i -A per disk (hourly): model, SMR detection, temperature, power-on hours, " +
			"load cycles per hour, reallocated/pending sectors, CRC errors, APM. Disks in standby are not woken.",
		Metrics: []core.MetricInfo{
			{Name: "smart.temp_c", Unit: "°C", Description: lbl},
			{Name: "smart.load_cycles_per_h", Unit: "/h", Description: lbl},
			{Name: "smart.realloc", Description: lbl}, {Name: "smart.pending", Description: lbl},
			{Name: "smart.crc", Description: lbl},
		},
		EventTables:     eventTables,
		DefaultLight:    time.Hour,
		DefaultDetailed: time.Hour,
	}
}

func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE smart_snapshot (ts INTEGER NOT NULL, dev TEXT NOT NULL, state TEXT, model TEXT, family TEXT,
			smr INTEGER, smr_reason TEXT, rotation INTEGER, temp REAL, poh INTEGER, load_cycles INTEGER,
			load_cycles_h REAL, realloc INTEGER, pending INTEGER, crc INTEGER, apm TEXT, alert TEXT, message TEXT,
			run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX smart_snapshot_ts ON smart_snapshot(ts)`,
		`ALTER TABLE smart_snapshot ADD COLUMN disk_id TEXT`,
		`ALTER TABLE smart_snapshot ADD COLUMN name TEXT`,
	}
}

func (m *Module) Check(context.Context) core.PrereqResult {
	if _, err := exec.LookPath(m.smartctl); err != nil {
		return core.Unavailable(fmt.Sprintf("smartctl not found (%v)", err))
	}
	if len(hostdisk.Scan(m.sys, hostdisk.DevDir(m.dev))) == 0 {
		return core.Unavailable(fmt.Sprintf("no disks in %s/block", m.sys))
	}
	return core.Available()
}

func (m *Module) Start(ctx context.Context, env core.ModuleEnv) error {
	m.env = env
	m.prev = map[string]prevSnap{}
	m.lastAlert = map[string]string{}
	m.kind = map[string]string{}
	// the last snapshot per disk, so the load-cycle rate survives a restart
	// (by disk ID: an sdX may be another disk after a reboot)
	rows, err := env.Store.DB().QueryContext(ctx, `SELECT s.disk_id, s.ts, COALESCE(s.load_cycles, -1),
		COALESCE(s.realloc, -1), COALESCE(s.pending, -1) FROM smart_snapshot s WHERE s.state = 'ok' AND s.disk_id IS NOT NULL
		AND s.ts = (SELECT MAX(ts) FROM smart_snapshot WHERE disk_id = s.disk_id AND state = 'ok')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var dev string
		var p prevSnap
		if err := rows.Scan(&dev, &p.ts, &p.loadCycles, &p.realloc, &p.p); err != nil {
			return err
		}
		m.prev[dev] = p
	}
	return rows.Err()
}

func (*Module) Stop(context.Context) error { return nil }

// runSmartctl reads one disk. kind is the -d type: smartctl guesses it from
// a /dev/sdX path only, and the disks are under the host's /dev mount.
func (m *Module) runSmartctl(ctx context.Context, path, kind string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, m.smartctl, "-j", "-d", kind, "-i", "-A", "-g", "apm", "-n", "standby", path).Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(out) > 0 {
		err = nil // smartctl's exit status is a bit mask; the JSON says what happened
	}
	return out, err
}

func (m *Module) Collect(ctx context.Context, _ core.Profile) error {
	now := m.env.Clock.Now()
	ts := now.UnixMilli()
	watching, err := hostdisk.Watching(m.watch, m.sys, hostdisk.DevDir(m.dev))
	if err != nil {
		m.env.Logger.Warn("cannot save the disk watch list", "err", err)
	}
	devs := make([]string, 0, len(watching))
	for d := range watching {
		devs = append(devs, d)
	}
	sort.Strings(devs)
	var snaps []Snapshot
	for _, d := range devs {
		w := watching[d]
		s := m.read(ctx, filepath.Join(hostdisk.DevDir(m.dev), d), w)
		s.Dev, s.ID, s.Name = d, w.ID, w.Name
		if s.State == "ok" {
			zoned, _ := os.ReadFile(filepath.Join(m.sys, "block", d, "queue", "zoned"))
			s.SMR, s.SMRReason = SMR(s.Family, s.Model, string(zoned))
			m.rate(&s, ts)
		}
		snaps = append(snaps, s)
	}
	var runID any
	if id := m.env.Store.ActiveRunID(ctx); id != 0 {
		runID = id
	}
	return m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		for _, s := range snaps {
			lbl := map[string]string{"disk": s.Name}
			add := func(name, unit string, v float64) error {
				return b.Point(store.Point{Module: "smart", Name: name, Unit: unit, Labels: lbl, TS: ts, Value: v})
			}
			if s.State == "ok" {
				for _, p := range []struct {
					name, unit string
					v          *float64
				}{{"smart.temp_c", "°C", s.Temp}, {"smart.load_cycles_per_h", "/h", s.LoadCyclesH},
					{"smart.realloc", "", i2f(s.Realloc)}, {"smart.pending", "", i2f(s.Pending)}, {"smart.crc", "", i2f(s.CRC)}} {
					if p.v != nil {
						if err := add(p.name, p.unit, *p.v); err != nil {
							return err
						}
					}
				}
			}
			if _, err := b.Tx().ExecContext(ctx, `INSERT INTO smart_snapshot(ts, dev, state, model, family, smr, smr_reason,
				rotation, temp, poh, load_cycles, load_cycles_h, realloc, pending, crc, apm, alert, message, run_id, disk_id, name)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ts, s.Dev, s.State, s.Model, s.Family, s.SMR, s.SMRReason, s.Rotation, s.Temp, s.POH, s.LoadCycles,
				s.LoadCyclesH, s.Realloc, s.Pending, s.CRC, s.APM, s.Alert, s.Message, runID, s.ID, s.Name); err != nil {
				return err
			}
		}
		return nil
	})
}

// read runs smartctl with the -d type that worked for the disk before: sat
// (SATA, also behind most USB bridges) first, else scsi (SAS); nvme for NVMe.
func (m *Module) read(ctx context.Context, path string, w hostdisk.Watched) Snapshot {
	kinds := []string{w.Disk.Kind}
	if k, ok := m.kind[w.ID]; ok {
		kinds = []string{k}
	} else if w.Disk.Kind == "sat" {
		kinds = append(kinds, "scsi")
	}
	var s Snapshot
	for _, k := range kinds {
		out, err := m.run(ctx, path, k)
		if err != nil {
			s = Snapshot{State: "error", Message: err.Error()}
			continue
		}
		s = Parse(out)
		if s.State != "error" {
			m.kind[w.ID] = k
			break
		}
	}
	return s
}

// rate fills the load cycles per hour and the alert from the previous
// snapshot of the same disk (by ID).
func (m *Module) rate(s *Snapshot, ts int64) {
	p, ok := m.prev[s.ID]
	var alerts []string
	if ok {
		h := float64(ts-p.ts) / 3.6e6
		if s.LoadCycles != nil && p.loadCycles >= 0 && h >= minRateHours && *s.LoadCycles >= p.loadCycles {
			r := float64(*s.LoadCycles-p.loadCycles) / h
			s.LoadCyclesH = &r
			if r > LoadCycleAlertPerH {
				alerts = append(alerts, fmt.Sprintf("%.0f load cycles/h (> %d)", r, LoadCycleAlertPerH))
			}
		}
		if s.Realloc != nil && p.realloc >= 0 && *s.Realloc > p.realloc {
			alerts = append(alerts, fmt.Sprintf("reallocated sectors %d → %d", p.realloc, *s.Realloc))
		}
		if s.Pending != nil && p.p >= 0 && *s.Pending > p.p {
			alerts = append(alerts, fmt.Sprintf("pending sectors %d → %d", p.p, *s.Pending))
		}
	}
	if len(alerts) > 0 {
		s.Alert = strings.Join(alerts, "; ")
		if m.lastAlert[s.ID] != s.Alert {
			m.env.Logger.Warn("SMART alert", "disk", s.Name, "dev", s.Dev, "model", s.Model, "alert", s.Alert)
		}
	}
	m.lastAlert[s.ID] = s.Alert
	if ok && ts-p.ts < int64(minRateHours*3.6e6) {
		return // keep the older base so frequent reads (incident snapshots) still get a rate
	}
	np := prevSnap{ts: ts, loadCycles: -1, realloc: -1, p: -1}
	if s.LoadCycles != nil {
		np.loadCycles = *s.LoadCycles
	}
	if s.Realloc != nil {
		np.realloc = *s.Realloc
	}
	if s.Pending != nil {
		np.p = *s.Pending
	}
	m.prev[s.ID] = np
}

func i2f(v *int64) *float64 {
	if v == nil {
		return nil
	}
	f := float64(*v)
	return &f
}

// ---- parser ---------------------------------------------------------------------

// Snapshot is one disk's SMART reading. Nil fields were not reported.
type Snapshot struct {
	Dev, State, Message               string // state: ok, standby, error
	ID, Name                          string // the watched disk
	Model, Family                     string
	SMR                               bool
	SMRReason                         string
	Rotation                          *int64
	Temp, LoadCyclesH                 *float64
	POH, LoadCycles, Realloc, Pending *int64
	CRC                               *int64
	APM, Alert                        string
}

type smartJSON struct {
	Smartctl struct {
		ExitStatus int `json:"exit_status"`
		Messages   []struct {
			String   string `json:"string"`
			Severity string `json:"severity"`
		} `json:"messages"`
	} `json:"smartctl"`
	ModelFamily  string `json:"model_family"`
	ModelName    string `json:"model_name"`
	RotationRate *int64 `json:"rotation_rate"`
	Temperature  *struct {
		Current *float64 `json:"current"`
	} `json:"temperature"`
	PowerOnTime *struct {
		Hours *int64 `json:"hours"`
	} `json:"power_on_time"`
	ATAAttrs *struct {
		Table []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
			Raw  struct {
				Value  int64  `json:"value"`
				String string `json:"string"`
			} `json:"raw"`
		} `json:"table"`
	} `json:"ata_smart_attributes"`
	ATAAPM *struct {
		Enabled bool   `json:"enabled"`
		Level   *int64 `json:"level"`
	} `json:"ata_apm"`
	NVMeLog *struct {
		MediaErrors *int64 `json:"media_errors"`
	} `json:"nvme_smart_health_information_log"`
}

// Parse reads smartctl -j output.
func Parse(b []byte) Snapshot {
	var j smartJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return Snapshot{State: "error", Message: "smartctl output: " + err.Error()}
	}
	s := Snapshot{State: "ok", Model: j.ModelName, Family: j.ModelFamily, Rotation: j.RotationRate}
	var msgs []string
	for _, m := range j.Smartctl.Messages {
		msgs = append(msgs, m.String)
		if strings.Contains(strings.ToUpper(m.String), "STANDBY") {
			s.State = "standby"
		}
	}
	s.Message = strings.Join(msgs, "; ")
	if s.State == "ok" && j.ModelName == "" && j.ATAAttrs == nil && j.NVMeLog == nil {
		s.State = "error" // e.g. permission denied: exit status bit 1, no data
		if s.Message == "" {
			s.Message = fmt.Sprintf("smartctl exit status %d", j.Smartctl.ExitStatus)
		}
	}
	if j.Temperature != nil {
		s.Temp = j.Temperature.Current
	}
	if j.PowerOnTime != nil {
		s.POH = j.PowerOnTime.Hours
	}
	if j.ATAAttrs != nil {
		for _, a := range j.ATAAttrs.Table {
			v := rawCount(a.Raw.String, a.Raw.Value)
			switch {
			case a.Name == "Reallocated_Sector_Ct" || a.ID == 5:
				s.Realloc = &v
			case a.Name == "Load_Cycle_Count" || a.ID == 193:
				s.LoadCycles = &v
			case a.Name == "Current_Pending_Sector" || a.ID == 197:
				s.Pending = &v
			case a.Name == "UDMA_CRC_Error_Count" || a.ID == 199:
				s.CRC = &v
			}
		}
	}
	if j.NVMeLog != nil && j.NVMeLog.MediaErrors != nil {
		s.Realloc = j.NVMeLog.MediaErrors
	}
	if j.ATAAPM != nil {
		switch {
		case !j.ATAAPM.Enabled:
			s.APM = "off"
		case j.ATAAPM.Level != nil:
			s.APM = strconv.FormatInt(*j.ATAAPM.Level, 10)
		default:
			s.APM = "on"
		}
	}
	return s
}

// rawCount takes the count from an attribute's raw string ("1296", or
// "0 (Average 0)"): some drives pack more into the raw value's upper bytes.
func rawCount(s string, v int64) int64 {
	if f := strings.Fields(s); len(f) > 0 {
		if n, err := strconv.ParseInt(f[0], 10, 64); err == nil {
			return n
		}
	}
	return v & 0xFFFFFFFF
}
