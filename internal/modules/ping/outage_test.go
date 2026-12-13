package ping

import (
	"context"
	"errors"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/modules/modtest"
	"fbmon/internal/store"
)

var (
	router = core.NetTarget{Addr: "192.168.1.1", Name: "router", Layer: core.LayerRouter}
	isp    = core.NetTarget{Addr: "100.64.0.1", Name: "ISP gateway", Layer: core.LayerISP}
)

func ok() Result   { return Result{Sent: 1, Recv: 1} }
func lost() Result { return Result{Sent: 1} }
func noRoute() Result {
	return Result{Err: errors.New("sendto: network is unreachable")}
}

// One target through a whole outage: down on the 3rd lost round, a single
// answer in between does not end it, up after 2 answered rounds.
func TestTrackerOutage(t *testing.T) {
	tr := newTracker(3, 2)
	tg := []core.NetTarget{router}
	steps := []struct {
		r    Result
		kind string
	}{
		{ok(), ""},
		{lost(), ""},
		{ok(), ""}, // a lost round alone resets
		{lost(), ""},
		{noRoute(), ""},
		{lost(), outDown},
		{ok(), outStill},
		{lost(), outStill},
		{ok(), outStill},
		{ok(), outUp},
		{ok(), ""},
	}
	var last change
	for i, s := range steps {
		ch := tr.round(int64(i)*1000, 1, tg, []Result{s.r})
		kind := ""
		if len(ch) == 1 {
			kind, last = ch[0].Kind, ch[0]
		} else if len(ch) > 1 {
			t.Fatalf("round %d: %d changes", i, len(ch))
		}
		if kind != s.kind {
			t.Errorf("round %d: got %q want %q", i, kind, s.kind)
		}
	}
	// down since round 3, back at round 8 (first of the 2 answered rounds);
	// lost rounds 3, 4, 5, 7; echoes lost the same (count 1)
	if last.Start != 3000 || last.End != 8000 || last.Rounds != 4 || last.Lost != 4 {
		t.Errorf("outage %+v", last)
	}
}

// A target taken off the list while down closes at its last round; a
// target that is up just goes.
func TestTrackerRemoved(t *testing.T) {
	tr := newTracker(1, 1)
	tr.round(1000, 3, []core.NetTarget{router, isp}, []Result{{Sent: 3, Recv: 0}, {Sent: 3, Recv: 3}})
	ch := tr.round(2000, 3, nil, nil)
	if len(ch) != 1 || ch[0].Kind != outUp || ch[0].Target.Addr != router.Addr || ch[0].End != 1000 || ch[0].Lost != 3 {
		t.Errorf("changes %+v", ch)
	}
	if len(tr.st) != 0 {
		t.Errorf("state left: %v", tr.st)
	}
}

// The rows: one per outage, open while it lasts, closed with its end; an
// open row left by an earlier process is closed at Start.
func TestOutageRows(t *testing.T) {
	cfg := modtest.Config(t, "modules:\n  ping:\n    auto_clients: false\n")
	m := New(cfg)
	env := modtest.Env(t, m, cfg, modtest.NewClock(time.Unix(1000, 0)))
	ctx := context.Background()
	st := env.Store
	write := func(ts int64, r Result) {
		t.Helper()
		for _, c := range m.track.round(ts, 1, []core.NetTarget{router}, []Result{r}) {
			if err := st.WriteBatch(ctx, func(b *store.Batch) error { return writeOutage(ctx, b, c, ts, nil) }); err != nil {
				t.Fatal(err)
			}
		}
	}
	type row struct {
		start, dur, rounds int64
		end                *int64
		target, layer      string
	}
	rows := func() []row {
		t.Helper()
		rs, err := st.DB().QueryContext(ctx, `SELECT ts_start, ts_end, duration_ms, rounds, target, layer FROM net_outage ORDER BY ts_start`)
		if err != nil {
			t.Fatal(err)
		}
		defer rs.Close()
		var out []row
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.start, &r.end, &r.dur, &r.rounds, &r.target, &r.layer); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	for ts := int64(1000); ts <= 4000; ts += 1000 {
		write(ts, lost())
	}
	if r := rows(); len(r) != 1 || r[0].end != nil || r[0].start != 1000 || r[0].dur != 3000 || r[0].rounds != 4 ||
		r[0].target != "router" || r[0].layer != "router" {
		t.Fatalf("open outage %+v", r)
	}
	write(5000, ok())
	write(6000, ok())
	if r := rows(); len(r) != 1 || r[0].end == nil || *r[0].end != 5000 || r[0].dur != 4000 {
		t.Fatalf("closed outage %+v", r)
	}

	// an outage still open when fbmon stopped
	for ts := int64(10000); ts <= 13000; ts += 1000 {
		write(ts, lost())
	}
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	defer m.Stop(ctx)
	if r := rows(); len(r) != 2 || r[1].end == nil || *r[1].end != 13000 {
		t.Fatalf("after restart %+v", r)
	}
}

// The bus event the incident detector turns into the net_outage trigger.
func TestPublishOutage(t *testing.T) {
	cfg := modtest.Config(t, "modules:\n  ping:\n    auto_clients: false\n    down_after: 2\n")
	m := New(cfg)
	m.env = modtest.Env(t, m, cfg, modtest.NewClock(time.Unix(1000, 0)))
	ch, unsub := m.env.Bus.Subscribe("net.outage", 4)
	defer unsub()
	m.track.round(1000, 1, []core.NetTarget{isp}, []Result{lost()})
	for _, c := range m.track.round(2000, 1, []core.NetTarget{isp}, []Result{lost()}) {
		m.publishOutage(c)
	}
	ev := <-ch
	f, fire := core.Classify(ev, core.Thresholds{})
	if !fire || f.Name != "net_outage" || !f.Open || f.Value != 2 || f.Threshold != 2 || f.Start != 1000 ||
		f.Detail != "ISP gateway (isp)" {
		t.Errorf("fire %v %+v", fire, f)
	}
}
