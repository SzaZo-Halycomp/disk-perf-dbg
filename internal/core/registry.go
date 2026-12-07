package core

import (
	"errors"
	"fmt"
)

// Registry holds every module compiled into fbmon.
type Registry struct {
	mods   []Module
	byName map[string]Module
}

func NewRegistry() *Registry {
	return &Registry{byName: make(map[string]Module)}
}

// Register adds m. Names must be unique.
func (r *Registry) Register(m Module) error {
	name := m.Name()
	if name == "" {
		return errors.New("module with empty name")
	}
	if _, dup := r.byName[name]; dup {
		return fmt.Errorf("module %q registered twice", name)
	}
	r.mods = append(r.mods, m)
	r.byName[name] = m
	return nil
}

// Modules returns the registered modules in registration order.
func (r *Registry) Modules() []Module { return append([]Module(nil), r.mods...) }
