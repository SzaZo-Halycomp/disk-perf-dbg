package core

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"fbmon/internal/store"
)

// Snapshotter is implemented by modules that take an extra snapshot when an
// incident opens, beyond the immediate extra collect cycle every polling
// module runs then (SPEC §4.3), e.g. the full lock table dump.
type Snapshotter interface {
	Snapshot(ctx context.Context, incidentID int64) error
}

// IncidentCloseAfter is how long no trigger may fire before an open
// incident closes (SPEC §4.3).
const IncidentCloseAfter = 30 * time.Second

// Fire is one trigger firing, taken from a bus event.
type Fire struct {
	Name      string
	Title     string
	Value     float64
	Unit      string
	Threshold float64
	Start     int64 // when the problem began (epoch ms); the event's ts
	Detail    string
	Open      bool // still going on (a request or a probe step not answered yet)
	Message   string
}

func num(v any) float64 {
	switch x := v.(type) {
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case int32:
		return float64(x)
	case uint16:
		return float64(x)
	case uint32:
		return float64(x)
	case float64:
		return x
	case float32:
		return float64(x)
	}
	return 0
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}

// Classify maps a bus event to a trigger firing (SPEC §4.3), or false when
// the event is not a trigger or is under its threshold.
func Classify(ev Event, th Thresholds) (Fire, bool) {
	d := ev.Data
	f := Fire{Start: ev.TS}
	switch ev.Topic {
	case "net.stall", "net.stall_open":
		f.Name, f.Title, f.Unit = "net_server_response", "server response time (network)", "ms"
		f.Threshold = float64(th.NetServerResponseMs)
		if ev.Topic == "net.stall" {
			f.Value = num(d["duration_ms"])
		} else {
			f.Value, f.Open = num(d["waiting_ms"]), true
		}
		f.Detail = fmt.Sprintf("%s:%v → %v", str(d["client_ip"]), d["client_port"], d["server_port"])
		if d["client_port"] == nil {
			f.Detail = fmt.Sprintf("%s → %v", str(d["client_ip"]), d["server_port"])
		}
	case "probe.commit_slow":
		f.Name, f.Title, f.Unit = "probe_commit", "fb-probe commit", "ms"
		f.Threshold, f.Value = float64(th.ProbeCommitMs), num(d["ms"])
		f.Open, f.Message = d["open"] == true, str(d["error"])
	case "probe.connect_slow":
		f.Name, f.Title, f.Unit = "probe_connect", "fb-probe connect + SELECT 1", "ms"
		f.Threshold, f.Value = float64(th.ProbeConnectMs), num(d["ms"])
		f.Open, f.Message = d["open"] == true, str(d["error"])
	case "probe.fsync_slow":
		f.Name, f.Title, f.Unit = "fsync", "fsync-probe single fsync", "ms"
		f.Threshold, f.Value = float64(th.FsyncMs), num(d["latency_ms"])
	case "fb.long_statement":
		f.Name, f.Title, f.Unit = "statement_running", "statement running", "ms"
		f.Threshold, f.Value = float64(th.StatementRunningS)*1000, num(d["duration_ms"])
		f.Detail = strings.TrimSpace(str(d["ip"]) + " " + str(d["process"]))
		f.Open = true
	case "locks.pending":
		f.Name, f.Title, f.Unit = "lock_pending", "lock requests pending", "owners"
		f.Value, f.Threshold = num(d["owners"]), 1
		if num(d["samples"]) < 2 { // SPEC: > 0 for 2 consecutive samples
			return f, false
		}
		f.Open = true
	case "net.outage":
		if str(d["layer"]) == "" { // only targets placed on the path (ADR 007)
			return f, false
		}
		f.Name, f.Title, f.Unit = "net_outage", "ping target not answering", "rounds"
		f.Value, f.Threshold = num(d["rounds"]), num(d["down_after"])
		f.Detail = fmt.Sprintf("%s (%s)", str(d["target"]), str(d["layer"]))
		f.Open = d["open"] == true
	case "mark.keyword":
		f.Name, f.Title = "mark", "manual mark"
		f.Value, f.Message = 1, str(d["note"])
		return f, true
	default:
		return f, false
	}
	if f.Threshold <= 0 || f.Value < f.Threshold {
		return f, false
	}
	return f, true
}

// SchedulerControl is what the detector needs from the scheduler.
type SchedulerControl interface {
	Burst(d time.Duration)
	Kick()
}

// Detector opens an incident when a trigger fires, switches to the
// detailed profile for burst_minutes, takes the extra snapshots, and
// closes the incident when no trigger fired for IncidentCloseAfter.
type Detector struct {
	store    *store.Store
	bus      *Bus
	sched    SchedulerControl
	clock    Clock
	log      *slog.Logger
	cfg      IncidentsConfig
	snapshot func(ctx context.Context, incidentID int64)

	mu       sync.Mutex
	cur      *store.Incident
	lastFire time.Time
	lastSave time.Time
	dirty    bool
}

// NewDetector returns a detector. snapshot, if not nil, is called (in its
// own goroutine) when an incident opens.
func NewDetector(st *store.Store, bus *Bus, sched SchedulerControl, clock Clock, log *slog.Logger,
	cfg IncidentsConfig, snapshot func(ctx context.Context, incidentID int64)) *Detector {
	return &Detector{store: st, bus: bus, sched: sched, clock: clock, log: log, cfg: cfg, snapshot: snapshot}
}

// SetConfig changes thresholds and burst length from now on (Settings page).
func (d *Detector) SetConfig(cfg IncidentsConfig) {
	d.mu.Lock()
	d.cfg = cfg
	d.mu.Unlock()
}

func (d *Detector) config() IncidentsConfig {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg
}

// burst is the profile hold after a trigger; d.mu must be held.
func (d *Detector) burst() time.Duration {
	m := d.cfg.BurstMinutes
	if m <= 0 {
		m = 10
	}
	return time.Duration(m) * time.Minute
}

// Recover closes incidents left open by an earlier process at the time of
// their last trigger.
func (d *Detector) Recover(ctx context.Context) error {
	open, err := d.store.OpenIncidents(ctx)
	if err != nil {
		return err
	}
	for _, in := range open {
		in.ClosedAt = in.OpenedAt
		for i := range in.Triggers {
			in.Triggers[i].OpenNow = false
			if in.Triggers[i].Last > in.ClosedAt {
				in.ClosedAt = in.Triggers[i].Last
			}
		}
		in.Summary = Summary(in.Triggers) + " (closed at restart)"
		if _, err := d.store.SaveIncident(ctx, in); err != nil {
			return err
		}
		d.log.Info("incident closed at restart", "incident", in.ID)
	}
	return nil
}

// Run handles bus events until ctx is done.
func (d *Detector) Run(ctx context.Context) {
	ch, unsub := d.bus.Subscribe("", 1024)
	defer unsub()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			d.mu.Lock()
			d.saveLocked(context.Background(), true)
			d.mu.Unlock()
			return
		case ev := <-ch:
			if f, ok := Classify(ev, d.config().Thresholds); ok {
				d.Fire(ctx, f)
			}
		case <-tick.C:
			d.Tick(ctx)
		}
	}
}

// Fire records a trigger firing: it opens an incident or adds to the open one.
func (d *Detector) Fire(ctx context.Context, f Fire) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.clock.Now()
	nowMs := now.UnixMilli()
	start := f.Start
	if start <= 0 || start > nowMs {
		start = nowMs
	}
	opened := false
	if d.cur == nil {
		in := store.Incident{OpenedAt: start, Triggers: []store.Trigger{}}
		if id := d.store.ActiveRunID(ctx); id != 0 {
			in.RunID = id
		}
		d.cur, opened = &in, true
	}
	in := d.cur
	if start < in.OpenedAt {
		in.OpenedAt = start
	}
	var t *store.Trigger
	for i := range in.Triggers {
		if in.Triggers[i].Name == f.Name {
			t = &in.Triggers[i]
		}
	}
	newMax := false
	if t == nil {
		in.Triggers = append(in.Triggers, store.Trigger{Name: f.Name, Title: f.Title, Unit: f.Unit,
			Threshold: f.Threshold, First: start})
		t = &in.Triggers[len(in.Triggers)-1]
		newMax = true
	}
	t.Count++
	t.Last = nowMs
	t.OpenNow = f.Open
	if f.Message != "" {
		t.LastMessage = f.Message
	}
	if f.Value > t.Max {
		t.Max, t.Detail, newMax = f.Value, f.Detail, true
	}
	in.Summary = Summary(in.Triggers)
	d.lastFire = now
	d.dirty = true
	d.sched.Burst(d.burst()) // detailed while it lasts, and burst_minutes after
	if opened || newMax || now.Sub(d.lastSave) >= 5*time.Second {
		d.saveLocked(ctx, false)
	}
	if opened {
		id := in.ID
		d.log.Warn("incident opened", "incident", id, "trigger", f.Name, "value", f.Value, "threshold", f.Threshold)
		d.sched.Kick()
		d.bus.Publish(Event{Topic: "incident.opened", TS: in.OpenedAt, Module: "core",
			Data: map[string]any{"incident_id": id, "trigger": f.Name}})
		if d.snapshot != nil && id != 0 {
			go d.snapshot(context.WithoutCancel(ctx), id)
		}
	}
}

// Tick closes the open incident when no trigger fired for IncidentCloseAfter,
// and saves pending changes.
func (d *Detector) Tick(ctx context.Context) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cur == nil {
		return
	}
	if d.clock.Now().Sub(d.lastFire) < IncidentCloseAfter {
		if d.dirty && d.clock.Now().Sub(d.lastSave) >= 5*time.Second {
			d.saveLocked(ctx, false)
		}
		return
	}
	in := d.cur
	in.ClosedAt = d.lastFire.UnixMilli()
	for i := range in.Triggers {
		in.Triggers[i].OpenNow = false
	}
	d.saveLocked(ctx, true)
	d.log.Info("incident closed", "incident", in.ID, "duration", time.Duration(in.ClosedAt-in.OpenedAt)*time.Millisecond,
		"summary", in.Summary)
	d.bus.Publish(Event{Topic: "incident.closed", TS: in.ClosedAt, Module: "core",
		Data: map[string]any{"incident_id": in.ID, "opened_at": in.OpenedAt}})
	d.cur = nil
}

func (d *Detector) saveLocked(ctx context.Context, force bool) {
	if d.cur == nil || (!d.dirty && !force) {
		return
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	saved, err := d.store.SaveIncident(sctx, *d.cur)
	if err != nil {
		d.log.Error("cannot save incident", "err", err)
		return
	}
	d.cur.ID = saved.ID
	d.lastSave, d.dirty = d.clock.Now(), false
}

// Current returns the open incident, if any.
func (d *Detector) Current() (store.Incident, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cur == nil {
		return store.Incident{}, false
	}
	in := *d.cur
	in.Triggers = append([]store.Trigger(nil), in.Triggers...)
	return in, true
}

// Summary is a one-line description of the triggers, largest first by
// how far over the threshold they went.
func Summary(ts []store.Trigger) string {
	sorted := append([]store.Trigger(nil), ts...)
	ratio := func(t store.Trigger) float64 {
		if t.Threshold > 0 {
			return t.Max / t.Threshold
		}
		return 0
	}
	sort.SliceStable(sorted, func(i, j int) bool { return ratio(sorted[i]) > ratio(sorted[j]) })
	parts := make([]string, 0, len(sorted))
	for _, t := range sorted {
		switch {
		case t.Name == "mark":
			p := "mark"
			if t.LastMessage != "" {
				p += " “" + t.LastMessage + "”"
			}
			parts = append(parts, p)
		case t.Unit == "ms":
			parts = append(parts, fmt.Sprintf("%s %s (limit %s)", t.Title, fmtMs(t.Max), fmtMs(t.Threshold)))
		default:
			parts = append(parts, fmt.Sprintf("%s %g %s", t.Title, t.Max, t.Unit))
		}
	}
	return strings.Join(parts, "; ")
}

func fmtMs(v float64) string {
	if v >= 1000 {
		return fmt.Sprintf("%.1f s", v/1000)
	}
	return fmt.Sprintf("%.0f ms", v)
}
