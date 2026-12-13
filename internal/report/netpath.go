package report

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// R14 "Network path" (ADR 007, SPEC §7.3): from the ping targets' outages
// (net_outage) and their place on the path (layer, via), the first part of
// the path that failed. Targets with a layer that answered in the same
// time are the contrast: the router answering while the provider's hop did
// not puts the fault on the line, not in the house.
//
// This machine's link, DNS and single sites come from net-path (M10 step 4);
// until then "everything down" names the router or this machine's link.

const (
	episodeSlack    = 15 * time.Second // outages this close belong together (targets notice at different rounds)
	restartMin      = 30 * time.Second // everything gone this long, then back: a router restart or power loss
	restartMax      = 5 * time.Minute
	maxPathEvidence = 20
)

// pathOutage is one net_outage row.
type pathOutage struct {
	start, end        int64
	open              bool
	ip, target, layer string
	via               string
	rounds, lost      int64
}

// pathTarget is a target with a layer that had ping data in the window.
type pathTarget struct{ ip, target, layer string }

// episode is overlapping outages: one failure seen at several targets.
type episode struct {
	start, end int64
	outs       []pathOutage
}

func (ep episode) down(ip string) bool {
	for _, o := range ep.outs {
		if o.ip == ip {
			return true
		}
	}
	return false
}

// pathCall is the judgement of one episode.
type pathCall struct {
	conf    float64
	summary string
	hint    string
	ep      episode
}

func ruleNetPath(e *Env) Verdict {
	v := e.verdict()
	known := map[string]pathTarget{}
	for _, s := range e.S("ping.loss_pct") {
		if l := s.Label("layer"); l != "" {
			known[s.Label("ip")] = pathTarget{ip: s.Label("ip"), target: s.Label("target"), layer: l}
		}
	}
	var outs []pathOutage
	for _, r := range e.rows("net_outage", `SELECT ts_start, ts_end, duration_ms, ip, target, layer, via, rounds, lost
		FROM net_outage WHERE layer <> '' AND ts_start <= ? AND COALESCE(ts_end, ts_start + COALESCE(duration_ms, 0)) >= ?
		ORDER BY ts_start LIMIT 500`, e.To, e.From) {
		o := pathOutage{start: i64(r["ts_start"]), end: i64(r["ts_end"]), ip: txt(r["ip"]), target: txt(r["target"]),
			layer: txt(r["layer"]), via: txt(r["via"]), rounds: i64(r["rounds"]), lost: i64(r["lost"])}
		if o.end == 0 {
			o.open, o.end = true, o.start+i64(r["duration_ms"])
		}
		outs = append(outs, o)
		if _, ok := known[o.ip]; !ok {
			known[o.ip] = pathTarget{ip: o.ip, target: o.target, layer: o.layer}
		}
	}
	if len(known) == 0 {
		v.Summary = "No ping target is placed on the path (Network page: give targets a layer)."
		return v
	}
	if len(outs) == 0 {
		v.Summary = fmt.Sprintf("All %d targets on the path answered.", len(known))
		return v
	}

	var eps []episode
	for _, o := range outs {
		if n := len(eps); n > 0 && o.start <= eps[n-1].end+episodeSlack.Milliseconds() {
			eps[n-1].outs = append(eps[n-1].outs, o)
			eps[n-1].end = max(eps[n-1].end, o.end)
			continue
		}
		eps = append(eps, episode{start: o.start, end: o.end, outs: []pathOutage{o}})
	}
	var calls []pathCall
	for _, ep := range eps {
		if c, ok := judgePath(ep, known); ok {
			calls = append(calls, c)
		}
	}
	sort.SliceStable(calls, func(i, j int) bool {
		if calls[i].conf != calls[j].conf {
			return calls[i].conf > calls[j].conf
		}
		return calls[i].ep.end-calls[i].ep.start > calls[j].ep.end-calls[j].ep.start
	})
	top := calls[0]

	for _, o := range outs {
		if len(v.Evidence) >= maxPathEvidence {
			break
		}
		until := "until " + fmtClock(o.end)
		if o.open {
			until = "still down at " + fmtClock(o.end)
		}
		v.Evidence = append(v.Evidence, Evidence{Module: "ping", Metric: "net_outage", Hit: true, TS: o.start,
			Value: float64(o.end-o.start) / 1000, Unit: "s",
			Text: fmt.Sprintf("%s (%s, %s) not answering from %s %s (%s, %d rounds lost)",
				pathName(o.target, o.ip), o.ip, o.layer, fmtClock(o.start), until, fmtDur(o.start, o.end), o.rounds)})
	}
	for _, t := range sortedTargets(known) {
		if !top.ep.down(t.ip) && len(v.Evidence) < maxPathEvidence+5 {
			v.Evidence = append(v.Evidence, Evidence{Module: "ping", Metric: "ping.loss_pct", TS: top.ep.start,
				Text: fmt.Sprintf("%s (%s, %s) answered meanwhile", pathName(t.target, t.ip), t.ip, t.layer)})
		}
	}
	summary := top.summary
	if n := len(eps) - 1; n > 0 {
		summary += fmt.Sprintf(" %d other outage period(s) in the range; see the evidence.", n)
	}
	v.fire(top.conf, summary)
	v.Hint = top.hint
	return v
}

func pathName(target, ip string) string {
	if target != "" {
		return target
	}
	return ip
}

func sortedTargets(m map[string]pathTarget) []pathTarget {
	out := make([]pathTarget, 0, len(m))
	for _, t := range m {
		out = append(out, t)
	}
	order := map[string]int{"lan": 0, "router": 1, "isp": 2, "internet": 3}
	sort.Slice(out, func(i, j int) bool {
		if order[out[i].layer] != order[out[j].layer] {
			return order[out[i].layer] < order[out[j].layer]
		}
		return out[i].ip < out[j].ip
	})
	return out
}

// judgePath names the first failing part of the path in one episode.
func judgePath(ep episode, known map[string]pathTarget) (pathCall, bool) {
	c := pathCall{ep: ep}
	type layerState struct{ known, down []string }
	st := map[string]*layerState{}
	for _, t := range sortedTargets(known) {
		s := st[t.layer]
		if s == nil {
			s = &layerState{}
			st[t.layer] = s
		}
		name := pathName(t.target, t.ip)
		s.known = append(s.known, name)
		if ep.down(t.ip) {
			s.down = append(s.down, name)
		}
	}
	get := func(l string) layerState {
		if s := st[l]; s != nil {
			return *s
		}
		return layerState{}
	}
	lan, router, isp, inet := get("lan"), get("router"), get("isp"), get("internet")
	anyDown := func(s layerState) bool { return len(s.down) > 0 }
	allDown := func(s layerState) bool { return len(s.known) > 0 && len(s.down) == len(s.known) }
	someUp := func(s layerState) bool { return len(s.known) > len(s.down) }
	when := fmt.Sprintf("from %s for %s", fmtClock(ep.start), fmtDur(ep.start, ep.end))
	list := func(names []string) string { return strings.Join(names, ", ") }

	switch {
	case anyDown(router):
		behind := append(append([]string{}, isp.known...), inet.known...)
		behindDown := len(behind) > 0 && len(isp.down)+len(inet.down) == len(behind)
		if len(behind) > 0 && !behindDown {
			c.conf = 0.3
			c.summary = fmt.Sprintf("The router (%s) stopped answering pings %s, but the internet behind it answered: the router was busy or limits pings, the line worked.", list(router.down), when)
			c.hint = "Nothing to fix unless it repeats during complaints."
			break
		}
		c.conf = 0.85
		part := "the router (" + list(router.down) + ")"
		c.hint = "Check the router: its power supply and cables, and its status page for the last restart. A router that restarts by itself often has a failing power adapter or overheats."
		if !someUp(lan) {
			c.conf = 0.7
			part = "the router (" + list(router.down) + "), or this machine's own link to it"
			c.hint += " Also check this machine's network cable or Wi-Fi."
		}
		c.summary = fmt.Sprintf("The network failed at %s %s; everything behind it was unreachable too.", part, when)
		if d := time.Duration(ep.end-ep.start) * time.Millisecond; behindDown && d >= restartMin && d <= restartMax {
			c.summary += " Everything vanished together and came back: a router restart or power loss is likely."
		}
	case anyDown(isp):
		if someUp(inet) {
			c.conf = 0.3
			c.summary = fmt.Sprintf("The provider's first hop (%s) stopped answering pings %s, but the internet answered: it limits pings, the line worked.", list(isp.down), when)
			c.hint = "Nothing to fix unless it repeats during complaints."
			break
		}
		c.conf = 0.85
		c.summary = fmt.Sprintf("The line to the internet provider failed %s: the router answered, the provider's side (%s) did not.", when, list(isp.down))
		if len(router.known) == 0 {
			c.conf = 0.6
			c.summary = fmt.Sprintf("The line to the internet provider, or the router, failed %s: the provider's side (%s) did not answer (no router target to tell which).", when, list(isp.down))
		}
		c.hint = "Look at the router's WAN/DSL/fibre status and log for the times above, and report them to the provider."
	case allDown(inet):
		c.conf = 0.8
		c.summary = fmt.Sprintf("The internet beyond the provider failed %s: the provider's side answered, %s did not.", when, list(inet.down))
		if len(isp.known) == 0 {
			c.conf = 0.6
			c.summary = fmt.Sprintf("The internet failed %s (%s did not answer); with no ISP target it is not known whether the line or the provider's network failed.", when, list(inet.down))
		}
		c.hint = "A problem in the provider's network: report the times above to the provider."
	case anyDown(inet):
		c.conf = 0.3
		c.summary = fmt.Sprintf("Only %s stopped answering %s; the rest of the internet answered.", list(inet.down), when)
		c.hint = "One site or service, not the connection."
	case anyDown(lan):
		// the first device down on its branch: what it hangs behind answered
		down := map[string]bool{}
		for _, o := range ep.outs {
			down[pathName(o.target, o.ip)] = true
		}
		var heads []string
		for _, o := range ep.outs {
			if o.via == "" || !down[o.via] {
				heads = append(heads, pathName(o.target, o.ip))
			}
		}
		c.conf = 0.75
		c.summary = fmt.Sprintf("%s in the local network stopped answering %s", list(heads), when)
		if n := len(ep.outs) - len(heads); n > 0 {
			c.summary += fmt.Sprintf(", with the %d device(s) behind it", n)
		}
		var up []string
		for _, l := range []struct {
			name string
			s    layerState
		}{{"the router", router}, {"the provider's side", isp}, {"the internet", inet}} {
			if someUp(l.s) {
				up = append(up, l.name)
			}
		}
		if len(up) > 0 {
			c.summary += "; " + list(up) + " answered"
		}
		c.summary += "."
		c.hint = "Check the power and cables of " + list(heads) + " (a switch or access point takes everything behind it down)."
	default:
		return c, false
	}
	return c, true
}
