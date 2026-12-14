package report

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/store"
)

// Verdict kinds: a cause explains a hang and competes for the top verdict;
// a finding is a risk worth fixing that does not explain one by itself.
const (
	KindCause   = "cause"
	KindFinding = "finding"
)

// Verdict states.
const (
	StatusFired        = "fired"
	StatusNotFired     = "not fired"
	StatusNotEvaluated = "not evaluated"
)

// Evidence is one line behind a verdict (SPEC §7.2).
type Evidence struct {
	Module    string  `json:"module"`
	Metric    string  `json:"metric"`
	Value     float64 `json:"value"`
	Unit      string  `json:"unit,omitempty"`
	Threshold float64 `json:"threshold,omitempty"`
	Hit       bool    `json:"hit"`
	TS        int64   `json:"ts,omitempty"` // when the value was seen
	Text      string  `json:"text"`
}

// Verdict is a rule's answer for one window.
type Verdict struct {
	Rule       string     `json:"rule"`
	Title      string     `json:"title"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status"`
	Confidence float64    `json:"confidence"` // 0..1
	Summary    string     `json:"summary"`
	Hint       string     `json:"hint,omitempty"`
	Evidence   []Evidence `json:"evidence"`
	Missing    []string   `json:"missing_modules,omitempty"`
	From       int64      `json:"from"`
	To         int64      `json:"to"`
	Window     string     `json:"window"` // "range" or "incident N"
}

// Fired reports whether the verdict applies.
func (v Verdict) Fired() bool { return v.Status == StatusFired }

// Rule is one verdict rule (SPEC §7.3, ADR 003).
type Rule struct {
	ID      string
	Title   string
	Kind    string
	Modules []string // the data it reads; none available → not evaluated
	Eval    func(e *Env) Verdict
}

// Env is what a rule reads: one window of stored data.
type Env struct {
	ctx      context.Context
	Data     *Data
	From, To int64
	Th       core.Thresholds
	// ClientGapMs is net-latency's client_gap_ms; Ports are tcp-stats' ports
	// (main port first, then the event port).
	ClientGapMs float64
	Ports       []uint16
	Avail       map[string]bool
	Marks       []store.Mark
	Incident    *store.Incident
	Log         func(error)

	cache map[string][]Series
}

// S returns metric name's series in the window (cached).
func (e *Env) S(name string) []Series {
	if ss, ok := e.cache[name]; ok {
		return ss
	}
	ss, err := e.Data.Series(e.ctx, name, e.From, e.To)
	if err != nil && e.Log != nil {
		e.Log(err)
	}
	if e.cache == nil {
		e.cache = map[string][]Series{}
	}
	e.cache[name] = ss
	return ss
}

// rows runs q when table exists.
func (e *Env) rows(table, q string, args ...any) []map[string]any {
	if !e.Data.Has(table) {
		return nil
	}
	r, err := e.Data.Rows(e.ctx, q, args...)
	if err != nil && e.Log != nil {
		e.Log(fmt.Errorf("%s: %w", table, err))
	}
	return r
}

// agg is how a metric is summed up over the window.
type agg int

const (
	aggMax agg = iota
	aggP95
	aggGrowth // last − first
)

func (a agg) String() string {
	switch a {
	case aggP95:
		return "p95"
	case aggGrowth:
		return "growth"
	}
	return "max"
}

// metric returns the worst series of name (by agg) among those keep accepts,
// as Evidence against threshold th. ok is false without data.
func (e *Env) metric(name string, a agg, th float64, keep func(Series) bool) (Evidence, bool) {
	var best Evidence
	found := false
	for _, s := range e.S(name) {
		if keep != nil && !keep(s) {
			continue
		}
		var v float64
		var at int64
		switch a {
		case aggMax:
			v, at = s.Max()
		case aggP95:
			v = s.Quantile(0.95)
			_, at = s.Max()
		case aggGrowth:
			v = s.Last() - s.First()
			at = s.TS[len(s.TS)-1]
		}
		if !found || v > best.Value {
			best = Evidence{Module: s.Module, Metric: name, Value: v, Unit: s.Unit, Threshold: th, TS: at, Hit: v > th}
			if lab := labelText(s.Labels); lab != "" {
				best.Metric = name + "{" + lab + "}"
			}
			found = true
		}
	}
	if found {
		best.Text = fmt.Sprintf("%s %s %s %s %s", best.Metric, a, fmtVal(best.Value, best.Unit),
			map[bool]string{true: ">", false: "≤"}[best.Hit], fmtVal(th, best.Unit))
		if best.TS != 0 && a == aggMax {
			best.Text += " at " + fmtClock(best.TS)
		}
	}
	return best, found
}

func labelText(l map[string]string) string {
	keys := make([]string, 0, len(l))
	for k := range l {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+l[k])
	}
	return strings.Join(parts, ",")
}

func fmtVal(v float64, unit string) string {
	switch {
	case unit == "ms" && v >= 1000:
		return fmt.Sprintf("%.1f s", v/1000)
	case unit == "s" && v >= 3600:
		return fmt.Sprintf("%.1f h", v/3600)
	case unit == "s" && v >= 120:
		return fmt.Sprintf("%.0f min", v/60)
	}
	n := fmt.Sprintf("%.0f", v)
	if math.Abs(v) < 10 && v != math.Trunc(v) {
		n = fmt.Sprintf("%.2f", v)
	}
	if unit == "" {
		return n
	}
	if unit == "%" {
		return n + " %"
	}
	return n + " " + unit
}

// clockLoc is the zone of the times in rule texts: server.timezone, set by
// NewEngine.
var clockLoc atomic.Pointer[time.Location]

func fmtClock(ms int64) string {
	loc := clockLoc.Load()
	if loc == nil {
		loc = time.Local
	}
	return time.UnixMilli(ms).In(loc).Format("15:04:05")
}

// zone returns server.timezone, or the process's zone.
func zone(cfg *core.Config) *time.Location {
	if cfg.Server.Timezone != "" {
		if l, err := time.LoadLocation(cfg.Server.Timezone); err == nil {
			return l
		}
	}
	return time.Local
}

// verdict starts a verdict; the engine fills in the rule's identity and
// the missing modules.
func (e *Env) verdict() Verdict {
	return Verdict{Status: StatusNotFired, From: e.From, To: e.To, Evidence: []Evidence{}}
}

func (v *Verdict) add(ev Evidence, ok bool) bool {
	if ok {
		v.Evidence = append(v.Evidence, ev)
	}
	return ok && ev.Hit
}

func (v *Verdict) fire(conf float64, summary string) {
	v.Status, v.Confidence, v.Summary = StatusFired, math.Round(min(conf, 0.95)*100)/100, summary
}

func hits(b ...bool) int {
	n := 0
	for _, x := range b {
		if x {
			n++
		}
	}
	return n
}

// stall is the worst server response in the window: net-latency's stall
// events and its per-interval max.
func (e *Env) stall() (Evidence, bool) {
	th := float64(e.Th.NetServerResponseMs)
	ev, ok := e.metric("net.resp_max_ms", aggMax, th, nil)
	for _, r := range e.rows("net_stall", `SELECT ts, client_ip, duration_ms FROM net_stall
		WHERE kind = 'server' AND ts BETWEEN ? AND ? ORDER BY duration_ms DESC LIMIT 1`, e.From, e.To) {
		if d := f64(r["duration_ms"]); !ok || d > ev.Value {
			ev = Evidence{Module: "net-latency", Metric: "net_stall", Value: d, Unit: "ms", Threshold: th,
				TS: i64(r["ts"]), Hit: d > th}
			ev.Text = fmt.Sprintf("server response %s (client %s) %s %s at %s", fmtVal(d, "ms"), txt(r["client_ip"]),
				map[bool]string{true: ">", false: "≤"}[ev.Hit], fmtVal(th, "ms"), fmtClock(i64(r["ts"])))
			ok = true
		}
	}
	return ev, ok
}

// Rules are the verdict rules, R1–R14 (SPEC §7.3).
var Rules = []Rule{
	{ID: "R1", Title: "Disk sync bottleneck", Kind: KindCause,
		Modules: []string{"fsync-probe", "disks", "host", "fb-probe", "net-latency", "fb-trace"}, Eval: ruleDisk},
	{ID: "R2", Title: "Lock wait", Kind: KindCause, Modules: []string{"fb-locks", "fb-trace", "fb-mon"}, Eval: ruleLock},
	{ID: "R3", Title: "Slow query", Kind: KindCause, Modules: []string{"fb-trace"}, Eval: ruleSlowQuery},
	{ID: "R4", Title: "Client-side delay", Kind: KindCause, Modules: []string{"net-latency"}, Eval: ruleClient},
	{ID: "R5", Title: "Network problem", Kind: KindCause, Modules: []string{"tcp-stats", "ping", "net-latency"}, Eval: ruleNetwork},
	{ID: "R6", Title: "CPU / memory pressure", Kind: KindCause, Modules: []string{"host", "cgroup"}, Eval: rulePressure},
	{ID: "R7", Title: "Long-running transaction", Kind: KindCause, Modules: []string{"fb-mon", "fb-header"}, Eval: ruleLongTx},
	{ID: "R8", Title: "ZFS stall", Kind: KindCause, Modules: []string{"zfs"}, Eval: ruleZFS},
	{ID: "R9", Title: "Background job overlap", Kind: KindCause, Modules: []string{"truenas-jobs"}, Eval: ruleJobs},
	{ID: "R10", Title: "Event channel missing", Kind: KindFinding, Modules: []string{"tcp-stats"}, Eval: ruleEvents},
	{ID: "R11", Title: "Config risk", Kind: KindFinding, Modules: []string{"fb-header", "smart"}, Eval: ruleConfig},
	{ID: "R12", Title: "Pool health", Kind: KindFinding, Modules: []string{"zfs"}, Eval: rulePoolHealth},
	{ID: "R13", Title: "Link saturated", Kind: KindFinding, Modules: []string{"host"}, Eval: ruleLink},
	{ID: "R14", Title: "Network path", Kind: KindCause, Modules: []string{"ping", "net-path"}, Eval: ruleNetPath},
}

// Thresholds of the rules that SPEC §7.3 names.
const (
	fsyncP95Ms     = 50.0
	diskAwaitMs    = 100.0
	psiIOFullPct   = 10.0
	traceCommitMs  = 1000.0
	heavyFetchesS  = 20000.0 // fetches per second of a statement that works, not waits
	heavyReads     = 10000.0
	pingRTTMs      = 50.0
	tcpRTTMs       = 50.0
	psiCPUSomePct  = 50.0
	psiMemFullPct  = 5.0
	cpuStealPct    = 10.0
	swapGrowthMB   = 100.0
	longTxS        = 3600.0
	longishTxS     = 600.0
	gapGrowth      = 1000.0
	backoutsPerS   = 100.0
	txgSlowMs      = 5000.0 // R8 (SPEC §7.3)
	txgSlowishMs   = 2000.0 // the zfs module's slow-txg log threshold
	cgThrottledPct = 10.0
	cgMemLimitPct  = 95.0
	loadCyclesPerH = 20.0 // smart.LoadCycleAlertPerH
	linkBusyPct    = 90.0 // R13: a link this full makes everything on it queue
	// nearSymptomMs: a slow txg this close to the worst symptom overlaps it.
	nearSymptomMs   = 60000
	sustainedPoints = 2
	// clientSeenMs: how near a TCP sample must be for a client to count as
	// still connected.
	clientSeenMs = 15000
)

func ruleDisk(e *Env) Verdict {
	v := e.verdict()
	stall, okStall := e.stall()
	stalled := v.add(stall, okStall)
	probe, okProbe := e.metric("fbprobe.commit_ms", aggMax, float64(e.Th.ProbeCommitMs), nil)
	probeSlow := v.add(probe, okProbe)
	fs, okFs := e.metric("fsync.p95_ms", aggMax, fsyncP95Ms, nil)
	fsSlow := v.add(fs, okFs)
	aw, okAw := e.metric("disk.f_await_ms", aggMax, diskAwaitMs, nil)
	if w, ok := e.metric("disk.w_await_ms", aggMax, diskAwaitMs, nil); ok && (!okAw || w.Value > aw.Value) {
		aw, okAw = w, true
	}
	awSlow := v.add(aw, okAw)
	psi, okPsi := e.metric("psi.full_pct", aggMax, psiIOFullPct, func(s Series) bool { return s.Label("resource") == "io" })
	psiHigh := v.add(psi, okPsi)
	tc, okTc := e.metric("fbtrace.max_commit_ms", aggMax, traceCommitMs, nil)
	traceSlow := v.add(tc, okTc)

	symptom := stalled || probeSlow || traceSlow
	k := hits(probeSlow, fsSlow, awSlow, psiHigh, traceSlow)
	if !symptom || k == 0 {
		if !symptom && hits(fsSlow, awSlow, psiHigh) > 0 {
			v.Summary = "The disk was slow, but no request or commit waited long for it."
		}
		return v
	}
	conf := 0.45 + 0.15*float64(k)
	if !probeSlow {
		// Without the probe's own commit, a long wait may be a lock.
		if p, ok := e.metric("fblock.pending_owners", aggMax, 0, nil); ok && p.Hit {
			conf -= 0.2
		}
	}
	var why []string
	if probeSlow {
		why = append(why, "fb-probe's own commit took "+fmtVal(probe.Value, "ms"))
	}
	if traceSlow {
		why = append(why, "application commits took up to "+fmtVal(tc.Value, "ms"))
	}
	if fsSlow {
		why = append(why, "fsync p95 "+fmtVal(fs.Value, "ms"))
	}
	if awSlow {
		why = append(why, aw.Metric+" "+fmtVal(aw.Value, "ms"))
	}
	if psiHigh {
		why = append(why, "I/O pressure (PSI full) "+fmtVal(psi.Value, "%"))
	}
	v.fire(conf, "Writes waited for the disk to sync: "+strings.Join(why, ", ")+".")
	v.Hint = "Check the disk or dataset under the database (sync latency, other writers, SMR disks, ZFS sync settings)."
	return v
}

func ruleLock(e *Env) Verdict {
	v := e.verdict()
	pend, okP := e.metric("fblock.pending_owners", aggMax, 0, nil)
	pending := v.add(pend, okP)
	samples := 0
	for _, s := range e.S("fblock.pending_owners") {
		samples = max(samples, s.Above(0))
	}
	conflicts := 0
	var conflictMsg string
	for _, r := range e.rows("fb_trace_event", `SELECT COUNT(*) AS n, MAX(error) AS msg FROM fb_trace_event
		WHERE ts BETWEEN ? AND ? AND failed = 1 AND (error LIKE '%lock conflict%' OR error LIKE '%deadlock%'
		OR error LIKE '%update conflicts%')`, e.From, e.To) {
		conflicts, conflictMsg = int(i64(r["n"])), txt(r["msg"])
	}
	if lc, ok := e.metric("fbtrace.lock_conflicts", aggMax, 0, nil); ok {
		v.add(lc, ok)
		if lc.Hit && conflicts == 0 {
			conflicts = int(lc.Value)
		}
	}
	if conflicts > 0 {
		v.Evidence = append(v.Evidence, Evidence{Module: "fb-trace", Metric: "failed statements (lock conflict)",
			Value: float64(conflicts), Hit: true, Text: fmt.Sprintf("%d statements failed with a lock conflict: %s",
				conflicts, SanitizeError(firstLine(conflictMsg)))})
	}
	stall, okStall := e.stall()
	stalled := v.add(stall, okStall)
	var conf float64
	switch {
	case pending && samples >= sustainedPoints:
		conf = 0.7
	case pending:
		conf = 0.5
	case conflicts > 0:
		conf = 0.45
	default:
		return v
	}
	if conflicts > 0 && pending {
		conf += 0.15
	}
	if stalled {
		conf += 0.05
	}
	summary := fmt.Sprintf("Requests waited for locks held by another transaction (%d owner(s) waiting at most, in %d samples).",
		int(pend.Value), samples)
	if !pending {
		summary = fmt.Sprintf("%d statements failed on a lock conflict.", conflicts)
	}
	if h := e.holder(); h != "" {
		summary += " " + h
	} else if b := e.blocker(); b != "" {
		summary += " " + b
	}
	v.fire(conf, summary)
	v.Hint = "Find the transaction that holds the lock: keep transactions short, use lock timeouts (WAIT n) instead of WAIT."
	return v
}

var reConcurrentTx = regexp.MustCompile(`concurrent transaction number is (\d+)`)

// holder names the transaction that held the lock, from the conflict errors
// ("concurrent transaction number is N"; the most frequent one), with its
// client and age from the MON$ snapshots; "" when the errors name none.
func (e *Env) holder() string {
	count := map[int64]int{}
	var best int64
	for _, r := range e.rows("fb_trace_event", `SELECT error FROM fb_trace_event WHERE ts BETWEEN ? AND ? AND failed = 1
		AND error LIKE '%concurrent transaction number is%' LIMIT 500`, e.From, e.To) {
		m := reConcurrentTx.FindStringSubmatch(txt(r["error"]))
		if m == nil {
			continue
		}
		n, _ := strconv.ParseInt(m[1], 10, 64)
		count[n]++
		if count[n] > count[best] {
			best = n
		}
	}
	if best == 0 {
		return ""
	}
	text := fmt.Sprintf("The lock was held by transaction %d", best)
	for _, r := range e.rows("fb_transaction", `SELECT ip, MAX(age_s) AS age FROM fb_transaction
		WHERE tra_id = ? AND ts BETWEEN ? AND ?`, best, e.From-IncidentPad.Milliseconds(), e.To) {
		var parts []string
		if ip := txt(r["ip"]); ip != "" {
			parts = append(parts, "client "+ip)
		}
		if age := f64(r["age"]); age > 0 {
			parts = append(parts, "open at least "+fmtVal(age, "s"))
		}
		if len(parts) > 0 {
			text += " (" + strings.Join(parts, ", ") + ")"
		}
	}
	return text + "."
}

// blocker names the oldest transaction in the window and its client.
func (e *Env) blocker() string {
	// Read-only read-committed transactions (and the engine's own, like the
	// garbage collector's) do not hold back garbage collection.
	for _, r := range e.rows("fb_transaction", `SELECT tra_id, ip, MAX(age_s) AS age FROM fb_transaction
		WHERE ts BETWEEN ? AND ? AND COALESCE(ip, '') <> ''
		AND NOT (COALESCE(read_only, 0) = 1 AND COALESCE(isolation, '') LIKE 'read committed%')
		GROUP BY tra_id ORDER BY age DESC LIMIT 1`, e.From, e.To) {
		if age := f64(r["age"]); age > 0 {
			who := ""
			if ip := txt(r["ip"]); ip != "" {
				who = ", client " + ip
			}
			return fmt.Sprintf("Oldest transaction: %d, %s old%s.", i64(r["tra_id"]), fmtVal(age, "s"), who)
		}
	}
	return ""
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.TrimSpace(s)
}

func ruleSlowQuery(e *Env) Verdict {
	v := e.verdict()
	rows := e.rows("fb_trace_event", `SELECT ts, duration_ms, reads, fetches, sql, plan, object, failed FROM fb_trace_event
		WHERE event = 'statement' AND ts BETWEEN ? AND ? AND duration_ms > 0 ORDER BY duration_ms DESC LIMIT 200`, e.From, e.To)
	if len(rows) == 0 {
		return v
	}
	type group struct {
		kind, obj, fp       string
		n                   int
		maxMs, fetches, rds float64
		natural, heavy      bool
		at                  int64
	}
	groups := map[string]*group{}
	var order []*group
	for _, r := range rows {
		sql := txt(r["sql"])
		fp := Fingerprint(sql)
		g := groups[fp]
		if g == nil {
			g = &group{kind: Kind(sql), obj: Object(sql), fp: fp}
			if g.obj == "" {
				g.obj = txt(r["object"])
			}
			groups[fp] = g
			order = append(order, g)
		}
		ms := f64(r["duration_ms"])
		g.n++
		if ms > g.maxMs {
			g.maxMs, g.at = ms, i64(r["ts"])
		}
		fetches, reads := f64(r["fetches"]), f64(r["reads"])
		g.fetches, g.rds = max(g.fetches, fetches), max(g.rds, reads)
		if ms > 0 && (fetches/(ms/1000) >= heavyFetchesS || reads >= heavyReads) {
			g.heavy = true
		}
		if strings.Contains(strings.ToUpper(txt(r["plan"])), "NATURAL") {
			g.natural = true
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].heavy != order[j].heavy {
			return order[i].heavy
		}
		return order[i].maxMs > order[j].maxMs
	})
	g := order[0]
	name := g.kind
	if g.obj != "" {
		name += " " + g.obj
	}
	name += " [" + g.fp + "]"
	for i, o := range order {
		if i == 5 {
			break
		}
		n := o.kind
		if o.obj != "" {
			n += " " + o.obj
		}
		v.Evidence = append(v.Evidence, Evidence{Module: "fb-trace", Metric: "statement " + o.fp, Value: o.maxMs, Unit: "ms",
			TS: o.at, Hit: o.heavy, Text: fmt.Sprintf("%s [%s]: %d× slow, max %s, up to %.0f fetches, %.0f reads%s%s", n, o.fp,
				o.n, fmtVal(o.maxMs, "ms"), o.fetches, o.rds, map[bool]string{true: ", full table scan", false: ""}[o.natural],
				map[bool]string{true: "", false: " (mostly waiting, little work)"}[o.heavy])})
	}
	switch {
	case g.heavy && g.natural:
		v.fire(0.85, fmt.Sprintf("Statement %s ran up to %s reading many rows with a full table scan.", name, fmtVal(g.maxMs, "ms")))
		v.Hint = "A missing index is likely: check the statement's plan in fbmon's UI (not in this report)."
	case g.heavy:
		v.fire(0.65, fmt.Sprintf("Statement %s ran up to %s doing a lot of work (%.0f fetches).", name, fmtVal(g.maxMs, "ms"), g.fetches))
		v.Hint = "Check the statement's plan and indexes in fbmon's UI."
	default:
		v.fire(0.25, fmt.Sprintf("Statement %s took up to %s but did little work: it waited for something else.", name, fmtVal(g.maxMs, "ms")))
	}
	return v
}

func ruleClient(e *Env) Verdict {
	v := e.verdict()
	if e.Incident == nil && len(e.Marks) == 0 {
		v.Status = StatusNotEvaluated
		v.Summary = "Needs an incident or a mark: think-time is kept only around them."
		return v
	}
	th := e.ClientGapMs
	gap := Evidence{}
	ok := false
	// A connection whose longest pause repeats is a poller (fbmon itself,
	// a monitoring tool, a timer in the program), not a person waiting at a
	// slow PC. Shorter pauses do not count against it: a mark or an incident
	// starts an extra fb-mon cycle and cuts fbmon's pause short, but a poller
	// never waits longer than its period.
	type flow struct{ durs []float64 }
	flows := map[string]*flow{}
	rows := e.rows("net_stall", `SELECT ts, client_ip, client_port, duration_ms FROM net_stall
		WHERE kind = 'client' AND ts BETWEEN ? AND ? ORDER BY duration_ms DESC LIMIT 500`, e.From, e.To)
	key := func(r map[string]any) string { return fmt.Sprintf("%s:%d", txt(r["client_ip"]), i64(r["client_port"])) }
	for _, r := range rows {
		f := flows[key(r)]
		if f == nil {
			f = &flow{}
			flows[key(r)] = f
		}
		f.durs = append(f.durs, f64(r["duration_ms"]))
	}
	period := func(f *flow) float64 { return slices.Max(f.durs) }
	periodic := func(f *flow) bool {
		p, n := period(f), 0
		for _, d := range f.durs {
			if p-d <= max(250, 0.03*p) {
				n++
			}
		}
		return n >= 2
	}
	var pollers []string
	for k, f := range flows {
		if periodic(f) {
			pollers = append(pollers, fmt.Sprintf("%s every %s", k, fmtVal(period(f), "ms")))
		}
	}
	for _, r := range rows {
		if periodic(flows[key(r)]) {
			continue
		}
		d := f64(r["duration_ms"])
		gap = Evidence{Module: "net-latency", Metric: "client think time", Value: d, Unit: "ms", Threshold: th, Hit: d >= th,
			TS: i64(r["ts"]), Text: fmt.Sprintf("client %s sent nothing for %s after an answer, at %s", txt(r["client_ip"]),
				fmtVal(d, "ms"), fmtClock(i64(r["ts"])))}
		ok = true
		break
	}
	long := v.add(gap, ok)
	if len(pollers) > 0 {
		sort.Strings(pollers)
		v.Evidence = append(v.Evidence, Evidence{Module: "net-latency", Metric: "pollers",
			Text: "left out, regular pauses (pollers): " + strings.Join(pollers, ", ")})
	}
	stall, okStall := e.stall()
	stalled := v.add(stall, okStall)
	probe, okProbe := e.metric("fbprobe.commit_ms", aggMax, float64(e.Th.ProbeCommitMs), nil)
	probeSlow := v.add(probe, okProbe)
	if !long || stalled || probeSlow {
		return v
	}
	conf := 0.6
	if okStall && stall.Value < 1000 {
		conf = 0.7
	}
	v.fire(conf, "The server answered fast; the client then sat idle for "+fmtVal(gap.Value, "ms")+": the delay is in the client PC or program.")
	v.Hint = "Look at the client PC (CPU, antivirus, the program itself), not the server."
	return v
}

func ruleNetwork(e *Env) Verdict {
	v := e.verdict()
	// connected says whether a client had one TCP connection open across ts
	// (the same address and port seen before and after it, tcp-stats). A
	// client that left, or whose address a short-lived client had, answers
	// no pings, which is not a network problem. Without tcp_conn rows it
	// falls back to a TCP sample within clientSeenMs; without tcp-stats data
	// every sample counts.
	type span struct{ first, last int64 }
	spans := map[string]map[int64]*span{}
	for _, r := range e.rows("tcp_conn", `SELECT client_ip, client_port, MIN(ts) AS first, MAX(ts) AS last FROM tcp_conn
		WHERE ts BETWEEN ? AND ? GROUP BY client_ip, client_port`, e.From-clientSeenMs, e.To+clientSeenMs) {
		ip := txt(r["client_ip"])
		if spans[ip] == nil {
			spans[ip] = map[int64]*span{}
		}
		spans[ip][i64(r["client_port"])] = &span{i64(r["first"]), i64(r["last"])}
	}
	near := map[string][]int64{}
	for _, s := range e.S("tcp.client_rtt_ms") {
		near[s.Label("ip")] = append(near[s.Label("ip")], s.TS...)
	}
	connected := func(ip string, ts int64) bool {
		if len(spans) > 0 {
			for _, sp := range spans[ip] {
				if sp.first <= ts && sp.last >= ts {
					return true
				}
			}
			return false
		}
		if len(near) == 0 {
			return true
		}
		for _, t := range near[ip] {
			if t >= ts-clientSeenMs && t <= ts+clientSeenMs {
				return true
			}
		}
		return false
	}
	sustained := func(name string, th float64, onlyConnected bool) (Evidence, bool) {
		var best Evidence
		ok := false
		for _, s := range e.S(name) {
			n := 0
			for i, x := range s.V {
				if x > th && (!onlyConnected || i >= len(s.TS) || connected(s.Label("ip"), s.TS[i])) {
					n++
				}
			}
			hits := n
			if n < sustainedPoints {
				n = 0 // a single spike is not a network problem
			}
			mx, at := s.Max()
			ev := Evidence{Module: s.Module, Metric: name + "{" + labelText(s.Labels) + "}", Value: mx, Unit: s.Unit,
				Threshold: th, TS: at, Hit: n > 0,
				Text: fmt.Sprintf("%s{%s} max %s, over %s in %d of %d samples", name, labelText(s.Labels),
					fmtVal(mx, s.Unit), fmtVal(th, s.Unit), hits, len(s.V))}
			if !ok || (ev.Hit && !best.Hit) || (ev.Hit == best.Hit && mx > best.Value) {
				best, ok = ev, true
			}
		}
		return best, ok
	}
	rtt := v.add(sustained("ping.rtt_ms", pingRTTMs, false))
	loss := v.add(sustained("ping.loss_pct", 0, true))
	trtt := v.add(sustained("tcp.client_rtt_ms", tcpRTTMs, false))
	retr := v.add(sustained("tcp.client_retrans", 0, false))
	nretr := v.add(sustained("net.retrans_s", 0, false))
	// Ping loss alone (TCP shows no retransmits and no slow round trips)
	// is filtered or rate-limited ICMP, or a client that comes and goes:
	// the application's connections did not suffer, so it does not count.
	if loss && !rtt && !trtt && !retr && !nretr {
		loss = false
		v.Evidence = append(v.Evidence, Evidence{Module: "ping", Metric: "ping.loss_pct",
			Text: "ping loss without any TCP symptom is not counted (ICMP filtered, or clients that come and go)"})
	}
	score := 0.3*b2f(rtt) + 0.3*b2f(loss) + 0.2*b2f(trtt) + 0.15*b2f(retr || nretr)
	if score < 0.3 {
		return v
	}
	var why []string
	if rtt || trtt {
		why = append(why, "round trips to the client were slow")
	}
	if loss {
		why = append(why, "pings were lost")
	}
	if retr || nretr {
		why = append(why, "TCP segments were retransmitted")
	}
	v.fire(0.25+score, "The network to the client was the problem: "+strings.Join(why, ", ")+".")
	v.Hint = "Check the client's cable, switch port, Wi-Fi or VPN."
	return v
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func rulePressure(e *Env) Verdict {
	v := e.verdict()
	res := func(r string) func(Series) bool { return func(s Series) bool { return s.Label("resource") == r } }
	cpu := v.add(e.metric("psi.some_pct", aggP95, psiCPUSomePct, res("cpu")))
	mem := v.add(e.metric("psi.full_pct", aggP95, psiMemFullPct, res("memory")))
	steal := v.add(e.metric("cpu.steal_pct", aggP95, cpuStealPct, nil))
	swap := v.add(e.metric("swap.used_mb", aggGrowth, swapGrowthMB, nil))
	thr := v.add(e.metric("cg.throttled_pct", aggP95, cgThrottledPct, nil))
	lim := v.add(e.metric("cg.mem_limit_pct", aggMax, cgMemLimitPct, nil))
	oom := v.add(e.metric("cg.oom_kills", aggMax, 0, nil))
	k := hits(cpu, mem, steal, swap, thr, lim, oom)
	if k == 0 {
		return v
	}
	var why []string
	for _, ev := range v.Evidence {
		if ev.Hit {
			why = append(why, ev.Text)
		}
	}
	v.fire(min(0.9, 0.3+0.2*float64(k)), "The host or a container was short of CPU or memory: "+strings.Join(why, "; ")+".")
	v.Hint = "Check what else runs on the host (VMs, apps, scrubs) and the containers' CPU and memory limits (cg.* metrics)."
	return v
}

func ruleLongTx(e *Env) Verdict {
	v := e.verdict()
	age, okAge := e.metric("fb.oldest_tx_age_s", aggMax, longTxS, nil)
	old := v.add(age, okAge)
	gap, okGap := e.metric("fb.gap", aggGrowth, gapGrowth, nil)
	growing := v.add(gap, okGap)
	bo := v.add(e.metric("fb.backouts_s", aggP95, backoutsPerS, nil))
	pu := v.add(e.metric("fb.purges_s", aggP95, backoutsPerS, nil))
	var conf float64
	switch {
	case old:
		conf = 0.75
	case okAge && age.Value >= longishTxS && growing:
		conf = 0.55
	case growing:
		conf = 0.3
	default:
		return v
	}
	if growing && old {
		conf += 0.1
	}
	if bo || pu {
		conf += 0.05
	}
	summary := fmt.Sprintf("A transaction stayed open for %s", fmtVal(age.Value, "s"))
	if growing {
		summary += fmt.Sprintf(" while the gap (Next − OAT) grew by %.0f", gap.Value)
	}
	summary += ": old record versions pile up and every reader pays for them."
	if b := e.blocker(); b != "" {
		summary += " " + b
	}
	v.fire(conf, summary)
	v.Hint = "Find the client that keeps the transaction open (often a report or a form left open) and commit it; consider read-committed read-only transactions for readers."
	return v
}

// notBuilt is a rule whose module comes with a later milestone (M8).
// symptom returns the worst sign that requests waited: a server response
// stall, fb-probe's own slow commit or a slow application commit; ok is
// false when there was none.
func (e *Env) symptom() (Evidence, bool) {
	var best Evidence
	found := false
	consider := func(ev Evidence, ok bool) {
		if ok && ev.Hit && (!found || ev.Value/ev.Threshold > best.Value/best.Threshold) {
			best, found = ev, true
		}
	}
	consider(e.stall())
	consider(e.metric("fbprobe.commit_ms", aggMax, float64(e.Th.ProbeCommitMs), nil))
	consider(e.metric("fbtrace.max_commit_ms", aggMax, traceCommitMs, nil))
	return best, found
}

func ruleZFS(e *Env) (v Verdict) {
	v = e.verdict()
	// every txg whose sync overlapped the window (ts is when it finished)
	rows := e.rows("zfs_txg", `SELECT ts, pool, txg, stime_ms, ndirty FROM zfs_txg WHERE ts >= ? AND ts - stime_ms <= ?
		AND stime_ms > ? ORDER BY stime_ms DESC LIMIT 20`, e.From, e.To, txgSlowishMs)
	// the write throttle: ZFS slows (delay) or stops (over max) writers
	// when dirty data outgrows what the pool syncs
	throttle := func() {
		if ev, ok := e.metric("zfs.tx_over_max_s", aggMax, 0, nil); ok && ev.Hit {
			ev.Text += ": writes stopped until a txg synced (dirty data at zfs_dirty_data_max)"
			v.add(ev, ok)
		} else if ev, ok := e.metric("zfs.tx_delayed_s", aggMax, 0, nil); ok && ev.Hit {
			ev.Text += ": ZFS slowed writers down (write throttle)"
			v.add(ev, ok)
		}
	}
	if len(rows) == 0 {
		if ev, ok := e.metric("zfs.txg_sync_max_ms", aggMax, txgSlowMs, nil); ok {
			v.add(ev, ok)
		}
		throttle()
		return v
	}
	defer throttle()
	worst := rows[0]
	ms := f64(worst["stime_ms"])
	v.Evidence = append(v.Evidence, Evidence{Module: "zfs", Metric: "zfs_txg", Value: ms, Unit: "ms", Threshold: txgSlowMs,
		TS: i64(worst["ts"]), Hit: ms > txgSlowMs,
		Text: fmt.Sprintf("pool %s txg %d synced in %s (%s dirty) at %s; %d txg(s) over %s", txt(worst["pool"]),
			i64(worst["txg"]), fmtVal(ms, "ms"), fmtVal(f64(worst["ndirty"])/(1<<20), "MiB"), fmtClock(i64(worst["ts"])),
			len(rows), fmtVal(txgSlowishMs, "ms"))})
	sym, okSym := e.symptom()
	if okSym {
		v.Evidence = append(v.Evidence, sym)
	}
	if !okSym && e.Incident == nil {
		v.Summary = "ZFS synced slowly, but no request or commit waited long for it."
		return v
	}
	near := e.Incident != nil
	for _, r := range rows {
		end := i64(r["ts"])
		start := end - int64(f64(r["stime_ms"]))
		if f64(r["stime_ms"]) > txgSlowMs && okSym && sym.TS >= start-nearSymptomMs && sym.TS <= end+nearSymptomMs {
			near = true
		}
	}
	var conf float64
	switch {
	case ms > txgSlowMs && near:
		conf = 0.85
	case ms > txgSlowMs:
		conf = 0.6
	default:
		conf = 0.45
	}
	sum := fmt.Sprintf("ZFS took %s to write a transaction group to pool %s: every sync write waited for it.",
		fmtVal(ms, "ms"), txt(worst["pool"]))
	if jobs := e.poolJobs(txt(worst["pool"])); len(jobs) > 0 {
		sum += " It happened during " + strings.Join(jobs, ", ") + " (R9)."
	}
	v.fire(conf, sum)
	v.Hint = "Find what loads the pool (scrub, snapshots, other apps' writes, an SMR or failing disk); " +
		"check the pool's disks' latency and sync settings of the database dataset."
	return v
}

func ruleJobs(e *Env) Verdict {
	v := e.verdict()
	rows := e.rows("truenas_job", `SELECT ts_start, ts_end, method, description, state FROM truenas_job
		WHERE heavy = 1 AND ts_start <= ? AND (ts_end IS NULL OR ts_end >= ?) ORDER BY ts_start LIMIT 20`, e.To, e.From)
	if len(rows) == 0 {
		return v
	}
	scan := false
	var names []string
	for _, r := range rows {
		m := txt(r["method"])
		if strings.HasPrefix(m, "pool.scan.") {
			scan = true
		}
		name := txt(r["description"])
		if name == "" {
			name = m
		}
		end := "still running"
		if i64(r["ts_end"]) > 0 {
			end = "until " + fmtClock(i64(r["ts_end"]))
		}
		names = append(names, name)
		v.Evidence = append(v.Evidence, Evidence{Module: "truenas-jobs", Metric: "truenas_job", Hit: true, TS: i64(r["ts_start"]),
			Text: fmt.Sprintf("%s (%s) from %s, %s", name, m, fmtClock(i64(r["ts_start"])), end)})
	}
	sym, okSym := e.symptom()
	if okSym {
		v.Evidence = append(v.Evidence, sym)
	}
	if !okSym && e.Incident == nil {
		v.Summary = strings.Join(names, ", ") + " ran, but no request or commit waited long."
		return v
	}
	conf := 0.5
	if scan {
		conf = 0.6
	}
	psi := v.add(e.metric("psi.full_pct", aggMax, psiIOFullPct, func(s Series) bool { return s.Label("resource") == "io" }))
	aw := v.add(e.metric("disk.w_await_ms", aggMax, diskAwaitMs, nil))
	if psi || aw {
		conf += 0.15
	}
	// ZFS stalled (R8) on a pool the job loads: the job is the cause behind the stall
	for _, t := range e.rows("zfs_txg", `SELECT ts, pool, stime_ms FROM zfs_txg WHERE ts >= ? AND ts - stime_ms <= ?
		AND stime_ms > ? ORDER BY stime_ms DESC LIMIT 20`, e.From, e.To, txgSlowMs) {
		pool := txt(t["pool"])
		if len(e.poolJobs(pool)) == 0 {
			continue
		}
		ms := f64(t["stime_ms"])
		v.Evidence = append(v.Evidence, Evidence{Module: "zfs", Metric: "zfs_txg", Value: ms, Unit: "ms", Threshold: txgSlowMs,
			TS: i64(t["ts"]), Hit: true, Text: fmt.Sprintf("pool %s took %s to sync a txg meanwhile (R8)", pool, fmtVal(ms, "ms"))})
		conf = 0.9
		break
	}
	v.fire(conf, "Background work on the NAS ran during the hang: "+strings.Join(names, ", ")+".")
	v.Hint = "Move scrubs, snapshots, replication and app updates out of working hours (TrueNAS → Data Protection)."
	return v
}

// poolJobs names the heavy TrueNAS jobs in the window that load pool: a scan
// ("scrub of pool tank") of that pool, or a job not tied to one pool.
func (e *Env) poolJobs(pool string) []string {
	var names []string
	for _, r := range e.rows("truenas_job", `SELECT method, description FROM truenas_job
		WHERE heavy = 1 AND ts_start <= ? AND (ts_end IS NULL OR ts_end >= ?) ORDER BY ts_start LIMIT 20`, e.To, e.From) {
		name := txt(r["description"])
		if name == "" {
			name = txt(r["method"])
		}
		if strings.HasPrefix(txt(r["method"]), "pool.scan.") && !strings.HasSuffix(name, " of pool "+pool) {
			continue
		}
		names = append(names, name)
	}
	return names
}

func ruleEvents(e *Env) Verdict {
	v := e.verdict()
	if len(e.Ports) < 2 {
		v.Status = StatusNotEvaluated
		v.Summary = "tcp-stats watches no event port."
		return v
	}
	mainPort, evPort := e.Ports[0], e.Ports[1]
	main, events := map[string]bool{}, map[string]bool{}
	for _, r := range e.rows("tcp_conn", `SELECT DISTINCT client_ip, server_port FROM tcp_conn
		WHERE ts BETWEEN ? AND ? AND state = 'ESTABLISHED'`, e.From, e.To) {
		switch uint16(i64(r["server_port"])) {
		case mainPort:
			main[txt(r["client_ip"])] = true
		case evPort:
			events[txt(r["client_ip"])] = true
		}
	}
	var missing []string
	for ip := range main {
		if !events[ip] {
			missing = append(missing, ip)
		}
	}
	sort.Strings(missing)
	if len(main) == 0 {
		return v
	}
	v.Evidence = append(v.Evidence, Evidence{Module: "tcp-stats", Metric: "clients without an event connection",
		Value: float64(len(missing)), Hit: len(missing) > 0,
		Text: fmt.Sprintf("%d of %d clients on port %d had no connection on port %d: %s", len(missing), len(main),
			mainPort, evPort, strings.Join(missing, ", "))})
	if len(missing) == 0 {
		return v
	}
	v.fire(0.5, fmt.Sprintf("%d client(s) connected to port %d without an event channel on port %d.", len(missing), mainPort, evPort))
	v.Hint = fmt.Sprintf("If the program uses Firebird events, check RemoteAuxPort = %d in firebird.conf and the firewall between client and server. Monitoring tools and scripts need no events.", evPort)
	return v
}

func ruleConfig(e *Env) Verdict {
	v := e.verdict()
	conf := 0.0
	var why []string
	var hints []string
	fw := ""
	for _, r := range e.rows("config_change", `SELECT new FROM config_change WHERE key = 'forced_writes' AND ts <= ?
		ORDER BY ts DESC LIMIT 1`, e.To) {
		fw = strings.ToLower(txt(r["new"]))
	}
	if fw != "" {
		off := fw == "off" || fw == "0" || fw == "false"
		v.Evidence = append(v.Evidence, Evidence{Module: "fb-header", Metric: "forced_writes", Hit: off,
			Text: "forced writes: " + fw})
		if off {
			conf = 0.7
			why = append(why, "forced writes are off: a power loss or crash can corrupt the database")
			hints = append(hints, "turn forced writes on (gfix -write sync); fix slow syncs at the disk instead")
		}
	}
	if !e.Avail["smart"] {
		v.Evidence = append(v.Evidence, Evidence{Module: "smart", Metric: "SMR / load cycles",
			Text: "SMR disks and load cycles: not evaluated (module smart not available)"})
		if conf > 0 {
			v.fire(conf, upperFirst(strings.Join(why, "; "))+".")
			v.Hint = upperFirst(strings.Join(hints, "; ")) + "."
		}
		return v
	}
	// the newest reading of each disk up to the end of the window
	disks := e.rows("smart_snapshot", `SELECT COALESCE(s.name, s.dev) AS dev, s.model, s.smr, s.smr_reason, s.load_cycles_h
		FROM smart_snapshot s WHERE s.state = 'ok' AND s.ts = (SELECT MAX(ts) FROM smart_snapshot
		WHERE COALESCE(disk_id, dev) = COALESCE(s.disk_id, s.dev) AND state = 'ok' AND ts <= ?)`, e.To)
	written := map[string]float64{}
	for _, s := range e.S("disk.w_s") {
		mx, _ := s.Max()
		written[s.Disk()] = mx
	}
	var smr, smrWritten, cycling []string
	for _, d := range disks {
		dev, model := txt(d["dev"]), txt(d["model"])
		if i64(d["smr"]) == 1 {
			smr = append(smr, dev)
			hit := written[dev] > 0
			if hit {
				smrWritten = append(smrWritten, dev)
			}
			v.Evidence = append(v.Evidence, Evidence{Module: "smart", Metric: "smr{dev=" + dev + "}", Hit: true,
				Text: fmt.Sprintf("%s %s is SMR (%s)%s", dev, model, txt(d["smr_reason"]),
					map[bool]string{true: fmt.Sprintf(", written up to %.0f/s in the range", written[dev]), false: ""}[hit])})
		}
	}
	if lc, ok := e.metric("smart.load_cycles_per_h", aggMax, loadCyclesPerH, nil); ok {
		v.add(lc, ok)
		if lc.Hit {
			cycling = append(cycling, lc.Metric)
		}
	} else {
		for _, d := range disks {
			if r := f64(d["load_cycles_h"]); r > loadCyclesPerH {
				cycling = append(cycling, txt(d["dev"]))
				v.Evidence = append(v.Evidence, Evidence{Module: "smart", Metric: "load_cycles_h", Value: r, Unit: "/h",
					Threshold: loadCyclesPerH, Hit: true, Text: fmt.Sprintf("%s parks its heads %.0f times an hour", txt(d["dev"]), r)})
			}
		}
	}
	switch {
	case len(smrWritten) > 0:
		conf = max(conf, 0.65)
		why = append(why, "SMR disk(s) "+strings.Join(smrWritten, ", ")+" took writes: they stall for seconds while they rewrite shingles")
		hints = append(hints, "keep the database off SMR disks (move it to a pool of CMR disks or SSDs)")
	case len(smr) > 0:
		conf = max(conf, 0.45)
		why = append(why, "SMR disk(s) "+strings.Join(smr, ", ")+" in the system")
		hints = append(hints, "make sure the database's pool has no SMR disks")
	}
	if len(cycling) > 0 {
		conf = max(conf, 0.5)
		why = append(why, fmt.Sprintf("more than %.0f load cycles an hour (%s): the heads park and unpark, every unpark costs latency", loadCyclesPerH, strings.Join(cycling, ", ")))
		hints = append(hints, "turn off aggressive head parking (APM 254 or 255, or the vendor's idle timer, e.g. WD idle3)")
	}
	if conf > 0 {
		v.fire(conf, upperFirst(strings.Join(why, "; "))+".")
		v.Hint = upperFirst(strings.Join(hints, "; ")) + "."
	}
	return v
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// rulePoolHealth (R12): pool devices with errors, not ONLINE, or with slow
// I/Os, from zpool status; and what the last scrub repaired.
func rulePoolHealth(e *Env) Verdict {
	v := e.verdict()
	if !e.Data.Has("zfs_vdev") {
		v.Summary = "No zpool status data (the image needs zpool and the container /dev/zfs, ADR 004)."
		return v
	}
	last := func(at int64) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, r := range e.rows("zfs_vdev", `SELECT v.* FROM zfs_vdev v WHERE v.ts = (SELECT MAX(ts) FROM zfs_vdev
			WHERE pool = v.pool AND vdev = v.vdev AND ts <= ?)`, at) {
			out[txt(r["pool"])+"/"+txt(r["vdev"])] = r
		}
		return out
	}
	pools := map[string]bool{}
	for _, s := range e.S("zfs.pool_errors") {
		pools[s.Label("pool")] = true
	}
	if len(pools) == 0 {
		v.Summary = "zpool status did not run in the range."
		return v
	}
	errs := func(r map[string]any) int64 {
		return i64(r["read_errors"]) + i64(r["write_errors"]) + i64(r["checksum_errors"])
	}
	before := last(e.From - 1)
	now := last(e.To)
	keys := make([]string, 0, len(now))
	for k := range now {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	conf := 0.0
	var bad, growing, erring, slow []string
	for _, k := range keys {
		r := now[k]
		pool, dev, state := txt(r["pool"]), txt(r["vdev"]), txt(r["state"])
		if !pools[pool] {
			continue
		}
		n := errs(r)
		var grew int64
		if b, ok := before[k]; ok {
			grew = max(0, n-errs(b))
		}
		name := pool + "/" + dev
		switch {
		case state != "ONLINE" && state != "":
			bad = append(bad, name+" "+state)
			conf = max(conf, 0.9)
		case grew > 0:
			growing = append(growing, fmt.Sprintf("%s +%d", name, grew))
			conf = max(conf, 0.8)
		case n > 0:
			erring = append(erring, fmt.Sprintf("%s %d", name, n))
			conf = max(conf, 0.6)
		}
		if s := i64(r["slow_ios"]); s > 0 {
			slow = append(slow, fmt.Sprintf("%s %d", name, s))
			conf = max(conf, 0.6)
		}
		if n > 0 || state != "ONLINE" || i64(r["slow_ios"]) > 0 {
			v.Evidence = append(v.Evidence, Evidence{Module: "zfs", Metric: "zfs_vdev{pool=" + pool + ",device=" + dev + "}",
				Value: float64(n), Hit: true, TS: i64(r["ts"]),
				Text: fmt.Sprintf("%s %s: %s, errors read %d / write %d / checksum %d, slow I/Os %d%s", pool, dev, state,
					i64(r["read_errors"]), i64(r["write_errors"]), i64(r["checksum_errors"]), i64(r["slow_ios"]),
					map[bool]string{true: fmt.Sprintf(", %d new in the range", grew), false: ""}[grew > 0])})
		}
	}
	for _, r := range e.rows("config_change", `SELECT key, new FROM config_change c WHERE key LIKE 'zfs pool % scan'
		AND ts = (SELECT MAX(ts) FROM config_change WHERE key = c.key AND ts <= ?)`, e.To) {
		pool := strings.TrimSuffix(strings.TrimPrefix(txt(r["key"]), "zfs pool "), " scan")
		if s := txt(r["new"]); pools[pool] && s != "" {
			repaired := strings.Contains(s, "repaired") && !strings.Contains(s, "repaired 0 B")
			v.Evidence = append(v.Evidence, Evidence{Module: "zfs", Metric: "scan{pool=" + pool + "}", Hit: repaired,
				Text: "pool " + pool + ": last " + s})
		}
	}
	var why []string
	if len(bad) > 0 {
		why = append(why, "device(s) not ONLINE: "+strings.Join(bad, ", "))
	}
	if len(growing) > 0 {
		why = append(why, "errors grew in the range: "+strings.Join(growing, ", "))
	}
	if len(erring) > 0 {
		why = append(why, "devices with errors: "+strings.Join(erring, ", "))
	}
	if len(slow) > 0 {
		why = append(why, "slow I/Os (over 30 s): "+strings.Join(slow, ", "))
	}
	if conf > 0 {
		v.fire(conf, upperFirst(strings.Join(why, "; "))+". ZFS retries and repairs these from redundancy: every one costs latency.")
		v.Hint = "Counts are since import or the last zpool clear. Check the disks' SMART and their cabling, " +
			"controller or USB bridge; run a scrub, then zpool clear and watch whether the errors come back. " +
			"Replace a disk whose errors keep growing."
	}
	return v
}

// ruleLink (R13): a physical network interface ran at its link speed. All
// traffic on it queues, Firebird's too; the latency rules see only the effect.
func ruleLink(e *Env) Verdict {
	v := e.verdict()
	var busy []string
	conf := 0.0
	for _, s := range e.S("nic.util_pct") {
		hot := s.Above(linkBusyPct)
		mx, at := s.Max()
		ev := Evidence{Module: "host", Metric: "nic.util_pct{iface=" + s.Label("iface") + "}", Value: mx, Unit: "%",
			Threshold: linkBusyPct, TS: at, Hit: hot >= sustainedPoints,
			Text: fmt.Sprintf("%s at up to %s of its link (%d samples over %s)", s.Label("iface"), fmtVal(mx, "%"), hot,
				fmtVal(linkBusyPct, "%"))}
		if !ev.Hit {
			if mx > 50 {
				v.Evidence = append(v.Evidence, ev)
			}
			continue
		}
		dir := "receiving"
		if rx, tx := e.ifaceMax("nic.rx_mbit_s", s.Label("iface")), e.ifaceMax("nic.tx_mbit_s", s.Label("iface")); tx > rx {
			dir = "sending"
		}
		busy = append(busy, fmt.Sprintf("%s (%s, %d of %d samples)", s.Label("iface"), dir, hot, len(s.V)))
		v.Evidence = append(v.Evidence, ev)
		share := float64(hot) / float64(max(1, len(s.V)))
		conf = max(conf, 0.5+0.3*share)
	}
	if len(busy) > 0 {
		v.fire(conf, "The network link was full: "+strings.Join(busy, ", ")+
			". Everything else on that link, Firebird clients too, waited behind it.")
		v.Hint = "Find the transfer that fills the link (copy, backup, replication) and move it off hours, " +
			"limit its bandwidth, or give it its own interface; a faster link or a bond also helps."
	}
	return v
}

// ifaceMax is the largest value of a per-interface metric.
func (e *Env) ifaceMax(name, iface string) float64 {
	for _, s := range e.S(name) {
		if s.Label("iface") == iface {
			mx, _ := s.Max()
			return mx
		}
	}
	return 0
}
