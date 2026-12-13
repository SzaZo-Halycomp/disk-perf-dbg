package report

import (
	"fmt"
	"net"
	"slices"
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
// This machine's link, DNS and single sites come from net-path; without
// its link data "everything down" names the router or this machine's link.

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
	ev      []Evidence // for calls not from outages: link, DNS, connect
}

// span is a stretch of time something was wrong (epoch ms).
type span struct {
	from, to int64
	open     bool // still so at the last sample
}

func (a span) overlaps(from, to int64) bool {
	slack := episodeSlack.Milliseconds()
	return a.from <= to+slack && from <= a.to+slack
}

func overlapping(sps []span, from, to int64) (span, bool) {
	for _, sp := range sps {
		if sp.overlaps(from, to) {
			return sp, true
		}
	}
	return span{}, false
}

func hitsAny(eps []episode, sp span) bool {
	for _, ep := range eps {
		if sp.overlaps(ep.start, ep.end) {
			return true
		}
	}
	return false
}

// runs returns the stretches where bad holds for at least minN samples in a
// row; a stretch ends at the first good sample.
func runs(ts []int64, bad []bool, minN int) []span {
	var out []span
	n, from := 0, int64(0)
	for i := range ts {
		if bad[i] {
			if n == 0 {
				from = ts[i]
			}
			n++
			continue
		}
		if n >= minN {
			out = append(out, span{from: from, to: ts[i]})
		}
		n = 0
	}
	if n >= minN {
		out = append(out, span{from: from, to: ts[len(ts)-1], open: true})
	}
	return out
}

func spanText(sp span) string {
	if sp.open {
		return fmt.Sprintf("from %s, still at %s", fmtClock(sp.from), fmtClock(sp.to))
	}
	return fmt.Sprintf("from %s for %s", fmtClock(sp.from), fmtDur(sp.from, sp.to))
}

// linkDownSpans is when this machine's interface had no carrier (net-path
// link.up 0).
func (e *Env) linkDownSpans() []span {
	var out []span
	for _, s := range e.S("link.up") {
		bad := make([]bool, len(s.V))
		for i, x := range s.V {
			bad[i] = x < 0.5
		}
		out = append(out, runs(s.TS, bad, 1)...)
	}
	return out
}

func linkCall(sp span, ep episode) pathCall {
	ep.start, ep.end = min(ep.start, sp.from), max(ep.end, sp.to)
	return pathCall{conf: 0.9, ep: ep,
		summary: "This machine's own network link was down " + spanText(sp) + ": the cable, the switch port or the Wi-Fi, not the internet.",
		hint:    "Check this machine's network cable and the switch or router port it plugs into (net-path link.up, Events → Network path changes).",
		ev: []Evidence{{Module: "net-path", Metric: "link.up", Hit: true, TS: sp.from,
			Text: "link of this machine down " + spanText(sp)}}}
}

// sample is one net-path round's DNS and connect results.
type sample struct {
	dnsFail, dnsAll     map[string]int // per name: failed servers, asked servers
	gwFail, gwAll       int            // through the router
	otherOK             int            // answers through the other servers
	ipConnFail, ipConns int            // connects to addresses (no DNS needed)
	connFail            map[string]bool
}

func (e *Env) samples() ([]int64, map[int64]*sample) {
	by := map[int64]*sample{}
	get := func(ts int64) *sample {
		s := by[ts]
		if s == nil {
			s = &sample{dnsFail: map[string]int{}, dnsAll: map[string]int{}, connFail: map[string]bool{}}
			by[ts] = s
		}
		return s
	}
	for _, sr := range e.S("dns.fail") {
		name, gw := sr.Label("name"), sr.Label("server") == "gateway"
		for i, ts := range sr.TS {
			s, fail := get(ts), sr.V[i] > 0.5
			s.dnsAll[name]++
			if fail {
				s.dnsFail[name]++
			}
			switch {
			case gw:
				s.gwAll++
				if fail {
					s.gwFail++
				}
			case !fail:
				s.otherOK++
			}
		}
	}
	for _, sr := range e.S("connect.fail") {
		target := sr.Label("target")
		host, _, _ := strings.Cut(target, ":")
		isIP := net.ParseIP(host) != nil
		for i, ts := range sr.TS {
			s, fail := get(ts), sr.V[i] > 0.5
			s.connFail[target] = fail
			if isIP {
				s.ipConns++
				if fail {
					s.ipConnFail++
				}
			}
		}
	}
	tss := make([]int64, 0, len(by))
	for ts := range by {
		tss = append(tss, ts)
	}
	slices.Sort(tss)
	return tss, by
}

// dnsCalls: names failing through every server while addresses could be
// reached (DNS, 75 %), or only through the router (70 %), 2+ rounds in a row
// and not during an outage or link loss (busy).
func (e *Env) dnsCalls(busy []span) ([]pathCall, []span) {
	tss, by := e.samples()
	allBad, gwBad := make([]bool, len(tss)), make([]bool, len(tss))
	for i, ts := range tss {
		s := by[ts]
		for name, n := range s.dnsAll {
			if n > 0 && s.dnsFail[name] == n && (s.ipConns == 0 || s.ipConnFail < s.ipConns) {
				allBad[i] = true
			}
		}
		gwBad[i] = !allBad[i] && s.gwAll > 0 && s.gwFail == s.gwAll && s.otherOK > 0
	}
	var calls []pathCall
	var spans []span
	for _, k := range []struct {
		bad           []bool
		conf          float64
		summary, hint string
	}{
		{allBad, 0.75, "DNS failed %s: names did not resolve through any DNS server, while addresses on the internet could be reached. Websites \"do not work\" although the line is up.",
			"Restart the router; if it repeats, set a public DNS server (1.1.1.1, 8.8.8.8) in the router's DHCP settings and tell the provider."},
		{gwBad, 0.7, "The router's DNS failed %s: names did not resolve through the router, but did through the public DNS server.",
			"Restart the router, or set a public DNS server (1.1.1.1, 8.8.8.8) in its DHCP settings so the devices stop using the router's."},
	} {
		for _, sp := range runs(tss, k.bad, 2) {
			if _, ok := overlapping(busy, sp.from, sp.to); ok {
				continue
			}
			spans = append(spans, sp)
			calls = append(calls, pathCall{conf: k.conf, ep: episode{start: sp.from, end: sp.to},
				summary: fmt.Sprintf(k.summary, spanText(sp)), hint: k.hint,
				ev: []Evidence{{Module: "net-path", Metric: "dns.fail", Hit: true, TS: sp.from,
					Text: "DNS lookups failing " + spanText(sp)}}})
		}
	}
	return calls, spans
}

// siteCalls: one connect target failing 2+ rounds in a row while another
// connected (30 %: one site, not the connection).
func (e *Env) siteCalls(busy []span) []pathCall {
	tss, by := e.samples()
	targets := map[string]bool{}
	for _, s := range by {
		for t := range s.connFail {
			targets[t] = true
		}
	}
	names := make([]string, 0, len(targets))
	for t := range targets {
		names = append(names, t)
	}
	slices.Sort(names)
	var calls []pathCall
	for _, t := range names {
		bad := make([]bool, len(tss))
		for i, ts := range tss {
			s := by[ts]
			others := false
			for o, f := range s.connFail {
				others = others || (o != t && !f)
			}
			bad[i] = s.connFail[t] && others
		}
		for _, sp := range runs(tss, bad, 2) {
			if _, ok := overlapping(busy, sp.from, sp.to); ok {
				continue
			}
			calls = append(calls, pathCall{conf: 0.3, ep: episode{start: sp.from, end: sp.to},
				summary: fmt.Sprintf("Only %s could not be reached %s; the other connect targets could.", t, spanText(sp)),
				hint:    "One site or service, not the connection.",
				ev: []Evidence{{Module: "net-path", Metric: "connect.fail", Hit: true, TS: sp.from,
					Text: t + " not reachable " + spanText(sp)}}})
		}
	}
	return calls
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
	var eps []episode
	for _, o := range outs {
		if n := len(eps); n > 0 && o.start <= eps[n-1].end+episodeSlack.Milliseconds() {
			eps[n-1].outs = append(eps[n-1].outs, o)
			eps[n-1].end = max(eps[n-1].end, o.end)
			continue
		}
		eps = append(eps, episode{start: o.start, end: o.end, outs: []pathOutage{o}})
	}

	// This machine's link first: with it down, every target is down.
	links := e.linkDownSpans()
	var calls []pathCall
	for _, ep := range eps {
		if sp, ok := overlapping(links, ep.start, ep.end); ok {
			calls = append(calls, linkCall(sp, ep))
			continue
		}
		if c, ok := judgePath(ep, known); ok {
			calls = append(calls, c)
		}
	}
	busy := make([]span, 0, len(eps)+len(links))
	for _, ep := range eps {
		busy = append(busy, span{from: ep.start, to: ep.end})
	}
	for _, sp := range links {
		if !hitsAny(eps, sp) {
			calls = append(calls, linkCall(sp, episode{start: sp.from, end: sp.to}))
		}
		busy = append(busy, sp)
	}
	dns, dnsSpans := e.dnsCalls(busy)
	calls = append(calls, dns...)
	calls = append(calls, e.siteCalls(append(busy, dnsSpans...))...)

	if len(calls) == 0 {
		switch {
		case len(known) == 0 && !e.Avail["net-path"]:
			v.Summary = "No ping target is placed on the path (Network page: give targets a layer)."
		case len(known) == 0:
			v.Summary = "This machine's link, DNS and the connect targets worked."
		default:
			v.Summary = fmt.Sprintf("All %d targets on the path answered.", len(known))
		}
		return v
	}
	sort.SliceStable(calls, func(i, j int) bool {
		if calls[i].conf != calls[j].conf {
			return calls[i].conf > calls[j].conf
		}
		return calls[i].ep.end-calls[i].ep.start > calls[j].ep.end-calls[j].ep.start
	})
	top := calls[0]

	v.Evidence = append(v.Evidence, top.ev...)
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
	if len(top.ep.outs) > 0 {
		for _, t := range sortedTargets(known) {
			if !top.ep.down(t.ip) && len(v.Evidence) < maxPathEvidence+5 {
				v.Evidence = append(v.Evidence, Evidence{Module: "ping", Metric: "ping.loss_pct", TS: top.ep.start,
					Text: fmt.Sprintf("%s (%s, %s) answered meanwhile", pathName(t.target, t.ip), t.ip, t.layer)})
			}
		}
	}
	for _, c := range calls[1:] {
		if len(c.ep.outs) == 0 && len(v.Evidence) < maxPathEvidence+10 {
			v.Evidence = append(v.Evidence, c.ev...)
		}
	}
	summary := top.summary
	if n := len(calls) - 1; n > 0 {
		summary += fmt.Sprintf(" %d other network problem(s) in the range; see the evidence.", n)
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
