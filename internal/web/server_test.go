package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"fbmon/internal/core"
	"fbmon/internal/store"
)

func newTestServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg, _ := core.ParseConfig(nil)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := core.NewManager(core.NewRegistry(), st, cfg, core.NewBus(), core.SystemClock, log)
	static := fstest.MapFS{"index.html": {Data: []byte("<!DOCTYPE html><title>fbmon</title>")}}
	return New("127.0.0.1:0", Deps{
		Store: st, Manager: mgr, Clock: core.SystemClock, Log: log, Static: static, Version: "test",
	}), st
}

func TestHealth(t *testing.T) {
	srv, st := newTestServer(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d", rec.Code)
	}
	var h healthResponse
	if err := json.NewDecoder(rec.Body).Decode(&h); err != nil {
		t.Fatal(err)
	}
	if h.Status != "ok" || h.DB != "ok" || h.Version != "test" || h.Modules.Profile != core.ProfileLight {
		t.Errorf("health: %+v", h)
	}

	st.Close() // a dead database must turn health red
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/health", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("code %d with a closed database, want 503", rec.Code)
	}
}

func TestStaticIndex(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<title>fbmon</title>") {
		t.Errorf("GET / = %d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/api/health", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /api/health = %d, want 405", rec.Code)
	}
}
