package ping

import "fbmon/internal/core"

// Outage detection (ADR 007, SPEC §5.3): a configured target is down after
// downAfter lost rounds in a row and up again after upAfter answered rounds.
// A round is lost when no echo came back, or when no echo could be sent
// (no route: this machine's link is down).

// Change kinds the tracker reports per round.
const (
	outDown  = "down"  // the target just went down: insert the row
	outStill = "still" // still down: update the row
	outUp    = "up"    // came back (or was removed from the list): close the row
)

// change is one target's outage news from a round.
type change struct {
	Kind   string
	Target core.NetTarget
	Start  int64 // first lost round (epoch ms)
	End    int64 // first answered round of the recovery, for outUp
	Rounds int   // lost rounds in the outage
	Lost   int   // echoes lost in the outage
	row    *int64
}

type targetState struct {
	target    core.NetTarget
	lostRun   int   // lost rounds in a row (while up), lost rounds in all (while down)
	okRun     int   // answered rounds in a row while down
	lost      int   // echoes lost since firstLost
	firstLost int64 // ts of the first lost round of the run
	upAt      int64 // ts of the first answered round while down
	lastTS    int64
	down      bool
	row       int64 // net_outage rowid of the open outage
}

// tracker keeps the outage state per configured target address.
type tracker struct {
	downAfter, upAfter int
	st                 map[string]*targetState
}

func newTracker(downAfter, upAfter int) *tracker {
	return &tracker{downAfter: max(1, downAfter), upAfter: max(1, upAfter), st: map[string]*targetState{}}
}

// round takes one round's results of the configured targets (results[i]
// belongs to targets[i]); count is the echoes sent per round. Targets that
// left the list close their open outage at their last round.
func (t *tracker) round(ts int64, count int, targets []core.NetTarget, results []Result) []change {
	var out []change
	seen := make(map[string]bool, len(targets))
	for i, tg := range targets {
		seen[tg.Addr] = true
		s := t.st[tg.Addr]
		if s == nil {
			s = &targetState{}
			t.st[tg.Addr] = s
		}
		s.target, s.lastTS = tg, ts
		r := results[i]
		lostN := r.Sent - r.Recv
		lost := r.Err != nil || r.Recv == 0
		if r.Err != nil {
			lostN = count
		}
		ch := change{Target: tg, row: &s.row}
		switch {
		case lost && !s.down:
			if s.lostRun == 0 {
				s.firstLost, s.lost = ts, 0
			}
			s.lostRun++
			s.lost += lostN
			if s.lostRun < t.downAfter {
				continue
			}
			s.down, s.okRun, s.row = true, 0, 0
			ch.Kind = outDown
		case lost:
			s.lostRun++
			s.lost += lostN
			s.okRun = 0
			ch.Kind = outStill
		case s.down:
			s.lost += lostN
			s.okRun++
			if s.okRun == 1 {
				s.upAt = ts
			}
			ch.Kind = outStill
			if s.okRun >= t.upAfter {
				ch.Kind, ch.End = outUp, s.upAt
				s.down = false
			}
		default:
			s.lostRun = 0
			continue
		}
		ch.Start, ch.Rounds, ch.Lost = s.firstLost, s.lostRun, s.lost
		if ch.Kind == outUp {
			s.lostRun = 0
		}
		out = append(out, ch)
	}
	for addr, s := range t.st {
		if seen[addr] {
			continue
		}
		if s.down {
			out = append(out, change{Kind: outUp, Target: s.target, Start: s.firstLost, End: s.lastTS,
				Rounds: s.lostRun, Lost: s.lost, row: &s.row})
		}
		delete(t.st, addr)
	}
	return out
}
