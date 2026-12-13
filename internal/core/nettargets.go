package core

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Layers of a network watch target (ADR 007): where it sits on the path
// out of the network. "" is a plain target with no place on the path.
const (
	LayerLAN      = "lan"      // a device inside: access point, switch, TV, printer
	LayerRouter   = "router"   // the default gateway
	LayerISP      = "isp"      // the first public hops after the router
	LayerInternet = "internet" // public addresses
)

// Layers lists the layers in path order, from this machine outwards.
var Layers = []string{LayerLAN, LayerRouter, LayerISP, LayerInternet}

// NetTarget is one ping target (modules.ping.targets). In YAML it is an
// address string or a map {addr, name, layer, via}.
type NetTarget struct {
	Addr  string `yaml:"addr" json:"addr"`
	Name  string `yaml:"name,omitempty" json:"name,omitempty"`
	Layer string `yaml:"layer,omitempty" json:"layer,omitempty"`
	Via   string `yaml:"via,omitempty" json:"via,omitempty"` // the name of the target this one hangs behind
}

// Label is how charts and reports call the target: its name, else its address.
func (t NetTarget) Label() string {
	if t.Name != "" {
		return t.Name
	}
	return t.Addr
}

// ParseNetTargets reads modules.ping.targets: a list of address strings
// and {addr, name, layer, via} maps.
func ParseNetTargets(v any) ([]NetTarget, error) {
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("targets: want a list")
	}
	out := make([]NetTarget, 0, len(list))
	for i, x := range list {
		var t NetTarget
		switch e := x.(type) {
		case string:
			t.Addr = e
		case map[string]any:
			for k, val := range e {
				s, ok := val.(string)
				if !ok && val != nil {
					return nil, fmt.Errorf("targets[%d].%s: want text", i, k)
				}
				switch k {
				case "addr":
					t.Addr = s
				case "name":
					t.Name = s
				case "layer":
					t.Layer = s
				case "via":
					t.Via = s
				default:
					return nil, fmt.Errorf("targets[%d]: unknown key %q", i, k)
				}
			}
		default:
			return nil, fmt.Errorf("targets[%d]: want an address or {addr, name, layer, via}", i)
		}
		out = append(out, t)
	}
	return out, CheckNetTargets(out)
}

// CheckNetTargets trims the targets in place and checks them: an address
// each, known layers, unique addresses and names, via naming another
// target.
func CheckNetTargets(list []NetTarget) error {
	addrs, names := map[string]bool{}, map[string]bool{}
	for i := range list {
		t := &list[i]
		t.Addr, t.Name, t.Layer, t.Via = strings.TrimSpace(t.Addr), strings.TrimSpace(t.Name), strings.TrimSpace(t.Layer), strings.TrimSpace(t.Via)
		switch {
		case t.Addr == "" || strings.ContainsAny(t.Addr, " /,"):
			return fmt.Errorf("target %d: %q is not an address or host name", i+1, t.Addr)
		case len(t.Name) > 64:
			return fmt.Errorf("target %s: name longer than 64 characters", t.Addr)
		case t.Layer != "" && !slices.Contains(Layers, t.Layer):
			return fmt.Errorf("target %s: layer %q is none of %s", t.Addr, t.Layer, strings.Join(Layers, ", "))
		case addrs[t.Addr]:
			return fmt.Errorf("target %s listed twice", t.Addr)
		case t.Name != "" && names[t.Name]:
			return fmt.Errorf("two targets named %q: charts could not tell them apart", t.Name)
		}
		addrs[t.Addr] = true
		if t.Name != "" {
			names[t.Name] = true
		}
	}
	for _, t := range list {
		switch {
		case t.Via == "":
		case t.Via == t.Name:
			return fmt.Errorf("target %s: via names itself", t.Label())
		case !names[t.Via]:
			return fmt.Errorf("target %s: via %q names no target", t.Label(), t.Via)
		}
	}
	return nil
}

// NetTargets is the live ping target list: the ping module reads it each
// round; the Network page changes it (ADR 007).
type NetTargets struct {
	mu      sync.RWMutex
	list    []NetTarget
	persist func([]NetTarget) error
}

// NewNetTargets starts from the configured list.
func NewNetTargets(list []NetTarget) *NetTargets {
	return &NetTargets{list: slices.Clone(list)}
}

// SetPersist sets the function that saves the list to the config file.
func (n *NetTargets) SetPersist(f func([]NetTarget) error) {
	n.mu.Lock()
	n.persist = f
	n.mu.Unlock()
}

// List returns the targets.
func (n *NetTargets) List() []NetTarget {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return slices.Clone(n.list)
}

// Set checks and saves a new list (persisted first: if that fails nothing
// changes).
func (n *NetTargets) Set(list []NetTarget) error {
	list = slices.Clone(list)
	if err := CheckNetTargets(list); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.setLocked(list)
}

func (n *NetTargets) setLocked(list []NetTarget) error {
	if n.persist != nil {
		if err := n.persist(list); err != nil {
			return err
		}
	}
	n.list = list
	return nil
}

// SaveFirst saves found when no target is configured yet: the first start
// of a network watch (discover: true) keeps what discovery found. It
// reports whether it saved.
func (n *NetTargets) SaveFirst(found []NetTarget) (bool, error) {
	found = slices.Clone(found)
	if err := CheckNetTargets(found); err != nil {
		return false, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.list) > 0 || len(found) == 0 {
		return false, nil // a list was saved meanwhile (Network page): keep it
	}
	return true, n.setLocked(found)
}
