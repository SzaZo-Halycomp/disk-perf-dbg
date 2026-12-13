package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/store"
)

func TestNetworkAPI(t *testing.T) {
	e := newAPIEnv(t)
	var bad apiError
	e.do("GET", "/api/network", "", 404, &bad) // not configured

	targets := core.NewNetTargets([]core.NetTarget{{Addr: "192.168.201.1", Name: "router", Layer: core.LayerRouter}, {Addr: "10.9.9.9"}})
	var saved []core.NetTarget
	targets.SetPersist(func(l []core.NetTarget) error { saved = l; return nil })
	e.srv.deps.Network = &NetworkDeps{Targets: targets, Proc: "../../testdata/proc"}

	// two rounds: the router answered, then lost its last echo
	now := time.Now().UnixMilli()
	err := e.st.WriteBatch(context.Background(), func(b *store.Batch) error {
		l := map[string]string{"ip": "192.168.201.1", "target": "router", "layer": "router"}
		for _, p := range []store.Point{
			{Module: "ping", Name: "ping.loss_pct", Unit: "%", Labels: l, TS: now - 4000, Value: 0},
			{Module: "ping", Name: "ping.rtt_ms", Unit: "ms", Labels: l, TS: now - 4000, Value: 0.6},
			{Module: "ping", Name: "ping.loss_pct", Unit: "%", Labels: l, TS: now - 2000, Value: 100},
		} {
			if err := b.Point(p); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var got networkAnswer
	e.do("GET", "/api/network", "", 200, &got)
	if len(got.Targets) != 2 || got.Route == nil || got.Route.Iface != "eno1" {
		t.Fatalf("%+v", got)
	}
	r := got.Targets[0]
	if r.LossPct == nil || *r.LossPct != 100 || r.RttMs != nil {
		t.Errorf("router's last round: loss %v rtt %v (the RTT of an older round must not show)", r.LossPct, r.RttMs)
	}
	if got.Targets[1].LossPct != nil {
		t.Errorf("never pinged: %+v", got.Targets[1])
	}
	src := map[string]Suggestion{}
	for _, s := range got.Suggestions {
		src[s.Addr] = s
	}
	// the router is saved already; the neighbour on eno1 and the public
	// targets are offered; the docker bridge's neighbour is not
	if _, ok := src["192.168.201.1"]; ok {
		t.Error("saved router offered again")
	}
	if s := src["192.168.201.40"]; s.Source != "neighbour" || s.Layer != core.LayerLAN || s.MAC == "" {
		t.Errorf("neighbour %+v", s)
	}
	if s := src["1.1.1.1"]; s.Source != "default" || s.Layer != core.LayerInternet {
		t.Errorf("public %+v", s)
	}
	if _, ok := src["172.21.0.9"]; ok {
		t.Error("a docker bridge neighbour was offered")
	}

	e.do("PUT", "/api/network", `{"targets":[{"addr":"192.168.201.1","name":"router","layer":"router"},{"addr":"192.168.201.40","name":"AP","layer":"lan"},{"addr":"192.168.201.50","name":"TV","layer":"lan","via":"AP"}]}`, 200, &got)
	if len(saved) != 3 || saved[2].Via != "AP" || len(targets.List()) != 3 {
		t.Errorf("saved %+v", saved)
	}
	e.do("PUT", "/api/network", `{"targets":[{"addr":"1.1.1.1","layer":"moon"}]}`, 400, &bad)
	if !strings.Contains(bad.Error, "layer") {
		t.Errorf("%v", bad)
	}
	e.do("PUT", "/api/network", `{}`, 400, nil)
	if len(targets.List()) != 3 {
		t.Error("a refused save changed the list")
	}
}
