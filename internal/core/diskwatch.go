package core

import (
	"slices"
	"sync"
)

// DisksConfig is the "disks:" section: where the host's device nodes are,
// and which disks fbmon watches (ADR 005). Disks are named by a stable ID
// (a /dev/disk/by-id name), never by sdX, which changes when a disk is
// added or removed.
type DisksConfig struct {
	DevDir string `yaml:"dev_dir,omitempty"` // the host's /dev, mounted read-only (default /host/dev, else /dev)
	// Watch is the saved choice; nil until saved (the first start saves
	// every disk found).
	Watch *[]WatchedDisk `yaml:"watch,omitempty"`
}

// WatchedDisk is one disk fbmon monitors: its stable ID and the name that
// charts and reports use.
type WatchedDisk struct {
	ID   string `yaml:"id" json:"id"`
	Name string `yaml:"name" json:"name"`
}

// DiskWatch is the live watch list: the disks, smart and zfs modules read
// it each cycle; the Disks page changes it.
type DiskWatch struct {
	mu      sync.RWMutex
	saved   bool
	list    []WatchedDisk
	persist func([]WatchedDisk) error
}

// NewDiskWatch starts from the configured list (nil = not saved yet).
func NewDiskWatch(list *[]WatchedDisk) *DiskWatch {
	w := &DiskWatch{}
	if list != nil {
		w.saved, w.list = true, slices.Clone(*list)
	}
	return w
}

// SetPersist sets the function that saves the list to the config file.
func (w *DiskWatch) SetPersist(f func([]WatchedDisk) error) {
	w.mu.Lock()
	w.persist = f
	w.mu.Unlock()
}

// List returns the watched disks and whether the choice was saved.
func (w *DiskWatch) List() ([]WatchedDisk, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return slices.Clone(w.list), w.saved
}

// Name returns the name of a watched disk by ID.
func (w *DiskWatch) Name(id string) (string, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	for _, d := range w.list {
		if d.ID == id {
			return d.Name, true
		}
	}
	return "", false
}

// Set saves a new list (persisted first: if that fails nothing changes).
func (w *DiskWatch) Set(list []WatchedDisk) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.persist != nil {
		if err := w.persist(list); err != nil {
			return err
		}
	}
	w.list, w.saved = slices.Clone(list), true
	return nil
}

// SaveFirst saves found as the list when no choice was saved yet: at the
// first start fbmon watches every disk it finds. It reports whether it saved.
func (w *DiskWatch) SaveFirst(found []WatchedDisk) (bool, error) {
	w.mu.RLock()
	saved := w.saved
	w.mu.RUnlock()
	if saved || len(found) == 0 {
		return false, nil
	}
	return true, w.Set(found)
}
