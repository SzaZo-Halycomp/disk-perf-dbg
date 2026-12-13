package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseNetTargets(t *testing.T) {
	cfg, err := ParseConfig([]byte(`modules:
  ping: { targets: ["10.0.0.5", { addr: 192.168.1.1, name: router, layer: router },
                    { addr: 192.168.1.20, name: "living room AP", layer: lan },
                    { addr: 192.168.1.30, name: TV, layer: lan, via: "living room AP" }] }
`))
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Targets.List()
	if len(got) != 4 || got[0] != (NetTarget{Addr: "10.0.0.5"}) || got[3].Via != "living room AP" || got[1].Label() != "router" || got[0].Label() != "10.0.0.5" {
		t.Errorf("targets = %+v", got)
	}
	for _, bad := range []string{
		`[{ addr: 1.1.1.1, layer: moon }]`,
		`[{ addr: 1.1.1.1, via: nobody }]`,
		`[{ addr: 1.1.1.1, name: a }, { addr: 1.0.0.1, name: a }]`,
		`["1.1.1.1", "1.1.1.1"]`,
		`[{ name: nameless }]`,
		`[{ addr: 1.1.1.1, colour: red }]`,
		`[42]`,
	} {
		if _, err := ParseConfig([]byte("modules:\n  ping: { targets: " + bad + " }\n")); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
}

func TestSetPingTargetsInFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fbmon.yaml")
	if err := os.WriteFile(path, []byte("# mine\nmodules:\n  ping: { enabled: true, count: 1 }   # fast\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	list := []NetTarget{{Addr: "8.8.8.8"}, {Addr: "192.168.1.1", Name: "router", Layer: LayerRouter}, {Addr: "192.168.1.30", Name: `TV "big"`, Layer: LayerLAN, Via: "router"}}
	if err := SetPingTargetsInFile(path, list); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	for _, want := range []string{"# mine", "# fast", "count: 1"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("lost %q:\n%s", want, data)
		}
	}
	cfg, err := ParseConfig(data)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	got := cfg.Targets.List()
	if len(got) != 3 || got[0] != list[0] || got[1] != list[1] || got[2] != list[2] {
		t.Errorf("read back %+v\n%s", got, data)
	}
}

func TestNetTargetsSaveFirst(t *testing.T) {
	var saved []NetTarget
	n := NewNetTargets(nil)
	n.SetPersist(func(l []NetTarget) error { saved = l; return nil })
	found := []NetTarget{{Addr: "192.168.1.1", Name: "router", Layer: LayerRouter}}
	if ok, err := n.SaveFirst(found); !ok || err != nil || len(saved) != 1 {
		t.Fatalf("first save: %v %v %v", ok, err, saved)
	}
	if ok, _ := n.SaveFirst([]NetTarget{{Addr: "1.1.1.1"}}); ok {
		t.Error("saved over a list")
	}
	if err := n.Set([]NetTarget{{Addr: "x y"}}); err == nil || len(n.List()) != 1 {
		t.Error("bad list accepted")
	}
}
