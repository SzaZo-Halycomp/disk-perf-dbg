package report

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"strings"
	"time"
)

//go:embed report.html.tmpl
var reportTmpl string

type htmlView struct {
	R      Report
	MinTop float64
	loc    *time.Location
}

// T is a full time, C a clock time.
func (v htmlView) T(ms int64) string { return fmtTime(ms, v.loc) }
func (v htmlView) C(ms int64) string {
	if ms == 0 {
		return ""
	}
	return time.UnixMilli(ms).In(v.loc).Format("15:04:05")
}

func fmtDur(from, to int64) string {
	if to == 0 {
		return "still open"
	}
	d := time.Duration(to-from) * time.Millisecond
	if d < time.Minute {
		return fmt.Sprintf("%.0f s", d.Seconds())
	}
	return d.Round(time.Second).String()
}

func fmtNum(v float64) string {
	if v == float64(int64(v)) {
		return fmt.Sprintf("%d", int64(v))
	}
	if v >= 100 {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.2f", v)
}

func fmtStat(s Stat, unit string) string {
	if s.N == 0 {
		return "no data"
	}
	return fmt.Sprintf("avg %s, p95 %s, max %s", fmtVal(s.Avg, unit), fmtVal(s.P95, unit), fmtVal(s.Max, unit))
}

var funcs = template.FuncMap{
	"pct":  func(v float64) string { return fmt.Sprintf("%.0f %%", v*100) },
	"dash": func(s string) string { return strings.ReplaceAll(s, " ", "-") },
	"join": func(s []string) string { return strings.Join(s, ", ") },
	"num":  fmtNum,
	"val": func(v float64, unit string) string {
		if v == 0 {
			return "–"
		}
		return fmtVal(v, unit)
	},
	"stat": fmtStat,
	"dur":  fmtDur,
	"yn": func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	},
	"f": func(v int64) float64 { return float64(v) },
	// opt shows an optional value: "–" when it was not reported
	"opt": func(v *float64, unit string) string {
		if v == nil {
			return "–"
		}
		if unit == "" {
			return fmtNum(*v)
		}
		return fmtVal(*v, unit)
	},
}

func renderHTML(rep Report, loc *time.Location) ([]byte, error) {
	view := htmlView{R: rep, MinTop: MinTopConfidence, loc: loc}
	t, err := template.New("report").Funcs(funcs).Funcs(template.FuncMap{
		// the SVG is built from numbers and escaped labels
		"svg": func(c any) template.HTML {
			switch ch := c.(type) {
			case Chart:
				return template.HTML(svgChart(ch, loc))
			case *Chart:
				if ch != nil {
					return template.HTML(svgChart(*ch, loc))
				}
			}
			return ""
		},
	}).Parse(reportTmpl)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, view); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// renderMarkdown is ai/summary.md: the report as compact text for AI
// analysis.
func renderMarkdown(rep Report, loc *time.Location) string {
	v := htmlView{R: rep, loc: loc}
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	p("# %s\n\n", rep.Title)
	p("- Range: %s – %s (%s), %s", v.T(rep.Scope.From), v.T(rep.Scope.To), rep.TimeZone, rep.Scope.Kind)
	if rep.Run != nil {
		p(" \"%s\"", rep.Run.Name)
	}
	p("\n- Generated: %s by fbmon %s\n", v.T(rep.Generated), rep.Version)
	p("- Privacy: sql_detail %s (no SQL text, plans or parameters)", rep.SQLDetail)
	if rep.Anonymized {
		p("; client addresses replaced by PC-n")
	}
	p("\n\n## Top verdict\n\n")
	if t := rep.Top; t != nil {
		p("**%s %s** (confidence %.0f %%, %s window): %s\n", t.Rule, t.Title, t.Confidence*100, t.Window, t.Summary)
		for _, e := range t.Evidence {
			p("- %s%s: %s\n", hitMark(e.Hit), e.Module, e.Text)
		}
		if t.Hint != "" {
			p("\nNext step: %s\n", t.Hint)
		}
	} else {
		p("No clear cause found (no cause rule reached %.0f %%).\n", MinTopConfidence*100)
	}
	p("\n## All verdicts\n\n| Rule | Verdict | Kind | Status | Confidence | Summary |\n|---|---|---|---|---|---|\n")
	for _, x := range rep.Verdicts {
		conf := ""
		if x.Fired() {
			conf = fmt.Sprintf("%.0f %%", x.Confidence*100)
		}
		sum := x.Summary
		if len(x.Missing) > 0 {
			sum += " (no data from " + strings.Join(x.Missing, ", ") + ")"
		}
		p("| %s | %s | %s | %s | %s | %s |\n", x.Rule, x.Title, x.Kind, x.Status, conf, mdCell(sum))
	}
	for _, x := range rep.Verdicts {
		if !x.Fired() || (rep.Top != nil && x.Rule == rep.Top.Rule) {
			continue
		}
		p("\n### %s %s: evidence\n\n", x.Rule, x.Title)
		for _, e := range x.Evidence {
			p("- %s%s: %s\n", hitMark(e.Hit), e.Module, e.Text)
		}
	}
	p("\n## System\n\n")
	for _, kv := range rep.System.Config {
		p("- %s: %s\n", kv.Key, kv.Value)
	}
	if rep.System.DBSizeMB > 0 {
		p("- database size: %s MiB\n", fmtNum(rep.System.DBSizeMB))
	}
	for _, d := range rep.System.Disks {
		kind := "SSD"
		if d.Rotational {
			kind = "HDD"
		}
		name := d.Name
		if name != d.Dev {
			name += " (" + d.Dev + ")"
		}
		p("- disk %s: %s, %s, %s GB\n", name, d.Model, kind, fmtNum(d.SizeGB))
	}
	p("\n## Incidents (%d)\n", len(rep.Incidents))
	for _, in := range rep.Incidents {
		p("\n### Incident %d: %s – %s (%s)\n\n%s\n\n", in.ID, v.T(in.OpenedAt), v.T(in.ClosedAt), fmtDur(in.OpenedAt, in.ClosedAt), in.Summary)
		if in.Top != nil {
			p("Verdict: **%s %s** (%.0f %%): %s\n\n", in.Top.Rule, in.Top.Title, in.Top.Confidence*100, in.Top.Summary)
			for _, e := range in.Top.Evidence {
				p("- %s%s: %s\n", hitMark(e.Hit), e.Module, e.Text)
			}
		}
		p("\n| Trigger | Fired | First | Last | Worst | Limit | Where |\n|---|---|---|---|---|---|---|\n")
		for _, t := range in.Triggers {
			p("| %s | %d | %s | %s | %s | %s | %s |\n", t.Title, t.Count, v.C(t.First), v.C(t.Last), fmtVal(t.Max, t.Unit),
				fmtVal(t.Threshold, t.Unit), mdCell(strings.TrimSpace(t.Detail+" "+t.LastMessage)))
		}
	}
	p("\n## Slow statements (trace)\n\n")
	if len(rep.Statements) == 0 {
		p("None traced.\n")
	} else {
		p("| Kind | Object | Fingerprint | Count | Failed | Max ms | Avg ms | Max reads | Max fetches | Full scan | Clients |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
		for _, s := range rep.Statements {
			p("| %s | %s | %s | %d | %d | %s | %s | %s | %s | %t | %s |\n", s.Kind, s.Object, s.Fingerprint, s.Count, s.Failed,
				fmtNum(s.MaxMs), fmtNum(s.AvgMs), fmtNum(s.MaxReads), fmtNum(s.MaxFetches), s.FullScan, s.Clients)
		}
	}
	if len(rep.Running) > 0 {
		p("\nLong-running in MON$STATEMENTS:\n\n| Kind | Object | Fingerprint | Samples | Longest ms | Clients |\n|---|---|---|---|---|---|\n")
		for _, s := range rep.Running {
			p("| %s | %s | %s | %d | %s | %s |\n", s.Kind, s.Object, s.Fingerprint, s.Count, fmtNum(s.MaxMs), s.Clients)
		}
	}
	c := rep.Commits
	p("\nCommits over the trace threshold: %d (p95 %s, max %s). fb-probe commit: %s; slow probe steps: %d.\n",
		c.TraceSlow, fmtVal(c.TraceP95Ms, "ms"), fmtVal(c.TraceMaxMs, "ms"), fmtStat(c.Probe, "ms"), c.ProbeSlow)
	p("\n## Disk\n\n- fsync-probe p95: %s; slow single fsyncs: %d\n- PSI io full: %s\n", fmtStat(rep.Fsync, "ms"), rep.FsyncSlow, fmtStat(rep.PSIIO, "%"))
	if len(rep.Disks) > 0 {
		p("\n| Device | w_await p95 | w_await max | r_await p95 | f_await max | util p95 | util max | w/s avg | aqu-sz max |\n|---|---|---|---|---|---|---|---|---|\n")
		for _, d := range rep.Disks {
			p("| %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", d.Dev, fmtNum(d.WAwait.P95), fmtNum(d.WAwait.Max), fmtNum(d.RAwait.P95),
				fmtNum(d.FAwait.Max), fmtNum(d.Util.P95), fmtNum(d.Util.Max), fmtNum(d.WPerS.Avg), fmtNum(d.QueueSz.Max))
		}
	}
	p("\n## Network per client\n\n")
	if len(rep.Clients) == 0 {
		p("No client traffic seen.\n")
	} else {
		p("| Client | Requests | Resp avg ms | p95 ms | max ms | Stalls | Stall max ms | Think gaps | Retrans | Ping avg ms | Ping max ms | Loss %% | TCP RTT max ms | Attachments | Event channel |\n|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
		for _, x := range rep.Clients {
			p("| %s | %d | %s | %s | %s | %d | %s | %d | %d | %s | %s | %s | %s | %s | %s |\n", x.Client, x.Requests, fmtNum(x.AvgMs),
				fmtNum(x.P95Ms), fmtNum(x.MaxMs), x.Stalls, fmtNum(x.StallMaxMs), x.Gaps, x.Retrans, fmtNum(x.PingAvgMs),
				fmtNum(x.PingMaxMs), fmtNum(x.PingLossPct), fmtNum(x.TCPRttMs), fmtNum(x.Attachments), x.EventChannel)
		}
	}
	f := rep.Firebird
	p("\n## Firebird\n\n- oldest transaction age: %s\n- gap (Next − OAT): %s → %s (max %s)\n- tps: %s\n- attachments: %s\n- lock owners waiting: %s\n- deadlocks: max %s/s\n- lock conflicts (failed statements): %d\n",
		fmtStat(f.OldestTxAge, "s"), fmtNum(f.GapFirst), fmtNum(f.GapLast), fmtNum(f.Gap.Max), fmtStat(f.TPS, "/s"),
		fmtStat(f.Attachments, ""), fmtStat(f.PendingOwners, ""), fmtNum(f.Deadlocks.Max), f.LockConflicts)
	for _, t := range f.OldTx {
		p("- old transaction %d: client %s, user %s, max age %s\n", t.TraID, t.Client, t.User, fmtVal(float64(t.AgeS), "s"))
	}
	if len(f.LogTop) > 0 {
		p("\nfirebird.log (most frequent):\n\n")
		for _, l := range f.LogTop {
			p("- %d× %s: %s (last %s)\n", l.Count, l.Severity, l.Message, v.T(l.Last))
		}
	}
	pl := rep.Platform
	if len(pl.Pools) > 0 || len(pl.Devices) > 0 || len(pl.SMART) > 0 || len(pl.Containers) > 0 || len(pl.Jobs) > 0 || pl.ARCSizeMB.N > 0 {
		p("\n## NAS: ZFS, disk health, containers, jobs\n\n")
		for _, z := range pl.Pools {
			p("- pool %s: %d txgs, sync p95 %s, max %s, %d over 2 s, dirty max %s\n", z.Pool, z.Txgs,
				fmtVal(z.SyncP95Ms, "ms"), fmtVal(z.SyncMaxMs, "ms"), z.SlowTxgs, fmtVal(z.DirtyMaxMB, "MiB"))
		}
		for _, d := range pl.Devices {
			dev := d.Vdev
			if d.Disk != "" {
				dev += " (" + d.Disk + ")"
			}
			p("- pool %s device %s: %s, errors read %d / write %d / checksum %d, slow I/Os %d", d.Pool, dev, d.State,
				d.Read, d.Write, d.Checksum, d.SlowIOs)
			if d.NewErrs > 0 {
				p(", %d new in the range", d.NewErrs)
			}
			p("\n")
		}
		if pl.ARCSizeMB.N > 0 {
			p("- ZFS ARC size %s; hit ratio %s\n", fmtStat(pl.ARCSizeMB, "MiB"), fmtStat(pl.ARCHitPct, "%"))
		}
		opt := func(v *float64) string {
			if v == nil {
				return "–"
			}
			return fmtNum(*v)
		}
		for _, d := range pl.SMART {
			smr := "no"
			if d.SMR {
				smr = "YES (" + d.SMRReason + ")"
			}
			p("- disk %s %s (%s): SMR %s, %s °C, %s power-on h, load cycles %s (%s/h), reallocated %s, pending %s, CRC %s",
				d.Dev, d.Model, d.State, smr, opt(d.Temp), opt(d.POH), opt(d.LoadCycles), opt(d.LoadCyclesH),
				opt(d.Realloc), opt(d.Pending), opt(d.CRC))
			if d.APM != "" {
				p(", APM %s", d.APM)
			}
			if d.Alert != "" {
				p(", ALERT: %s", d.Alert)
			}
			p("\n")
		}
		for _, c := range pl.Containers {
			p("- container %s: CPU p95 %s, throttled max %s, memory max %s (%s of limit), I/O pressure max %s, OOM kills %d\n",
				c.Name, fmtVal(c.CPUPct.P95, "%"), fmtVal(c.ThrottledPc.Max, "%"), fmtVal(c.MemMB.Max, "MiB"),
				fmtVal(c.MemLimitPct.Max, "%"), fmtVal(c.IOFullPct.Max, "%"), c.OOMKills)
		}
		for _, j := range pl.Jobs {
			end := "running"
			if j.End > 0 {
				end = v.T(j.End)
			}
			heavy := ""
			if j.Heavy {
				heavy = " (loads the pools)"
			}
			p("- TrueNAS job %s [%s] %s – %s, %s%s\n", j.Description, j.Method, v.T(j.Start), end, j.State, heavy)
		}
	}
	p("\n## Modules\n\n")
	for _, m := range rep.Modules {
		st := "available"
		if !m.Available {
			st = "not available"
		}
		if !m.Enabled {
			st = "disabled"
		}
		p("- %s: %s, data in range: %t", m.Name, st, m.HadData)
		if r := strings.TrimSpace(m.Reason + " " + m.LastError); r != "" {
			p(" (%s)", r)
		}
		p("\n")
	}
	return b.String()
}

func hitMark(hit bool) string {
	if hit {
		return "**!** "
	}
	return ""
}

func mdCell(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ") }
