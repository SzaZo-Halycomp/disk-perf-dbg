package web

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"fbmon/internal/core"
	"fbmon/internal/hostdisk"
)

// DisksDeps is what the Disks page needs (ADR 005).
type DisksDeps struct {
	Watch       *core.DiskWatch
	Sys, DevDir string
}

func (s *Server) diskRoutes(mux *http.ServeMux) {
	off := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if s.deps.Disks == nil {
				s.fail(w, http.StatusNotFound, errors.New("disks are not configured"))
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /api/disks", off(s.listDisks))
	mux.HandleFunc("PUT /api/disks", off(s.saveDisks))
}

// DiskRow is one disk on the Disks page: found on the host now, watched,
// or both.
type DiskRow struct {
	hostdisk.Disk
	Name    string `json:"name"`    // the watched name, or the default name to use when ticked
	Watched bool   `json:"watched"` // in the saved list
	Present bool   `json:"present"` // on the host now
	Pool    string `json:"pool,omitempty"`
}

type disksAnswer struct {
	Saved  bool      `json:"saved"`   // a choice was saved (else the first start has not run yet)
	DevDir string    `json:"dev_dir"` // where the device nodes are read
	Disks  []DiskRow `json:"disks"`
}

func (s *Server) listDisks(w http.ResponseWriter, r *http.Request) {
	d := s.deps.Disks
	dev := hostdisk.DevDir(d.DevDir)
	found := hostdisk.Scan(d.Sys, dev)
	list, saved := d.Watch.List()
	pools := s.diskPools(r)
	var rows []DiskRow
	matched := map[string]bool{}
	for _, ww := range hostdisk.Resolve(list, found) {
		row := DiskRow{Disk: ww.Disk, Name: ww.Name, Watched: true, Present: ww.Present}
		row.ID = ww.ID // keep the saved ID even when found under another of its names
		if ww.Present {
			matched[ww.Disk.Dev] = true
		}
		row.Pool = pools[ww.Name]
		rows = append(rows, row)
	}
	for _, f := range found {
		if !matched[f.Dev] {
			rows = append(rows, DiskRow{Disk: f, Name: hostdisk.DefaultName(f), Present: true})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Present != b.Present {
			return a.Present
		}
		return a.Dev < b.Dev
	})
	if rows == nil {
		rows = []DiskRow{}
	}
	writeJSON(w, http.StatusOK, disksAnswer{Saved: saved, DevDir: dev, Disks: rows})
}

// diskPools maps watched disk names to their ZFS pool (newest zpool status).
func (s *Server) diskPools(r *http.Request) map[string]string {
	out := map[string]string{}
	rows, err := s.deps.Store.DB().QueryContext(r.Context(), `SELECT disk, pool FROM zfs_vdev v WHERE disk IS NOT NULL
		AND ts = (SELECT MAX(ts) FROM zfs_vdev WHERE disk = v.disk)`)
	if err != nil {
		return out // no zfs module (table missing)
	}
	defer rows.Close()
	for rows.Next() {
		var disk, pool string
		if rows.Scan(&disk, &pool) == nil {
			out[disk] = pool
		}
	}
	return out
}

func (s *Server) saveDisks(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Watch []core.WatchedDisk `json:"watch"`
	}
	if err := readJSON(w, r, &body); err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	if body.Watch == nil {
		s.fail(w, http.StatusBadRequest, errors.New(`body needs "watch" (a list, may be empty)`))
		return
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for i, d := range body.Watch {
		d.ID, d.Name = strings.TrimSpace(d.ID), strings.TrimSpace(d.Name)
		switch {
		case d.ID == "" || d.Name == "":
			s.fail(w, http.StatusBadRequest, fmt.Errorf("disk %d: id and name are needed", i+1))
			return
		case len(d.Name) > 64:
			s.fail(w, http.StatusBadRequest, fmt.Errorf("disk %q: name longer than 64 characters", d.Name))
			return
		case ids[d.ID]:
			s.fail(w, http.StatusBadRequest, fmt.Errorf("disk %s listed twice", d.ID))
			return
		case names[d.Name]:
			s.fail(w, http.StatusBadRequest, fmt.Errorf("two disks named %q: charts could not tell them apart", d.Name))
			return
		}
		ids[d.ID], names[d.Name] = true, true
		body.Watch[i] = d
	}
	if err := s.deps.Disks.Watch.Set(body.Watch); err != nil {
		s.fail(w, http.StatusInternalServerError, fmt.Errorf("save: %w", err))
		return
	}
	s.listDisks(w, r)
}
