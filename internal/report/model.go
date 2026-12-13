package report

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"fbmon/internal/store"
)

// Report is everything a report shows (SPEC §7.5). It is built once and
// rendered as report.html, ai/summary.md and ai/summary.json; all text in
// it already follows the privacy level.
type Report struct {
	Title      string        `json:"title"`
	Name       string        `json:"name"`
	Generated  int64         `json:"generated_at"`
	Version    string        `json:"fbmon_version"`
	TimeZone   string        `json:"time_zone"`
	SQLDetail  string        `json:"sql_detail"`
	Anonymized bool          `json:"clients_anonymized"`
	Scope      Scope         `json:"scope"`
	Run        *store.Run    `json:"run,omitempty"`
	Top        *Verdict      `json:"top_verdict"`
	Verdicts   []Verdict     `json:"verdicts"`
	System     System        `json:"system"`
	Incidents  []IncidentRep `json:"incidents"`
	Statements []StmtRow     `json:"slow_statements"`
	Running    []StmtRow     `json:"long_running_statements"`
	Commits    CommitStats   `json:"commits"`
	Disks      []DiskRow     `json:"disks"`
	Fsync      Stat          `json:"fsync_p95_ms"`
	FsyncSlow  int           `json:"fsync_slow_events"`
	PSIIO      Stat          `json:"psi_io_full_pct"`
	Clients    []ClientRow   `json:"network_per_client"`
	Firebird   FirebirdRep   `json:"firebird"`
	Platform   PlatformRep   `json:"platform"`
	Modules    []ModuleRow   `json:"modules"`
	Charts     []Chart       `json:"-"`
}

// Stat sums up one metric over the range.
type Stat struct {
	Avg float64 `json:"avg"`
	P95 float64 `json:"p95"`
	Max float64 `json:"max"`
	N   int     `json:"samples"`
}

func statOf(ss []Series) Stat {
	var all Series
	for _, s := range ss {
		all.V = append(all.V, s.V...)
	}
	if len(all.V) == 0 {
		return Stat{}
	}
	m, _ := all.Max()
	return Stat{Avg: round2(all.Avg()), P95: round2(all.Quantile(0.95)), Max: round2(m), N: len(all.V)}
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// System is the configuration and hardware facts.
type System struct {
	Config   []KV      `json:"firebird_config"`
	DBSizeMB float64   `json:"db_size_mb,omitempty"`
	Disks    []DiskDev `json:"disk_devices"`
}

// KV is one setting.
type KV struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Since int64  `json:"since,omitempty"`
}

// DiskDev is one block device: a watched disk by name (Dev is its sdX at
// the end of the range), or a zvol/md by device.
type DiskDev struct {
	Name       string  `json:"name"`
	Dev        string  `json:"dev"`
	Model      string  `json:"model"`
	Rotational bool    `json:"rotational"`
	SizeGB     float64 `json:"size_gb"`
}

// IncidentRep is one incident with its verdicts.
type IncidentRep struct {
	store.Incident
	Top      *Verdict  `json:"top_verdict"`
	Verdicts []Verdict `json:"fired_verdicts"`
	Chart    *Chart    `json:"-"`
}

// StmtRow is one statement (by fingerprint).
type StmtRow struct {
	Kind        string  `json:"kind"`
	Object      string  `json:"object,omitempty"`
	Fingerprint string  `json:"fingerprint"`
	Count       int     `json:"count"`
	Failed      int     `json:"failed"`
	MaxMs       float64 `json:"max_ms"`
	AvgMs       float64 `json:"avg_ms"`
	MaxReads    float64 `json:"max_reads"`
	MaxFetches  float64 `json:"max_fetches"`
	MaxWrites   float64 `json:"max_writes"`
	FullScan    bool    `json:"full_table_scan"`
	Clients     string  `json:"clients"`
}

// CommitStats are the commits trace saw (over its commit threshold) and the
// probe's own commits.
type CommitStats struct {
	TraceSlow  int     `json:"trace_slow_commits"`
	TraceMaxMs float64 `json:"trace_max_ms"`
	TraceP95Ms float64 `json:"trace_p95_ms"`
	Probe      Stat    `json:"probe_commit_ms"`
	ProbeSlow  int     `json:"probe_slow_steps"`
}

// PlatformRep is the NAS side: ZFS, SMART, containers, TrueNAS jobs.
type PlatformRep struct {
	Pools      []PoolRow      `json:"zfs_pools,omitempty"`
	Devices    []VdevRow      `json:"zfs_devices,omitempty"`
	ARCHitPct  Stat           `json:"zfs_arc_hit_pct"`
	ARCSizeMB  Stat           `json:"zfs_arc_size_mb"`
	SMART      []SmartRow     `json:"smart,omitempty"`
	Containers []ContainerRow `json:"containers,omitempty"`
	Jobs       []JobRow       `json:"truenas_jobs,omitempty"`
}

// PoolRow sums up one pool's transaction groups.
type PoolRow struct {
	Pool       string  `json:"pool"`
	Txgs       int     `json:"txgs"`
	SyncP95Ms  float64 `json:"sync_p95_ms"`
	SyncMaxMs  float64 `json:"sync_max_ms"`
	SlowTxgs   int     `json:"txgs_over_2s"`
	DirtyMaxMB float64 `json:"dirty_max_mb"`
}

// SmartRow is one disk's newest SMART reading up to the end of the range.
// VdevRow is one pool device's state and error counters at the end of the
// range (zpool status: since import or zpool clear); New* grew in the range.
type VdevRow struct {
	Pool     string `json:"pool"`
	Vdev     string `json:"device"`
	Disk     string `json:"disk,omitempty"` // the watched disk's name
	State    string `json:"state"`
	Read     int64  `json:"read_errors"`
	Write    int64  `json:"write_errors"`
	Checksum int64  `json:"checksum_errors"`
	SlowIOs  int64  `json:"slow_ios"`
	NewErrs  int64  `json:"new_errors_in_range"`
}

// Errors is read + write + checksum errors.
func (v VdevRow) Errors() int64 { return v.Read + v.Write + v.Checksum }

type SmartRow struct {
	Dev         string   `json:"dev"`
	State       string   `json:"state"`
	Model       string   `json:"model"`
	SMR         bool     `json:"smr"`
	SMRReason   string   `json:"smr_reason,omitempty"`
	Temp        *float64 `json:"temp_c,omitempty"`
	POH         *float64 `json:"power_on_hours,omitempty"`
	LoadCycles  *float64 `json:"load_cycles,omitempty"`
	LoadCyclesH *float64 `json:"load_cycles_per_h,omitempty"`
	Realloc     *float64 `json:"reallocated,omitempty"`
	Pending     *float64 `json:"pending,omitempty"`
	CRC         *float64 `json:"crc_errors,omitempty"`
	APM         string   `json:"apm,omitempty"`
	Alert       string   `json:"alert,omitempty"`
}

// ContainerRow is one container's cgroup view.
type ContainerRow struct {
	Name        string `json:"name"`
	CPUPct      Stat   `json:"cpu_pct"`
	ThrottledPc Stat   `json:"throttled_pct"`
	MemMB       Stat   `json:"mem_mb"`
	MemLimitPct Stat   `json:"mem_limit_pct"`
	IOFullPct   Stat   `json:"psi_io_full_pct"`
	OOMKills    int    `json:"oom_kills"`
}

// JobRow is a TrueNAS job that overlapped the range.
type JobRow struct {
	Start       int64  `json:"started"`
	End         int64  `json:"ended,omitempty"`
	Method      string `json:"method"`
	Description string `json:"description"`
	State       string `json:"state"`
	Heavy       bool   `json:"heavy"`
}

// DiskRow is one device's latency and load.
type DiskRow struct {
	Dev     string `json:"dev"`
	WAwait  Stat   `json:"w_await_ms"`
	RAwait  Stat   `json:"r_await_ms"`
	FAwait  Stat   `json:"f_await_ms"`
	Util    Stat   `json:"util_pct"`
	WPerS   Stat   `json:"w_s"`
	QueueSz Stat   `json:"aqu_sz"`
}

// ClientRow is one client's network view.
type ClientRow struct {
	Client       string  `json:"client"`
	Requests     int64   `json:"requests"`
	AvgMs        float64 `json:"resp_avg_ms"`
	P95Ms        float64 `json:"resp_p95_ms"`
	MaxMs        float64 `json:"resp_max_ms"`
	Stalls       int     `json:"server_stalls"`
	StallMaxMs   float64 `json:"server_stall_max_ms"`
	Gaps         int     `json:"client_think_gaps"`
	Retrans      int64   `json:"retransmits"`
	PingAvgMs    float64 `json:"ping_avg_ms"`
	PingMaxMs    float64 `json:"ping_max_ms"`
	PingLossPct  float64 `json:"ping_loss_max_pct"`
	TCPRttMs     float64 `json:"tcp_rtt_max_ms"`
	Attachments  float64 `json:"attachments_max"`
	EventChannel string  `json:"event_channel"`
}

// FirebirdRep is transactions, locks and firebird.log.
type FirebirdRep struct {
	OldestTxAge   Stat       `json:"oldest_tx_age_s"`
	Gap           Stat       `json:"gap"`
	GapFirst      float64    `json:"gap_first"`
	GapLast       float64    `json:"gap_last"`
	TPS           Stat       `json:"tps"`
	Attachments   Stat       `json:"attachments"`
	PendingOwners Stat       `json:"lock_pending_owners"`
	Deadlocks     Stat       `json:"deadlocks_s"`
	LockConflicts int        `json:"lock_conflicts"`
	OldTx         []TxRow    `json:"oldest_transactions"`
	LogBySeverity []KV       `json:"log_entries_by_severity"`
	LogTop        []LogRow   `json:"log_top_messages"`
	PendingTop    []LockWait `json:"lock_waits"`
}

// TxRow is one long transaction.
type TxRow struct {
	TraID  int64  `json:"tra_id"`
	Client string `json:"client"`
	User   string `json:"user"`
	AgeS   int64  `json:"max_age_s"`
}

// LogRow is one firebird.log message (values removed) and how often.
type LogRow struct {
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Count    int    `json:"count"`
	Last     int64  `json:"last"`
}

// LockWait sums the lock table's waiting owners.
type LockWait struct {
	Samples    int   `json:"samples"`
	MaxPending int64 `json:"max_pending"`
	First      int64 `json:"first"`
	Last       int64 `json:"last"`
}

// ModuleRow is one module's state.
type ModuleRow struct {
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	HadData   bool   `json:"had_data_in_range"`
	LastError string `json:"last_error,omitempty"`
}

// Chart is a small time chart (SVG in the HTML).
type Chart struct {
	Title  string
	From   int64
	To     int64
	Bands  [][2]int64 // incidents
	Panels []Panel
}

// Panel is one metric in a chart.
type Panel struct {
	Name  string
	Unit  string
	Lines []Line
}

// Line is one series.
type Line struct {
	Label string
	TS    []int64
	V     []float64
}

// chartMetrics are the bottleneck signals of a mini chart.
var chartMetrics = []string{"net.resp_max_ms", "fbprobe.commit_ms", "fsync.p95_ms", "disk.w_await_ms", "zfs.txg_sync_max_ms",
	"psi.full_pct", "fblock.pending_owners", "fb.oldest_tx_age_s", "ping.rtt_max_ms"}

// collector builds a Report from the store.
type collector struct {
	ctx  context.Context
	st   *store.Store
	d    *Data
	from int64
	to   int64
	anon *Anonymizer
	loc  *time.Location
}

func (c *collector) series(name string) []Series {
	ss, _ := c.d.Series(c.ctx, name, c.from, c.to)
	return ss
}

func (c *collector) rows(table, q string, args ...any) []map[string]any {
	if !c.d.Has(table) {
		return nil
	}
	r, _ := c.d.Rows(c.ctx, q, args...)
	return r
}

// clients lists every client address in the range, for the anonymizer.
func clients(ctx context.Context, d *Data, from, to int64) []string {
	set := map[string]bool{}
	add := func(table, col, tscol string) {
		if !d.Has(table) {
			return
		}
		rows, _ := d.Rows(ctx, "SELECT DISTINCT "+col+" AS ip FROM "+table+" WHERE "+tscol+" BETWEEN ? AND ?", from, to)
		for _, r := range rows {
			if ip := clientAddr(txt(r["ip"])); ip != "" {
				set[ip] = true
			}
		}
	}
	add("net_stall", "client_ip", "ts")
	add("net_hist_1m", "client_ip", "ts")
	add("tcp_conn", "client_ip", "ts")
	add("fb_attachment", "ip", "ts")
	add("fb_transaction", "ip", "ts")
	add("fb_statement", "ip", "ts")
	add("fb_trace_event", "ip", "ts")
	rows, _ := d.Rows(ctx, `SELECT DISTINCT m.labels FROM metric m WHERE m.labels LIKE '%"ip"%'`)
	for _, r := range rows {
		l := txt(r["labels"])
		if i := strings.Index(l, `"ip":"`); i >= 0 {
			rest := l[i+6:]
			if j := strings.Index(rest, `"`); j > 0 {
				set[rest[:j]] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for ip := range set {
		out = append(out, ip)
	}
	return out
}

func (c *collector) system() System {
	var sys System
	pools := c.pools()
	for _, r := range c.rows("config_change", `SELECT key, new, MAX(ts) AS ts FROM config_change WHERE ts <= ?
		GROUP BY key ORDER BY key`, c.to) {
		if rest, ok := strings.CutPrefix(txt(r["key"]), "zfs pool "); ok {
			pool, _, _ := strings.Cut(rest, " ")
			if !pools[pool] {
				continue // a pool that was gone (or not yet there) in the range
			}
		}
		sys.Config = append(sys.Config, KV{Key: txt(r["key"]), Value: c.anon.Text(txt(r["new"])), Since: i64(r["ts"])})
	}
	if ss := c.series("fb.db_size_mb"); len(ss) > 0 {
		sys.DBSizeMB = round2(ss[0].Last())
	}
	// the newest info per disk (by ID; by device for zvols and older
	// data), for the disks that have I/O data in the range
	seen := map[string]bool{}
	for _, s := range c.series("disk.util_pct") {
		seen[s.Disk()] = true
	}
	for _, r := range c.rows("disk_info", `SELECT d.dev, COALESCE(d.name, d.dev) AS name, d.model, d.rotational, d.size_gb
		FROM disk_info d WHERE d.ts = (SELECT MAX(ts) FROM disk_info WHERE COALESCE(disk_id, dev) = COALESCE(d.disk_id, d.dev)
		AND ts <= ?) ORDER BY name`, c.to) {
		if !seen[txt(r["name"])] {
			continue
		}
		sys.Disks = append(sys.Disks, DiskDev{Name: txt(r["name"]), Dev: txt(r["dev"]), Model: txt(r["model"]),
			Rotational: i64(r["rotational"]) == 1, SizeGB: f64(r["size_gb"])})
	}
	return sys
}

func (c *collector) statements() []StmtRow {
	rows := c.rows("fb_trace_event", `SELECT sql, object, failed, duration_ms, reads, writes, fetches, plan, ip
		FROM fb_trace_event WHERE event = 'statement' AND ts BETWEEN ? AND ?`, c.from, c.to)
	return groupStatements(rows, c.anon, func(r map[string]any) float64 { return f64(r["duration_ms"]) })
}

func groupStatements(rows []map[string]any, anon *Anonymizer, dur func(map[string]any) float64) []StmtRow {
	groups := map[string]*StmtRow{}
	sums := map[string]float64{}
	ips := map[string]map[string]bool{}
	for _, r := range rows {
		sql := txt(r["sql"])
		fp := Fingerprint(sql)
		g := groups[fp]
		if g == nil {
			g = &StmtRow{Kind: Kind(sql), Object: Object(sql), Fingerprint: fp}
			if g.Object == "" {
				g.Object = txt(r["object"])
			}
			if g.Kind == "" {
				g.Kind = "PROCEDURE/TRIGGER"
			}
			groups[fp], ips[fp] = g, map[string]bool{}
		}
		ms := dur(r)
		g.Count++
		g.Failed += int(i64(r["failed"]))
		g.MaxMs = max(g.MaxMs, ms)
		sums[fp] += ms
		g.MaxReads, g.MaxFetches, g.MaxWrites = max(g.MaxReads, f64(r["reads"])), max(g.MaxFetches, f64(r["fetches"])),
			max(g.MaxWrites, f64(r["writes"]))
		if strings.Contains(strings.ToUpper(txt(r["plan"])), "NATURAL") {
			g.FullScan = true
		}
		if ip := txt(r["ip"]); ip != "" {
			ips[fp][anon.IP(clientAddr(ip))] = true
		}
	}
	out := make([]StmtRow, 0, len(groups))
	for fp, g := range groups {
		g.AvgMs = round2(sums[fp] / float64(g.Count))
		var cl []string
		for ip := range ips[fp] {
			cl = append(cl, ip)
		}
		sort.Strings(cl)
		if len(cl) > 5 {
			cl = append(cl[:5], fmt.Sprintf("+%d", len(cl)-5))
		}
		g.Clients = strings.Join(cl, ", ")
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MaxMs > out[j].MaxMs })
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

// clientAddr cuts the port from "10.0.0.5/50000" (MON$REMOTE_ADDRESS style).
func clientAddr(s string) string {
	if i := strings.IndexByte(s, '/'); i > 0 {
		return s[:i]
	}
	return s
}

func (c *collector) running() []StmtRow {
	rows := c.rows("fb_statement", `SELECT sql, '' AS object, 0 AS failed, duration_ms, 0 AS reads, 0 AS writes,
		0 AS fetches, plan, ip FROM fb_statement WHERE ts BETWEEN ? AND ? AND duration_ms >= 1000`, c.from, c.to)
	return groupStatements(rows, c.anon, func(r map[string]any) float64 { return f64(r["duration_ms"]) })
}

func (c *collector) commits() CommitStats {
	var cs CommitStats
	var durs Series
	for _, r := range c.rows("fb_trace_event", `SELECT duration_ms FROM fb_trace_event WHERE event = 'commit'
		AND ts BETWEEN ? AND ?`, c.from, c.to) {
		durs.V = append(durs.V, f64(r["duration_ms"]))
	}
	cs.TraceSlow = len(durs.V)
	if len(durs.V) > 0 {
		cs.TraceMaxMs, _ = durs.Max()
		cs.TraceP95Ms = durs.Quantile(0.95)
	}
	cs.Probe = statOf(c.series("fbprobe.commit_ms"))
	for _, r := range c.rows("fb_probe_slow", `SELECT COUNT(*) AS n FROM fb_probe_slow WHERE ts BETWEEN ? AND ?`, c.from, c.to) {
		cs.ProbeSlow = int(i64(r["n"]))
	}
	return cs
}

// pools are the ZFS pools seen in the range: synced a txg, or reported by
// zpool status.
func (c *collector) pools() map[string]bool {
	out := map[string]bool{}
	for _, r := range c.rows("zfs_txg", `SELECT DISTINCT pool FROM zfs_txg WHERE ts BETWEEN ? AND ?`, c.from, c.to) {
		out[txt(r["pool"])] = true
	}
	for _, s := range c.series("zfs.pool_errors") {
		out[s.Label("pool")] = true
	}
	return out
}

// devices is each pool device's last zpool status row up to the end of the
// range, with how much its errors grew in the range.
func (c *collector) devices() []VdevRow {
	pools := c.pools()
	last := func(at int64) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, r := range c.rows("zfs_vdev", `SELECT v.* FROM zfs_vdev v WHERE v.ts = (SELECT MAX(ts) FROM zfs_vdev
			WHERE pool = v.pool AND vdev = v.vdev AND ts <= ?)`, at) {
			out[txt(r["pool"])+"/"+txt(r["vdev"])] = r
		}
		return out
	}
	before := last(c.from - 1)
	var out []VdevRow
	for key, r := range last(c.to) {
		if !pools[txt(r["pool"])] {
			continue
		}
		v := VdevRow{Pool: txt(r["pool"]), Vdev: txt(r["vdev"]), Disk: txt(r["disk"]), State: txt(r["state"]), Read: i64(r["read_errors"]),
			Write: i64(r["write_errors"]), Checksum: i64(r["checksum_errors"]), SlowIOs: i64(r["slow_ios"])}
		// a device first seen in the range (fbmon started) has no new errors:
		// its counts may be years old
		if b, ok := before[key]; ok {
			v.NewErrs = max(0, v.Errors()-(i64(b["read_errors"])+i64(b["write_errors"])+i64(b["checksum_errors"])))
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pool != out[j].Pool {
			return out[i].Pool < out[j].Pool
		}
		return out[i].Vdev < out[j].Vdev
	})
	return out
}

// smartFresh: a SMART reading this much older than the range still
// describes the disk (smart reads hourly).
const smartFresh = 3 * 3600 * 1000

func (c *collector) platform() PlatformRep {
	var p PlatformRep
	byPool := map[string][]float64{}
	dirty := map[string]float64{}
	for _, r := range c.rows("zfs_txg", `SELECT pool, stime_ms, ndirty FROM zfs_txg WHERE ts BETWEEN ? AND ?`, c.from, c.to) {
		pool := txt(r["pool"])
		byPool[pool] = append(byPool[pool], f64(r["stime_ms"]))
		dirty[pool] = max(dirty[pool], f64(r["ndirty"])/(1<<20))
	}
	for pool, v := range byPool {
		s := Series{V: v}
		mx, _ := s.Max()
		p.Pools = append(p.Pools, PoolRow{Pool: pool, Txgs: len(v), SyncP95Ms: round2(s.Quantile(0.95)), SyncMaxMs: round2(mx),
			SlowTxgs: s.Above(2000), DirtyMaxMB: round2(dirty[pool])})
	}
	sort.Slice(p.Pools, func(i, j int) bool { return p.Pools[i].Pool < p.Pools[j].Pool })
	p.Devices = c.devices()
	p.ARCHitPct = statOf(c.series("zfs.arc_hit_pct"))
	p.ARCSizeMB = statOf(c.series("zfs.arc_size_mb"))

	num := func(v any) *float64 {
		if v == nil {
			return nil
		}
		f := round2(f64(v))
		return &f
	}
	// the newest reading per disk (by ID), if it is at most smartFresh old:
	// a disk taken out keeps its last reading in the store
	for _, r := range c.rows("smart_snapshot", `SELECT *, COALESCE(s.name, s.dev) AS disk FROM smart_snapshot s
		WHERE s.ts = (SELECT MAX(ts) FROM smart_snapshot WHERE COALESCE(disk_id, dev) = COALESCE(s.disk_id, s.dev) AND ts <= ?)
		AND s.ts >= ? ORDER BY disk`, c.to, c.from-smartFresh) {
		p.SMART = append(p.SMART, SmartRow{Dev: txt(r["disk"]), State: txt(r["state"]), Model: txt(r["model"]),
			SMR: i64(r["smr"]) == 1, SMRReason: txt(r["smr_reason"]), Temp: num(r["temp"]), POH: num(r["poh"]),
			LoadCycles: num(r["load_cycles"]), LoadCyclesH: num(r["load_cycles_h"]), Realloc: num(r["realloc"]),
			Pending: num(r["pending"]), CRC: num(r["crc"]), APM: txt(r["apm"]), Alert: txt(r["alert"])})
	}

	byName := map[string]*ContainerRow{}
	get := func(n string) *ContainerRow {
		if byName[n] == nil {
			byName[n] = &ContainerRow{Name: n}
		}
		return byName[n]
	}
	for name, set := range map[string]func(*ContainerRow, Stat){
		"cg.cpu_pct":       func(r *ContainerRow, s Stat) { r.CPUPct = s },
		"cg.throttled_pct": func(r *ContainerRow, s Stat) { r.ThrottledPc = s },
		"cg.mem_mb":        func(r *ContainerRow, s Stat) { r.MemMB = s },
		"cg.mem_limit_pct": func(r *ContainerRow, s Stat) { r.MemLimitPct = s },
		"cg.oom_kills":     func(r *ContainerRow, s Stat) { r.OOMKills = int(s.Max) },
	} {
		for _, s := range c.series(name) {
			set(get(s.Label("container")), statOf([]Series{s}))
		}
	}
	for _, s := range c.series("cg.psi_full_pct") {
		if s.Label("resource") == "io" {
			get(s.Label("container")).IOFullPct = statOf([]Series{s})
		}
	}
	for _, r := range byName {
		p.Containers = append(p.Containers, *r)
	}
	// the busiest first; a NAS runs many idle apps
	sort.Slice(p.Containers, func(i, j int) bool { return p.Containers[i].CPUPct.P95 > p.Containers[j].CPUPct.P95 })
	if len(p.Containers) > 15 {
		p.Containers = p.Containers[:15]
	}

	for _, r := range c.rows("truenas_job", `SELECT ts_start, ts_end, method, description, state, heavy FROM truenas_job
		WHERE ts_start <= ? AND (ts_end IS NULL OR ts_end >= ?) ORDER BY heavy DESC, ts_start LIMIT 50`, c.to, c.from) {
		p.Jobs = append(p.Jobs, JobRow{Start: i64(r["ts_start"]), End: i64(r["ts_end"]), Method: txt(r["method"]),
			Description: c.anon.Text(txt(r["description"])), State: txt(r["state"]), Heavy: i64(r["heavy"]) == 1})
	}
	return p
}

func (c *collector) disks() []DiskRow {
	by := map[string]*DiskRow{}
	get := func(dev string) *DiskRow {
		if by[dev] == nil {
			by[dev] = &DiskRow{Dev: dev}
		}
		return by[dev]
	}
	for name, set := range map[string]func(*DiskRow, Stat){
		"disk.w_await_ms": func(r *DiskRow, s Stat) { r.WAwait = s },
		"disk.r_await_ms": func(r *DiskRow, s Stat) { r.RAwait = s },
		"disk.f_await_ms": func(r *DiskRow, s Stat) { r.FAwait = s },
		"disk.util_pct":   func(r *DiskRow, s Stat) { r.Util = s },
		"disk.w_s":        func(r *DiskRow, s Stat) { r.WPerS = s },
		"disk.aqu_sz":     func(r *DiskRow, s Stat) { r.QueueSz = s },
	} {
		for _, s := range c.series(name) {
			set(get(s.Disk()), statOf([]Series{s}))
		}
	}
	out := make([]DiskRow, 0, len(by))
	for _, r := range by {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dev < out[j].Dev })
	return out
}

// histBounds are net_hist_1m's bucket upper bounds in ms (SPEC §5.3).
var histBounds = []float64{10, 50, 100, 250, 500, 1000, 2500, 5000, 30000, math.Inf(1)}

func (c *collector) clients(ports []uint16) []ClientRow {
	by := map[string]*ClientRow{}
	get := func(ip string) *ClientRow {
		if by[ip] == nil {
			by[ip] = &ClientRow{Client: ip}
		}
		return by[ip]
	}
	mainPort := uint16(3050)
	if len(ports) > 0 {
		mainPort = ports[0]
	}
	for _, r := range c.rows("net_hist_1m", `SELECT client_ip, SUM(b0) b0, SUM(b1) b1, SUM(b2) b2, SUM(b3) b3, SUM(b4) b4,
		SUM(b5) b5, SUM(b6) b6, SUM(b7) b7, SUM(b8) b8, SUM(b9) b9, SUM(count) n, SUM(sum_ms) total, MAX(max_ms) mx,
		SUM(retrans) retrans FROM net_hist_1m WHERE ts BETWEEN ? AND ? AND server_port = ? GROUP BY client_ip`, c.from, c.to, mainPort) {
		row := get(txt(r["client_ip"]))
		row.Requests = i64(r["n"])
		if row.Requests > 0 {
			row.AvgMs = round2(f64(r["total"]) / float64(row.Requests))
		}
		row.MaxMs = round2(f64(r["mx"]))
		row.Retrans = i64(r["retrans"])
		// p95: the upper bound of the bucket holding the 95th percentile, capped by the max
		need, acc := int64(math.Ceil(0.95*float64(row.Requests))), int64(0)
		for i, b := range histBounds {
			acc += i64(r[fmt.Sprintf("b%d", i)])
			if acc >= need && row.Requests > 0 {
				row.P95Ms = min(b, row.MaxMs)
				break
			}
		}
	}
	for _, r := range c.rows("net_stall", `SELECT client_ip, kind, COUNT(*) n, MAX(duration_ms) mx FROM net_stall
		WHERE ts BETWEEN ? AND ? GROUP BY client_ip, kind`, c.from, c.to) {
		row := get(txt(r["client_ip"]))
		if txt(r["kind"]) == "server" {
			row.Stalls, row.StallMaxMs = int(i64(r["n"])), round2(f64(r["mx"]))
		} else {
			row.Gaps = int(i64(r["n"]))
		}
	}
	perIP := func(name string, f func(*ClientRow, Series)) {
		for _, s := range c.series(name) {
			if ip := s.Label("ip"); ip != "" {
				f(get(ip), s)
			}
		}
	}
	perIP("ping.rtt_ms", func(r *ClientRow, s Series) { r.PingAvgMs = round2(s.Avg()) })
	perIP("ping.rtt_max_ms", func(r *ClientRow, s Series) { r.PingMaxMs, _ = s.Max() })
	perIP("ping.loss_pct", func(r *ClientRow, s Series) { r.PingLossPct, _ = s.Max() })
	perIP("tcp.client_rtt_ms", func(r *ClientRow, s Series) { r.TCPRttMs, _ = s.Max() })
	perIP("fb.client_attachments", func(r *ClientRow, s Series) { r.Attachments, _ = s.Max() })
	if len(ports) >= 2 {
		conns := map[string]map[uint16]bool{}
		for _, r := range c.rows("tcp_conn", `SELECT DISTINCT client_ip, server_port FROM tcp_conn WHERE ts BETWEEN ? AND ?
			AND state = 'ESTABLISHED'`, c.from, c.to) {
			ip := txt(r["client_ip"])
			if conns[ip] == nil {
				conns[ip] = map[uint16]bool{}
			}
			conns[ip][uint16(i64(r["server_port"]))] = true
		}
		for ip, p := range conns {
			switch {
			case p[ports[0]] && p[ports[1]]:
				get(ip).EventChannel = "yes"
			case p[ports[0]]:
				get(ip).EventChannel = "no"
			}
		}
	}
	out := make([]ClientRow, 0, len(by))
	for ip, r := range by {
		if ip == "" || ip == "127.0.0.1" {
			continue
		}
		r.Client = c.anon.IP(ip)
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MaxMs != out[j].MaxMs {
			return out[i].MaxMs > out[j].MaxMs
		}
		return out[i].Client < out[j].Client
	})
	return out
}

func (c *collector) firebird() FirebirdRep {
	var fb FirebirdRep
	fb.OldestTxAge = statOf(c.series("fb.oldest_tx_age_s"))
	gap := c.series("fb.gap")
	fb.Gap = statOf(gap)
	if len(gap) > 0 {
		fb.GapFirst, fb.GapLast = gap[0].First(), gap[0].Last()
	}
	fb.TPS = statOf(c.series("fb.tps"))
	fb.Attachments = statOf(c.series("fb.attachments"))
	fb.PendingOwners = statOf(c.series("fblock.pending_owners"))
	fb.Deadlocks = statOf(c.series("fblock.deadlocks_s"))
	for _, r := range c.rows("fb_trace_event", `SELECT COUNT(*) n FROM fb_trace_event WHERE ts BETWEEN ? AND ? AND failed = 1
		AND (error LIKE '%lock conflict%' OR error LIKE '%deadlock%' OR error LIKE '%update conflicts%')`, c.from, c.to) {
		fb.LockConflicts = int(i64(r["n"]))
	}
	for _, r := range c.rows("fb_transaction", `SELECT tra_id, ip, user_name, MAX(age_s) age FROM fb_transaction
		WHERE ts BETWEEN ? AND ? GROUP BY tra_id ORDER BY age DESC LIMIT 5`, c.from, c.to) {
		fb.OldTx = append(fb.OldTx, TxRow{TraID: i64(r["tra_id"]), Client: c.anon.IP(clientAddr(txt(r["ip"]))),
			User: txt(r["user_name"]), AgeS: i64(r["age"])})
	}
	for _, r := range c.rows("fb_lock_pending", `SELECT COUNT(DISTINCT ts) n, MAX(pending) mx, MIN(ts) first, MAX(ts) last
		FROM fb_lock_pending WHERE ts BETWEEN ? AND ?`, c.from, c.to) {
		if n := int(i64(r["n"])); n > 0 {
			fb.PendingTop = append(fb.PendingTop, LockWait{Samples: n, MaxPending: i64(r["mx"]), First: i64(r["first"]), Last: i64(r["last"])})
		}
	}
	for _, r := range c.rows("fb_log", `SELECT severity, COUNT(*) n FROM fb_log WHERE ts BETWEEN ? AND ?
		GROUP BY severity ORDER BY n DESC`, c.from, c.to) {
		fb.LogBySeverity = append(fb.LogBySeverity, KV{Key: txt(r["severity"]), Value: fmt.Sprint(i64(r["n"]))})
	}
	msgs := map[string]*LogRow{}
	for _, r := range c.rows("fb_log", `SELECT ts, severity, message FROM fb_log WHERE ts BETWEEN ? AND ?`, c.from, c.to) {
		m := c.anon.Text(SanitizeError(firstLine(txt(r["message"]))))
		k := txt(r["severity"]) + "|" + m
		if msgs[k] == nil {
			msgs[k] = &LogRow{Severity: txt(r["severity"]), Message: m}
		}
		msgs[k].Count++
		msgs[k].Last = max(msgs[k].Last, i64(r["ts"]))
	}
	for _, m := range msgs {
		fb.LogTop = append(fb.LogTop, *m)
	}
	sort.Slice(fb.LogTop, func(i, j int) bool {
		if fb.LogTop[i].Count != fb.LogTop[j].Count {
			return fb.LogTop[i].Count > fb.LogTop[j].Count
		}
		return fb.LogTop[i].Last > fb.LogTop[j].Last
	})
	if len(fb.LogTop) > 10 {
		fb.LogTop = fb.LogTop[:10]
	}
	return fb
}

func (c *collector) modules(avail map[string]bool) []ModuleRow {
	states, _ := c.st.ModuleStates(c.ctx)
	var out []ModuleRow
	for _, m := range states {
		out = append(out, ModuleRow{Name: m.Name, Enabled: m.Enabled, Available: m.Available, Reason: m.Reason,
			HadData: c.d.ModuleHasData(c.ctx, m.Name, c.from, c.to), LastError: c.anon.Text(m.LastError)})
	}
	seen := map[string]bool{}
	for _, m := range out {
		seen[m.Name] = true
	}
	for _, m := range allModules() {
		if !seen[m] {
			out = append(out, ModuleRow{Name: m, Reason: "not part of this fbmon build yet", HadData: avail[m]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// chart builds a mini chart of the bottleneck metrics in [from, to], with
// at most points per line (bucket max).
func (c *collector) chart(title string, from, to int64, bands [][2]int64, points int) *Chart {
	ch := &Chart{Title: title, From: from, To: to, Bands: bands}
	for _, name := range chartMetrics {
		ss, _ := c.d.Series(c.ctx, name, from, to)
		var p Panel
		for _, s := range ss {
			if name == "psi.full_pct" && s.Label("resource") != "io" {
				continue
			}
			p.Name, p.Unit = name, s.Unit
			if name == "psi.full_pct" {
				p.Name = "psi.full_pct io"
			}
			p.Lines = append(p.Lines, downsample(Line{Label: c.anon.Text(labelText(s.Labels)), TS: s.TS, V: s.V}, from, to, points))
		}
		if len(p.Lines) > 0 && panelHasSignal(p) {
			if len(p.Lines) > 4 { // keep the 4 worst lines
				sort.Slice(p.Lines, func(i, j int) bool { return lineMax(p.Lines[i]) > lineMax(p.Lines[j]) })
				p.Lines = p.Lines[:4]
			}
			ch.Panels = append(ch.Panels, p)
		}
	}
	if len(ch.Panels) == 0 {
		return nil
	}
	return ch
}

func lineMax(l Line) float64 {
	m := math.Inf(-1)
	for _, v := range l.V {
		m = max(m, v)
	}
	return m
}

func panelHasSignal(p Panel) bool {
	for _, l := range p.Lines {
		if lineMax(l) > 0 {
			return true
		}
	}
	return false
}

func downsample(l Line, from, to int64, n int) Line {
	if len(l.V) <= n || to <= from {
		return l
	}
	step := float64(to-from) / float64(n)
	out := Line{Label: l.Label}
	cur := -1
	for i, ts := range l.TS {
		b := int(float64(ts-from) / step)
		if b != cur {
			out.TS = append(out.TS, from+int64(float64(b)*step+step/2))
			out.V = append(out.V, l.V[i])
			cur = b
		} else if l.V[i] > out.V[len(out.V)-1] {
			out.V[len(out.V)-1] = l.V[i]
		}
	}
	return out
}

// anonVerdict replaces client addresses in a verdict's text.
func anonVerdict(v Verdict, a *Anonymizer) Verdict {
	v.Summary = a.Text(v.Summary)
	ev := make([]Evidence, len(v.Evidence))
	for i, e := range v.Evidence {
		e.Text, e.Metric = a.Text(e.Text), a.Text(e.Metric)
		ev[i] = e
	}
	v.Evidence = ev
	return v
}

func anonVerdicts(vs []Verdict, a *Anonymizer) []Verdict {
	out := make([]Verdict, len(vs))
	for i, v := range vs {
		out[i] = anonVerdict(v, a)
	}
	return out
}

func anonIncident(in store.Incident, a *Anonymizer) store.Incident {
	in.Summary = a.Text(SanitizeError(in.Summary))
	tr := make([]store.Trigger, len(in.Triggers))
	for i, t := range in.Triggers {
		t.Detail, t.LastMessage = a.Text(t.Detail), a.Text(SanitizeError(t.LastMessage))
		tr[i] = t
	}
	in.Triggers = tr
	return in
}

// fmtTime formats epoch ms in loc.
func fmtTime(ms int64, loc *time.Location) string {
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).In(loc).Format("2006-01-02 15:04:05")
}
