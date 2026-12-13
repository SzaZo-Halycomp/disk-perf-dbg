package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/netdisc"
)

// NetworkDeps is what the Network page needs (ADR 007).
type NetworkDeps struct {
	Targets *core.NetTargets
	Proc    string // the host's /proc

	mu    sync.Mutex
	found *netdisc.Found // the last full discovery (with traceroute)
}

func (s *Server) networkRoutes(mux *http.ServeMux) {
	off := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if s.deps.Network == nil {
				s.fail(w, http.StatusNotFound, errors.New("network watch is not configured"))
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /api/network", off(s.listNetwork))
	mux.HandleFunc("PUT /api/network", off(s.saveNetwork))
	mux.HandleFunc("POST /api/network/discover", off(s.discoverNetwork))
}

// TargetRow is a saved target with its latest round.
type TargetRow struct {
	core.NetTarget
	LossPct *float64 `json:"loss_pct"` // nil: no round in the last 2 minutes
	RttMs   *float64 `json:"rtt_ms"`
	TS      int64    `json:"ts,omitempty"`
	// DownSince is the start of the target's open outage (ping, ADR 007).
	DownSince int64 `json:"down_since,omitempty"`
}

// Suggestion is a target the page offers: from the default route, the
// traceroute, the neighbour table or the public defaults.
type Suggestion struct {
	core.NetTarget
	Source string `json:"source"` // route | trace | neighbour | default
	MAC    string `json:"mac,omitempty"`
}

type networkAnswer struct {
	Layers      []string       `json:"layers"`
	Targets     []TargetRow    `json:"targets"`
	Suggestions []Suggestion   `json:"suggestions"`
	Route       *netdisc.Route `json:"route,omitempty"`
	RouteErr    string         `json:"route_err,omitempty"`
	Hops        []string       `json:"hops,omitempty"` // the last traceroute, "" for a hop that did not answer
	TraceErr    string         `json:"trace_err,omitempty"`
	TracedAt    int64          `json:"traced_at,omitempty"`
}

func (s *Server) listNetwork(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.networkAnswer(r.Context()))
}

func (s *Server) networkAnswer(ctx context.Context) networkAnswer {
	d := s.deps.Network
	ans := networkAnswer{Layers: core.Layers, Targets: []TargetRow{}, Suggestions: []Suggestion{}}
	list := d.Targets.List()
	last := s.lastRounds(ctx)
	down := s.openOutages(ctx)
	have := map[string]bool{}
	for _, t := range list {
		row := TargetRow{NetTarget: t}
		if l, ok := last[t.Addr]; ok {
			row.LossPct, row.RttMs, row.TS = l.loss, l.rtt, l.ts
		}
		row.DownSince = down[t.Addr]
		ans.Targets = append(ans.Targets, row)
		have[t.Addr] = true
	}
	suggest := func(t core.NetTarget, source, mac string) {
		if !have[t.Addr] {
			have[t.Addr] = true
			ans.Suggestions = append(ans.Suggestions, Suggestion{NetTarget: t, Source: source, MAC: mac})
		}
	}
	d.mu.Lock()
	found := d.found
	d.mu.Unlock()
	if rt, err := netdisc.DefaultRoute(d.Proc); err != nil {
		ans.RouteErr = err.Error()
	} else {
		ans.Route = &rt
		suggest(core.NetTarget{Addr: rt.Gateway.String(), Name: "router", Layer: core.LayerRouter}, "route", "")
	}
	if found != nil {
		for _, t := range found.Targets {
			if t.Layer == core.LayerISP {
				suggest(t, "trace", "")
			}
		}
		for _, h := range found.Hops {
			if h.IsValid() {
				ans.Hops = append(ans.Hops, h.String())
			} else {
				ans.Hops = append(ans.Hops, "")
			}
		}
		ans.TraceErr = found.TraceErr
		ans.TracedAt = found.At
	}
	for _, t := range netdisc.PublicTargets() {
		suggest(t, "default", "")
	}
	if ans.Route != nil {
		if nb, err := netdisc.Neighbours(d.Proc, ans.Route.Iface); err == nil {
			for _, n := range nb {
				suggest(core.NetTarget{Addr: n.Addr.String(), Layer: core.LayerLAN}, "neighbour", n.MAC)
			}
		}
	}
	return ans
}

type round struct {
	loss, rtt *float64
	ts        int64
}

// openOutages returns the start of each address's open outage. The table
// is missing until the ping module first started.
func (s *Server) openOutages(ctx context.Context) map[string]int64 {
	out := map[string]int64{}
	rows, err := s.deps.Store.DB().QueryContext(ctx, `SELECT ip, MIN(ts_start) FROM net_outage WHERE ts_end IS NULL GROUP BY ip`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var ip string
		var ts int64
		if rows.Scan(&ip, &ts) == nil {
			out[ip] = ts
		}
	}
	return out
}

// lastRounds returns each pinged address's newest round of the last 2
// minutes: its loss, and its RTT when that same round got an answer.
func (s *Server) lastRounds(ctx context.Context) map[string]round {
	out := map[string]round{}
	now := s.deps.Clock.Now().UnixMilli()
	set, err := s.deps.Store.QueryMetrics(ctx, []string{"ping.loss_pct", "ping.rtt_ms"}, now-2*time.Minute.Milliseconds(), now, 1000)
	if err != nil {
		return out
	}
	type val struct {
		ts int64
		v  float64
	}
	newest := func(i int) (val, bool) {
		for j := len(set.TS) - 1; j >= 0; j-- {
			if v := set.Values[i][j]; v != nil {
				return val{set.TS[j], *v}, true
			}
		}
		return val{}, false
	}
	loss, rtt := map[string]val{}, map[string]val{}
	for i, m := range set.Series {
		into := loss
		if m.Name == "ping.rtt_ms" {
			into = rtt
		}
		// an address can have several series (its labels changed): newest wins
		if v, ok := newest(i); ok && v.ts >= into[m.Labels["ip"]].ts {
			into[m.Labels["ip"]] = v
		}
	}
	for ip, l := range loss {
		r := round{ts: l.ts, loss: &l.v}
		if t, ok := rtt[ip]; ok && t.ts == l.ts {
			r.rtt = &t.v
		}
		out[ip] = r
	}
	return out
}

func (s *Server) saveNetwork(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Targets []core.NetTarget `json:"targets"`
	}
	if err := readJSON(w, r, &body); err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	if body.Targets == nil {
		s.fail(w, http.StatusBadRequest, errors.New(`body needs "targets" (a list, may be empty)`))
		return
	}
	if err := core.CheckNetTargets(body.Targets); err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	if err := s.deps.Network.Targets.Set(body.Targets); err != nil {
		s.fail(w, http.StatusInternalServerError, fmt.Errorf("save: %w", err))
		return
	}
	s.listNetwork(w, r)
}

// discoverNetwork runs a traceroute (a few seconds) and answers like GET,
// with the ISP hop among the suggestions.
func (s *Server) discoverNetwork(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	f := netdisc.Discover(ctx, s.deps.Network.Proc)
	f.At = s.deps.Clock.Now().UnixMilli()
	s.deps.Network.mu.Lock()
	s.deps.Network.found = &f
	s.deps.Network.mu.Unlock()
	s.listNetwork(w, r)
}
