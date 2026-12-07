package netlatency

import "time"

// GapWindow is how far around an incident or a mark client think-time
// gaps are kept (SPEC §5.3).
const GapWindow = 2 * time.Minute

const maxBufferedGaps = 1000

// gapKeeper decides which client think-time gaps are stored. Every idle
// connection makes one, so they are kept only around incidents and marks,
// where they show whether the client or the server was waiting: while an
// incident is open, GapWindow after it closes or after a mark, and gaps
// that ended up to GapWindow before an incident opened or a mark was set
// (buffered until then).
type gapKeeper struct {
	open      bool
	keepUntil time.Time
	buf       []Stall
}

func gapEnd(s Stall) time.Time { return s.Start.Add(s.Duration) }

// add returns the gaps to store now: s, or nothing while it is buffered.
func (g *gapKeeper) add(s Stall, now time.Time) []Stall {
	if g.open || now.Before(g.keepUntil) {
		return []Stall{s}
	}
	g.prune(now)
	if len(g.buf) >= maxBufferedGaps {
		g.buf = g.buf[1:]
	}
	g.buf = append(g.buf, s)
	return nil
}

func (g *gapKeeper) prune(now time.Time) {
	i := 0
	for i < len(g.buf) && gapEnd(g.buf[i]).Before(now.Add(-GapWindow)) {
		i++
	}
	g.buf = g.buf[i:]
}

// flush returns the buffered gaps that ended at or after since.
func (g *gapKeeper) flush(since time.Time) []Stall {
	var out []Stall
	for _, s := range g.buf {
		if !gapEnd(s).Before(since) {
			out = append(out, s)
		}
	}
	g.buf = nil
	return out
}

// incidentOpened starts keeping gaps; it returns the buffered ones that
// ended within GapWindow before at (the incident's start).
func (g *gapKeeper) incidentOpened(at time.Time) []Stall {
	g.open = true
	return g.flush(at.Add(-GapWindow))
}

// incidentClosed keeps gaps for GapWindow more.
func (g *gapKeeper) incidentClosed(now time.Time) {
	g.open = false
	if until := now.Add(GapWindow); until.After(g.keepUntil) {
		g.keepUntil = until
	}
}

// mark keeps the gaps within GapWindow of a mark set at at.
func (g *gapKeeper) mark(at, now time.Time) []Stall {
	if until := now.Add(GapWindow); until.After(g.keepUntil) {
		g.keepUntil = until
	}
	return g.flush(at.Add(-GapWindow))
}
