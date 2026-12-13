package report

import (
	"strings"
	"testing"
)

// pathFx is a network watch setup: a switch on the LAN with an access
// point behind it, the router, the provider's hop and two public targets,
// pinged every 10 s for 10 minutes.
func pathFx(t *testing.T) *fx {
	f := newFx(t)
	f.baseline()
	for _, tg := range [][3]string{
		{"192.168.1.2", "switch", "lan"},
		{"192.168.1.3", "office AP", "lan"},
		{"192.168.1.1", "router", "router"},
		{"100.64.0.1", "ISP gateway", "isp"},
		{"1.1.1.1", "Cloudflare 1.1.1.1", "internet"},
		{"8.8.8.8", "Google 8.8.8.8", "internet"},
	} {
		f.flat("ping", "ping.loss_pct", "%", map[string]string{"ip": tg[0], "target": tg[1], "layer": tg[2]}, 0, 61, 10)
	}
	return f
}

// down writes an outage from second from for dur seconds (dur 0: still open).
func (f *fx) down(ip, target, layer, via string, from, dur float64) {
	f.t.Helper()
	var end any
	if dur > 0 {
		end = f.at(from + dur)
	}
	f.exec(`INSERT INTO net_outage(ts_start, ts_end, duration_ms, ip, target, layer, via, rounds, lost)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, f.at(from), end, int64(max(dur, 30)*1000), ip, target, layer, via, 6, 18)
}

func TestR14RouterRestart(t *testing.T) {
	f := pathFx(t)
	f.down("192.168.1.1", "router", "router", "", 300, 90)
	f.down("100.64.0.1", "ISP gateway", "isp", "", 301, 95)
	f.down("1.1.1.1", "Cloudflare 1.1.1.1", "internet", "", 300, 100)
	f.down("8.8.8.8", "Google 8.8.8.8", "internet", "", 302, 99)
	res := f.eval(600)
	v := verdict(res, "R14")
	if !v.Fired() || v.Confidence != 0.85 || !strings.Contains(v.Summary, "the router (router)") ||
		!strings.Contains(v.Summary, "restart or power loss") || strings.Contains(v.Summary, "own link") {
		t.Errorf("R14 %+v", v)
	}
	if topID(res) != "R14" {
		t.Errorf("top %q", topID(res))
	}
	// the switch answered: that is the contrast evidence
	var contrast bool
	for _, e := range v.Evidence {
		contrast = contrast || (!e.Hit && strings.HasPrefix(e.Text, "switch"))
	}
	if !contrast {
		t.Errorf("no contrast evidence %+v", v.Evidence)
	}
}

// Without a LAN target that answered, a dead router and this machine's
// unplugged cable look the same.
func TestR14RouterOrOwnLink(t *testing.T) {
	f := pathFx(t)
	for _, tg := range [][3]string{{"192.168.1.2", "switch", "lan"}, {"192.168.1.3", "office AP", "lan"},
		{"192.168.1.1", "router", "router"}, {"100.64.0.1", "ISP gateway", "isp"},
		{"1.1.1.1", "Cloudflare 1.1.1.1", "internet"}, {"8.8.8.8", "Google 8.8.8.8", "internet"}} {
		f.down(tg[0], tg[1], tg[2], "", 300, 600)
	}
	v := verdict(f.eval(600), "R14")
	if !v.Fired() || v.Confidence != 0.7 || !strings.Contains(v.Summary, "this machine's own link") ||
		strings.Contains(v.Summary, "restart") {
		t.Errorf("R14 %+v", v)
	}
}

func TestR14ISPLine(t *testing.T) {
	f := pathFx(t)
	f.down("100.64.0.1", "ISP gateway", "isp", "", 200, 120)
	f.down("1.1.1.1", "Cloudflare 1.1.1.1", "internet", "", 201, 120)
	f.down("8.8.8.8", "Google 8.8.8.8", "internet", "", 201, 120)
	v := verdict(f.eval(600), "R14")
	if !v.Fired() || v.Confidence != 0.85 || !strings.Contains(v.Summary, "line to the internet provider") {
		t.Errorf("R14 %+v", v)
	}
}

func TestR14Upstream(t *testing.T) {
	f := pathFx(t)
	f.down("1.1.1.1", "Cloudflare 1.1.1.1", "internet", "", 200, 60)
	f.down("8.8.8.8", "Google 8.8.8.8", "internet", "", 205, 60)
	v := verdict(f.eval(600), "R14")
	if !v.Fired() || v.Confidence != 0.8 || !strings.Contains(v.Summary, "beyond the provider") {
		t.Errorf("R14 %+v", v)
	}
}

func TestR14LanBranch(t *testing.T) {
	f := pathFx(t)
	f.down("192.168.1.2", "switch", "lan", "", 200, 0)
	f.down("192.168.1.3", "office AP", "lan", "switch", 201, 0)
	v := verdict(f.eval(600), "R14")
	if !v.Fired() || v.Confidence != 0.75 || !strings.HasPrefix(v.Summary, "switch in the local network") ||
		!strings.Contains(v.Summary, "1 device(s) behind it") || !strings.Contains(v.Summary, "the router, the provider's side, the internet answered") {
		t.Errorf("R14 %+v", v)
	}
	if !strings.Contains(v.Evidence[0].Text, "still down") {
		t.Errorf("open outage evidence %q", v.Evidence[0].Text)
	}
}

// Targets that only stop answering pings while what is behind them works
// are no cause.
func TestR14PingsOnly(t *testing.T) {
	f := pathFx(t)
	f.down("192.168.1.1", "router", "router", "", 200, 60)
	f.down("1.1.1.1", "Cloudflare 1.1.1.1", "internet", "", 400, 60)
	res := f.eval(600)
	v := verdict(res, "R14")
	if !v.Fired() || v.Confidence != 0.3 || !strings.Contains(v.Summary, "1 other outage period") {
		t.Errorf("R14 %+v", v)
	}
	if topID(res) == "R14" {
		t.Error("R14 top on pings only")
	}
}

func TestR14WithoutLayers(t *testing.T) {
	f := newFx(t)
	f.baseline()
	v := verdict(f.eval(600), "R14")
	if v.Fired() || !strings.Contains(v.Summary, "No ping target is placed") {
		t.Errorf("R14 %+v", v)
	}
	g := pathFx(t)
	if v := verdict(g.eval(600), "R14"); v.Fired() || !strings.Contains(v.Summary, "All 6 targets") {
		t.Errorf("R14 quiet %+v", v)
	}
}
