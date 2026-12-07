package netlatency

import (
	"testing"
	"time"
)

func gap(start time.Time, d time.Duration) Stall {
	return Stall{Kind: "client", Start: start, Duration: d}
}

func TestGapKeeper(t *testing.T) {
	t0 := time.Unix(10_000, 0)
	var g gapKeeper
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	// Idle gaps with nothing going on are not stored.
	if out := g.add(gap(at(0), 10*time.Second), at(10)); out != nil {
		t.Fatal("stored without an incident")
	}
	g.add(gap(at(200), 10*time.Second), at(210)) // the first one is older than the window now
	if len(g.buf) != 1 {
		t.Errorf("buffer %d", len(g.buf))
	}
	g.add(gap(at(250), 20*time.Second), at(270))
	// An incident opens at 300: gaps that ended after 180 are stored.
	if out := g.incidentOpened(at(300)); len(out) != 2 {
		t.Fatalf("flushed %d", len(out))
	}
	if out := g.add(gap(at(300), 8*time.Second), at(308)); len(out) != 1 {
		t.Error("not stored during the incident")
	}
	g.incidentClosed(at(400))
	if out := g.add(gap(at(410), 8*time.Second), at(418)); len(out) != 1 {
		t.Error("not stored within the window after the incident")
	}
	if out := g.add(gap(at(520), 8*time.Second), at(528)); out != nil {
		t.Error("stored after the window")
	}
	// A mark at 600 keeps the buffered gap from 520 (ended 528, within 2 min).
	if out := g.mark(at(600), at(600)); len(out) != 1 {
		t.Errorf("mark flushed %d", len(out))
	}
	if out := g.add(gap(at(650), 8*time.Second), at(658)); len(out) != 1 {
		t.Error("not stored after a mark")
	}
}
