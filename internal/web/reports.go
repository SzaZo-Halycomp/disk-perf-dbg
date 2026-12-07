package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"fbmon/internal/report"
	"fbmon/internal/store"
)

// ReportDeps is what the report endpoints need; nil Reports switches them off.
type ReportDeps struct {
	Builder *report.Builder
	Engine  *report.Engine
	Dir     string // /data/reports
}

// reportBuild serializes report builds: one at a time is plenty for a LAN
// tool and keeps a big range from starving the collectors.
var reportBuild sync.Mutex

// reportTimeout bounds one build (and the request's write deadline).
const reportTimeout = 5 * time.Minute

func (s *Server) reportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/reports", s.listReports)
	mux.HandleFunc("POST /api/reports", s.createReport)
	mux.HandleFunc("GET /api/reports/{id}/html", s.reportHTML)
	mux.HandleFunc("GET /api/reports/{id}/zip", s.reportZip)
	mux.HandleFunc("DELETE /api/reports/{id}", s.deleteReport)
	mux.HandleFunc("GET /api/incidents/{id}/verdicts", s.incidentVerdicts)
}

func (s *Server) reportsOn(w http.ResponseWriter) bool {
	if s.deps.Reports == nil {
		s.fail(w, http.StatusServiceUnavailable, errors.New("reports are not set up"))
		return false
	}
	return true
}

func (s *Server) listReports(w http.ResponseWriter, r *http.Request) {
	if !s.reportsOn(w) {
		return
	}
	list, err := s.deps.Store.ListReports(r.Context(), 200)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

type reportRequest struct {
	Scope      string `json:"scope"` // run, incident or range
	RunID      int64  `json:"run_id"`
	IncidentID int64  `json:"incident_id"`
	From       int64  `json:"from"`
	To         int64  `json:"to"`
	Name       string `json:"name"`
	Anonymize  bool   `json:"anonymize"`
}

// scope turns a request into a report scope: a run's whole span, an
// incident ±2 min (as on its detail page), or the given range.
func (s *Server) scope(ctx context.Context, q reportRequest) (report.Scope, error) {
	now := s.deps.Clock.Now().UnixMilli()
	switch q.Scope {
	case "run":
		run, err := s.deps.Store.GetRun(ctx, q.RunID)
		if err != nil {
			return report.Scope{}, fmt.Errorf("run %d: %w", q.RunID, err)
		}
		end := run.EndedAt
		if end == 0 {
			end = now
		}
		return report.Scope{Kind: "run", From: run.StartedAt, To: end, RunID: run.ID}, nil
	case "incident":
		in, err := s.deps.Store.GetIncident(ctx, q.IncidentID)
		if err != nil {
			return report.Scope{}, fmt.Errorf("incident %d: %w", q.IncidentID, err)
		}
		end := in.ClosedAt
		if end == 0 {
			end = now
		}
		win := IncidentWindow.Milliseconds()
		return report.Scope{Kind: "incident", From: in.OpenedAt - win, To: end + win, IncidentID: in.ID, RunID: in.RunID}, nil
	case "range", "":
		if q.From <= 0 || q.To <= q.From {
			return report.Scope{}, errors.New("range: from must be before to")
		}
		return report.Scope{Kind: "range", From: q.From, To: min(q.To, now)}, nil
	}
	return report.Scope{}, fmt.Errorf("scope %q: want run, incident or range", q.Scope)
}

func (s *Server) createReport(w http.ResponseWriter, r *http.Request) {
	if !s.reportsOn(w) {
		return
	}
	var q reportRequest
	if err := readJSON(w, r, &q); err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	if len(q.Name) > 100 {
		s.fail(w, http.StatusBadRequest, errors.New("name: at most 100 characters"))
		return
	}
	sc, err := s.scope(r.Context(), q)
	if errors.Is(err, store.ErrNotFound) {
		s.fail(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(reportTimeout + 10*time.Second))
	reportBuild.Lock()
	defer reportBuild.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), reportTimeout)
	defer cancel()
	start := time.Now()
	rep, err := s.deps.Reports.Builder.Build(ctx, report.Options{Name: strings.TrimSpace(q.Name), Scope: sc,
		Anonymize: q.Anonymize, Tables: s.eventTables(), Dir: s.deps.Reports.Dir, Version: s.deps.Version})
	if err != nil {
		s.fail(w, http.StatusInternalServerError, fmt.Errorf("report: %w", err))
		return
	}
	s.deps.Log.Info("report generated", "report", rep.ID, "name", rep.Name, "top", rep.TopVerdict, "took", time.Since(start))
	writeJSON(w, http.StatusCreated, rep)
}

// reportByID loads the report and checks its directory is under the
// reports directory.
func (s *Server) reportByID(w http.ResponseWriter, r *http.Request) (store.Report, bool) {
	if !s.reportsOn(w) {
		return store.Report{}, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.fail(w, http.StatusBadRequest, errors.New("id must be a number"))
		return store.Report{}, false
	}
	rep, err := s.deps.Store.GetReport(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.fail(w, http.StatusNotFound, fmt.Errorf("no report %d", id))
		return rep, false
	}
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return rep, false
	}
	base, _ := filepath.Abs(s.deps.Reports.Dir)
	p, _ := filepath.Abs(rep.Path)
	if rel, err := filepath.Rel(base, p); err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		s.fail(w, http.StatusInternalServerError, fmt.Errorf("report %d is outside the reports directory", id))
		return rep, false
	}
	return rep, true
}

func (s *Server) reportHTML(w http.ResponseWriter, r *http.Request) {
	rep, ok := s.reportByID(w, r)
	if !ok {
		return
	}
	data, err := os.ReadFile(filepath.Join(rep.Path, "report.html"))
	if err != nil {
		s.fail(w, http.StatusNotFound, fmt.Errorf("report %d: files are gone", rep.ID))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// self-contained: no scripts, no outside requests
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:")
	_, _ = w.Write(data)
}

func (s *Server) reportZip(w http.ResponseWriter, r *http.Request) {
	rep, ok := s.reportByID(w, r)
	if !ok {
		return
	}
	if _, err := os.Stat(rep.Path); err != nil {
		s.fail(w, http.StatusNotFound, fmt.Errorf("report %d: files are gone", rep.ID))
		return
	}
	base := filepath.Base(rep.Path)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="fbmon-`+base+`.zip"`)
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(reportTimeout))
	if err := report.WriteZip(w, rep.Path, "fbmon-"+base); err != nil {
		s.deps.Log.Warn("report zip", "report", rep.ID, "err", err)
	}
}

func (s *Server) deleteReport(w http.ResponseWriter, r *http.Request) {
	rep, ok := s.reportByID(w, r)
	if !ok {
		return
	}
	if err := os.RemoveAll(rep.Path); err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.deps.Store.DeleteReport(r.Context(), rep.ID); err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// incidentVerdicts evaluates the rules on one incident for its detail page
// (the window the report engine uses: the incident ± 30 s).
func (s *Server) incidentVerdicts(w http.ResponseWriter, r *http.Request) {
	if !s.reportsOn(w) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.fail(w, http.StatusBadRequest, errors.New("id must be a number"))
		return
	}
	in, err := s.deps.Store.GetIncident(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.fail(w, http.StatusNotFound, fmt.Errorf("no incident %d", id))
		return
	}
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	in = s.live(in)
	end := in.ClosedAt
	if end == 0 {
		end = s.deps.Clock.Now().UnixMilli()
	}
	pad := report.IncidentPad.Milliseconds()
	win, err := s.deps.Reports.Engine.EvaluateWindow(r.Context(), in.OpenedAt-pad, end+pad, &in)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, win)
}
