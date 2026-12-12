package cgroup

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fbmon/internal/docker"
	"fbmon/internal/modules/modtest"
)

const fixtures = "../../../testdata/cgroup"

// fakeDocker serves /_ping and /containers/json on a unix socket.
func fakeDocker(t *testing.T, containers string) *docker.Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	// the client prefixes an API version (/v1.xx/...)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			_, _ = w.Write([]byte(containers))
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return docker.New(sock)
}

func TestParsers(t *testing.T) {
	b, _ := os.ReadFile(fixtures + "/scope/io.pressure")
	if p := ParsePSITotals(string(b)); p.some != 417147926 || p.full != 416350967 {
		t.Errorf("psi %+v", p)
	}
	io := ParseIOStat("8:0 rbytes=8192 wbytes=3098546176 rios=2 wios=519029 dbytes=0 dios=0\n8:16 rbytes=100 wbytes=0 rios=1 wios=0\n")
	if io != (ioTotals{rbytes: 8292, wbytes: 3098546176, rios: 3, wios: 519029}) {
		t.Errorf("io %+v", io)
	}
	b, _ = os.ReadFile(fixtures + "/proc_pid_cgroup")
	if p := CgroupPath(string(b)); !strings.HasPrefix(p, "/system.slice/docker-82bf") {
		t.Errorf("path %q", p)
	}
	s, err := readSample(fixtures + "/scope")
	if err != nil || s.cpuUsageUs != 760383841 || s.memCurrent != 265232384 || s.memMax != 0 {
		t.Errorf("sample %+v %v", s, err)
	}
}

func TestCollect(t *testing.T) {
	sys := t.TempDir()
	modtest.WriteFile(t, sys, "fs/cgroup/cgroup.controllers", "cpu io memory\n")
	scope := filepath.Join(sys, "fs/cgroup/system.slice/docker-abc123.scope")
	modtest.CopyDir(t, fixtures+"/scope", scope)
	modtest.WriteFile(t, scope, "memory.max", "536870912\n")
	cfg := modtest.Config(t, "host: { sys: "+sys+", proc: /nonexistent }\n")
	list, _ := json.Marshal([]map[string]any{
		{"Id": "abc123", "Names": []string{"/fb-dev"}, "State": "running"},
		{"Id": "gone", "Names": []string{"/old"}, "State": "exited"},
	})
	m := New(cfg, fakeDocker(t, string(list)))
	ctx := context.Background()
	if r := m.Check(ctx); !r.Available {
		t.Fatalf("check: %s", r.Reason)
	}
	clock := modtest.NewClock(time.Unix(1_800_000_000, 0))
	env := modtest.Env(t, m, cfg, clock)
	if err := m.Start(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	// 2 s later: 1 s of CPU, 0.5 s throttled, 2 s of full io pressure... capped at 100 %.
	modtest.WriteFile(t, scope, "cpu.stat", "usage_usec 761383841\nthrottled_usec 500000\n")
	modtest.WriteFile(t, scope, "io.pressure", "some avg10=0 total=417547926\nfull avg10=0 total=416750967\n")
	modtest.WriteFile(t, scope, "io.stat", "8:0 rbytes=8192 wbytes=3100643328 rios=2 wios=519229\n")
	modtest.WriteFile(t, scope, "memory.events", "oom_kill 1\n")
	clock.Advance(2 * time.Second)
	if err := m.Collect(ctx, "light"); err != nil {
		t.Fatal(err)
	}
	lbl := `{"container":"fb-dev"}`
	check := func(name, labels string, want float64) {
		t.Helper()
		got, ok := modtest.Latest(t, env.Store, name)[labels]
		if !ok || !modtest.Near(got, want, 0.01) {
			t.Errorf("%s%s = %v (%v), want %v", name, labels, got, ok, want)
		}
	}
	check("cg.cpu_pct", lbl, 50)
	check("cg.throttled_pct", lbl, 25)
	check("cg.mem_mb", lbl, 252.94)
	check("cg.mem_limit_pct", lbl, 49.40)
	check("cg.oom_kills", lbl, 1)
	check("cg.psi_full_pct", `{"container":"fb-dev","resource":"io"}`, 20)
	check("cg.io_w_s", lbl, 100)
	check("cg.io_wkb_s", lbl, 1024)
}

func TestCheckWithoutDocker(t *testing.T) {
	sys := t.TempDir()
	modtest.WriteFile(t, sys, "fs/cgroup/cgroup.controllers", "cpu\n")
	cfg := modtest.Config(t, "host: { sys: "+sys+" }\n")
	if r := New(cfg, nil).Check(context.Background()); r.Available || !strings.Contains(r.Reason, "docker") {
		t.Errorf("%+v", r)
	}
}
