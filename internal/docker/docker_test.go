package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAllowed(t *testing.T) {
	for cmd, want := range map[string]bool{
		"/opt/firebird/bin/fb_lock_print -d /db/x.fdb -o": true,
		"tail -c 65536 /opt/firebird/firebird.log":        true,
		"cat /opt/firebird/firebird.conf":                 true,
		"cat /etc/passwd":                                 false,
		"cat /opt/firebird/firebird.conf /etc/shadow":     false,
		"sh -c echo x > /tmp/f":                           false,
		"/opt/firebird/bin/fbtracemgr -se service_mgr":    false, // ADR 002
		"/opt/firebird/bin/gfix -sweep /db/x.fdb":         false,
		"": false,
	} {
		if got := Allowed(strings.Fields(cmd)); got != want {
			t.Errorf("Allowed(%q) = %v, want %v", cmd, got, want)
		}
	}
}

func frame(stream byte, s string) []byte {
	h := make([]byte, 8)
	h[0] = stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
	return append(h, s...)
}

// fakeDaemon serves the few endpoints the client uses on a unix socket.
func fakeDaemon(t *testing.T) (*Client, *[]string) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var execCmds []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_ping", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("OK")) })
	mux.HandleFunc("GET /v1.41/containers/{name}/json", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("name") != "fb" {
			w.WriteHeader(404)
			w.Write([]byte(`{"message":"No such container: ` + r.PathValue("name") + `"}`))
			return
		}
		w.Write([]byte(`{"Id":"abc123","Name":"/fb","Config":{"Image":"firebirdsql/firebird:5"},"State":{"Running":true,"Pid":4242},` +
			`"HostConfig":{"NetworkMode":"pts_default"},"NetworkSettings":{"Networks":{"pts_default":{"NetworkID":"2b3c3d4a8a99f00d","IPAddress":"172.18.0.2"}}}}`))
	})
	mux.HandleFunc("POST /v1.41/containers/{name}/exec", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Cmd, Env []string }
		json.NewDecoder(r.Body).Decode(&body)
		execCmds = append(execCmds, strings.Join(body.Cmd, " ")+"|"+strings.Join(body.Env, ","))
		w.WriteHeader(201)
		w.Write([]byte(`{"Id":"exec1"}`))
	})
	mux.HandleFunc("POST /v1.41/exec/exec1/start", func(w http.ResponseWriter, r *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		buf.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		buf.Write(frame(1, "LOCK_HEADER BLOCK\n"))
		buf.Write(frame(2, "warning on stderr\n"))
		buf.Write(frame(1, "\tVersion: 147\n"))
		buf.Flush()
	})
	mux.HandleFunc("GET /v1.41/exec/exec1/json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ExitCode":3,"Running":false}`))
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return New(sock), &execCmds
}

func TestFakeDaemon(t *testing.T) {
	c, cmds := fakeDaemon(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	ct, err := c.Inspect(ctx, "fb")
	if err != nil || !reflect.DeepEqual(ct, Container{ID: "abc123", Name: "fb", Image: "firebirdsql/firebird:5", Running: true, PID: 4242,
		NetworkMode: "pts_default", Networks: map[string]Network{"pts_default": {ID: "2b3c3d4a8a99f00d", IP: "172.18.0.2"}}}) {
		t.Fatalf("inspect %+v %v", ct, err)
	}
	if _, err := c.Inspect(ctx, "nope"); !IsNotFound(err) || !strings.Contains(err.Error(), "No such container: nope") {
		t.Errorf("missing container: %v", err)
	}
	res, err := c.Exec(ctx, "fb", []string{"fb_lock_print", "-d", "/db/x.fdb", "-o"}, []string{"ISC_USER=SYSDBA"})
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Stdout) != "LOCK_HEADER BLOCK\n\tVersion: 147\n" || string(res.Stderr) != "warning on stderr\n" || res.ExitCode != 3 {
		t.Errorf("exec %q %q %d", res.Stdout, res.Stderr, res.ExitCode)
	}
	if len(*cmds) != 1 || (*cmds)[0] != "fb_lock_print -d /db/x.fdb -o|ISC_USER=SYSDBA" {
		t.Errorf("exec create %q", *cmds)
	}
	// A forbidden command never reaches the daemon.
	if _, err := c.Exec(ctx, "fb", []string{"sh", "-c", "id"}, nil); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("sh allowed: %v", err)
	}
	if len(*cmds) != 1 {
		t.Error("forbidden command was sent")
	}
}

func TestDemuxLimit(t *testing.T) {
	var out, errb limitedBuffer
	big := strings.Repeat("x", MaxOutput+10)
	if err := demux(bytes.NewReader(frame(1, big)), &out, &errb); err != nil {
		t.Fatal(err)
	}
	if out.b.Len() != MaxOutput || !out.cut {
		t.Errorf("len %d cut %v", out.b.Len(), out.cut)
	}
}

// TestLive runs against the real daemon when FBMON_TEST_DOCKER_CONTAINER
// names a running Firebird container (make test-fb sets fb-dev).
func TestLive(t *testing.T) {
	name := os.Getenv("FBMON_TEST_DOCKER_CONTAINER")
	if name == "" {
		t.Skip("set FBMON_TEST_DOCKER_CONTAINER (and mount /var/run/docker.sock)")
	}
	c := New("/var/run/docker.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ct, err := c.Inspect(ctx, name)
	if err != nil || !ct.Running || ct.PID == 0 {
		t.Fatalf("inspect %+v %v", ct, err)
	}
	res, err := c.Exec(ctx, name, []string{"tail", "-n", "3", "/opt/firebird/firebird.log"}, nil)
	if err != nil || res.ExitCode != 0 || len(res.Stdout) == 0 {
		t.Fatalf("tail: %+v %v", res, err)
	}
	res, err = c.Exec(ctx, name, []string{"tail", "-n", "1", "/no/such/file"}, nil)
	if err != nil || res.ExitCode == 0 || len(res.Stderr) == 0 {
		t.Errorf("failing tail: exit %d stderr %q err %v", res.ExitCode, res.Stderr, err)
	}
	list, err := c.List(ctx)
	found := false
	for _, x := range list {
		found = found || x.Name == name
	}
	if err != nil || !found {
		t.Errorf("list: %v, %s found %v", err, name, found)
	}
}

func TestBridgeInterface(t *testing.T) {
	if got := BridgeInterface("pts_default", Network{ID: "2b3c3d4a8a99f00d"}); got != "br-2b3c3d4a8a99" {
		t.Error(got)
	}
	if got := BridgeInterface("bridge", Network{ID: "whatever"}); got != "docker0" {
		t.Error(got)
	}
}
