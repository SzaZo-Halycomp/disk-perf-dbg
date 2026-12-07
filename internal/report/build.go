package report

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/store"
)

// Options is one report request.
type Options struct {
	Name      string
	Scope     Scope
	Anonymize bool
	// Tables are the event tables to export as CSV (core and modules').
	Tables []store.EventTable
	// Dir is where reports are written (/data/reports).
	Dir     string
	Version string
}

// Builder makes reports.
type Builder struct {
	st    *store.Store
	cfg   *core.Config
	clock core.Clock
	en    *Engine
	loc   *time.Location
}

// NewBuilder returns a builder. Times are shown in server.timezone (or the
// process's local zone).
func NewBuilder(st *store.Store, cfg *core.Config, clock core.Clock, en *Engine) *Builder {
	return &Builder{st: st, cfg: cfg, clock: clock, en: en, loc: zone(cfg)}
}

var reUnsafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// Build evaluates the rules, writes the report directory and records it.
func (b *Builder) Build(ctx context.Context, o Options) (store.Report, error) {
	if o.Scope.To <= o.Scope.From {
		return store.Report{}, errors.New("empty range")
	}
	res, err := b.en.Evaluate(ctx, o.Scope)
	if err != nil {
		return store.Report{}, err
	}
	d, err := NewData(ctx, b.st.DB())
	if err != nil {
		return store.Report{}, err
	}
	anon := NewAnonymizer(o.Anonymize || b.cfg.Report.AnonymizeClients, clients(ctx, d, o.Scope.From, o.Scope.To))
	now := b.clock.Now()
	rep := b.assemble(ctx, d, res, o, anon, now)

	dirName := now.In(b.loc).Format("20060102-150405") + "-" + strings.Trim(reUnsafe.ReplaceAllString(rep.Name, "-"), "-")
	dir := filepath.Join(o.Dir, dirName)
	if err := os.MkdirAll(filepath.Join(dir, "ai", "data"), 0o755); err != nil {
		return store.Report{}, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(dir)
		}
	}()
	if err := b.write(ctx, dir, d, rep, res, o, anon); err != nil {
		return store.Report{}, err
	}
	verdicts, _ := json.Marshal(rep.Verdicts)
	topText := "No clear cause found"
	if rep.Top != nil {
		topText = rep.Top.Rule + " " + rep.Top.Title
	}
	row, err := b.st.AddReport(ctx, store.Report{CreatedAt: now.UnixMilli(), Name: rep.Name, Scope: o.Scope.Kind,
		From: o.Scope.From, To: o.Scope.To, RunID: o.Scope.RunID, IncidentID: o.Scope.IncidentID,
		SQLDetail: rep.SQLDetail, Anonymized: anon.On(), TopVerdict: topText, Verdicts: string(verdicts), Path: dir})
	if err != nil {
		return row, err
	}
	ok = true
	return row, nil
}

func (b *Builder) assemble(ctx context.Context, d *Data, res Result, o Options, anon *Anonymizer, now time.Time) Report {
	c := &collector{ctx: ctx, st: b.st, d: d, from: o.Scope.From, to: o.Scope.To, anon: anon, loc: b.loc}
	sqlDetail := b.cfg.Report.SQLDetail
	if sqlDetail == "" {
		sqlDetail = core.SQLDetailNone
	}
	rep := Report{Name: o.Name, Generated: now.UnixMilli(), Version: o.Version, TimeZone: b.loc.String(),
		SQLDetail: sqlDetail, Anonymized: anon.On(), Scope: o.Scope}
	if o.Scope.RunID != 0 {
		if r, err := b.st.GetRun(ctx, o.Scope.RunID); err == nil {
			rep.Run = &r
		}
	}
	if rep.Name == "" {
		switch {
		case o.Scope.Kind == "incident":
			rep.Name = fmt.Sprintf("incident-%d", o.Scope.IncidentID)
		case rep.Run != nil:
			rep.Name = "run-" + rep.Run.Name
		default:
			rep.Name = "range-" + time.UnixMilli(o.Scope.From).In(b.loc).Format("20060102-1504")
		}
	}
	rep.Title = "fbmon report: " + rep.Name
	rep.Verdicts = anonVerdicts(res.Verdicts, anon)
	if res.Top != nil {
		t := anonVerdict(*res.Top, anon)
		rep.Top = &t
	}
	rep.System = c.system()
	var bands [][2]int64
	for _, w := range res.Windows {
		if w.Incident == nil {
			continue
		}
		in := anonIncident(*w.Incident, anon)
		ir := IncidentRep{Incident: in}
		if w.Top != nil {
			t := anonVerdict(*w.Top, anon)
			ir.Top = &t
		}
		for _, v := range w.Verdicts {
			if v.Fired() {
				ir.Verdicts = append(ir.Verdicts, anonVerdict(v, anon))
			}
		}
		end := in.ClosedAt
		if end == 0 {
			end = now.UnixMilli()
		}
		bands = append(bands, [2]int64{in.OpenedAt, end})
		pad := 2 * time.Minute.Milliseconds()
		ir.Chart = c.chart(fmt.Sprintf("Incident %d", in.ID), in.OpenedAt-pad, end+pad, [][2]int64{{in.OpenedAt, end}}, 240)
		rep.Incidents = append(rep.Incidents, ir)
	}
	if ch := c.chart("Whole range", o.Scope.From, o.Scope.To, bands, 360); ch != nil && o.Scope.Kind != "incident" {
		rep.Charts = append(rep.Charts, *ch)
	}
	rep.Statements = c.statements()
	rep.Running = c.running()
	rep.Commits = c.commits()
	rep.Disks = c.disks()
	rep.Fsync = statOf(c.series("fsync.p95_ms"))
	for _, r := range c.rows("fsync_slow", `SELECT COUNT(*) n FROM fsync_slow WHERE ts BETWEEN ? AND ?`, c.from, c.to) {
		rep.FsyncSlow = int(i64(r["n"]))
	}
	var io []Series
	for _, s := range c.series("psi.full_pct") {
		if s.Label("resource") == "io" {
			io = append(io, s)
		}
	}
	rep.PSIIO = statOf(io)
	ts, _ := b.cfg.Module("tcp-stats")
	ports, _ := ts.Ports("ports", []uint16{3050, 8100})
	rep.Clients = c.clients(ports)
	rep.Firebird = c.firebird()
	rep.Platform = c.platform()
	rep.Modules = c.modules(res.Avail)
	return rep
}

func (b *Builder) write(ctx context.Context, dir string, d *Data, rep Report, res Result, o Options, anon *Anonymizer) error {
	html, err := renderHTML(rep, b.loc)
	if err != nil {
		return fmt.Errorf("report.html: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "report.html"), html, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "ai", "summary.md"), []byte(renderMarkdown(rep, b.loc)), 0o644); err != nil {
		return err
	}
	js, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "ai", "summary.json"), js, 0o644); err != nil {
		return err
	}
	var windows [][2]int64
	pad := 2 * time.Minute.Milliseconds()
	for _, w := range res.Windows {
		if w.Incident != nil {
			windows = append(windows, [2]int64{w.From - pad + IncidentPad.Milliseconds(), w.To + pad - IncidentPad.Milliseconds()})
		}
	}
	files, err := exportCSV(ctx, d, filepath.Join(dir, "ai", "data"), o.Scope.From, o.Scope.To, windows, o.Tables, anon)
	if err != nil {
		return fmt.Errorf("csv: %w", err)
	}
	sort.Strings(files)
	if err := os.WriteFile(filepath.Join(dir, "ai", "README.md"), []byte(readme(rep, files)), 0o644); err != nil {
		return err
	}
	if anon.On() {
		m, _ := json.MarshalIndent(anon.Mapping(), "", "  ")
		// Kept only locally: never part of the ZIP.
		if err := os.WriteFile(filepath.Join(dir, ClientMapFile), m, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// ClientMapFile holds the anonymized names' real addresses; it stays on the
// server.
const ClientMapFile = "client-map.local.json"
