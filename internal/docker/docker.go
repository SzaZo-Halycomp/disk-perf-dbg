// Package docker is a minimal Docker Engine API client over the unix socket
// (docs/CLAUDE.md: no Docker SDK). It can list and inspect containers and
// run a few allowed commands in them (SPEC §10.5): fb_lock_print, tail, and
// cat of firebird.conf. Every other exec is refused here, before it reaches
// the daemon.
package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// apiVersion is old enough for every engine still in use (Docker 20.10+).
const apiVersion = "v1.41"

// Client talks to one Docker daemon.
type Client struct {
	socket string
	http   *http.Client
}

// New returns a client for the unix socket at path. It does not connect.
func New(socket string) *Client {
	c := &Client{socket: socket}
	c.http = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return c.dial(ctx)
		},
		MaxIdleConns:    2,
		IdleConnTimeout: 30 * time.Second,
	}}
	return c
}

func (c *Client) dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", c.socket)
}

// Socket is the socket path.
func (c *Client) Socket() string { return c.socket }

// Error is a non-2xx answer of the daemon.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("docker: %d %s", e.Status, e.Message) }

// IsNotFound reports a 404 (no such container).
func IsNotFound(err error) bool {
	var de *Error
	return errors.As(err, &de) && de.Status == http.StatusNotFound
}

func (c *Client) do(ctx context.Context, method, p string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker/"+apiVersion+p, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("docker %s: %w", c.socket, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return decodeError(resp)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func decodeError(resp *http.Response) error {
	var e struct {
		Message string `json:"message"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if json.Unmarshal(b, &e) != nil || e.Message == "" {
		e.Message = strings.TrimSpace(string(b))
	}
	return &Error{Status: resp.StatusCode, Message: e.Message}
}

// Ping checks the daemon answers.
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/_ping", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("docker %s: %w", c.socket, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return decodeError(resp)
	}
	return nil
}

// Container is what fbmon needs from a container.
type Container struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"` // without the leading slash
	Image   string            `json:"image"`
	Running bool              `json:"running"`
	PID     int               `json:"pid"` // host pid of its init process, 0 when stopped
	Labels  map[string]string `json:"labels,omitempty"`
	// NetworkMode is "host", "bridge", "container:<id>" or a network name;
	// Networks are the networks it is attached to (Inspect only).
	NetworkMode string             `json:"network_mode,omitempty"`
	Networks    map[string]Network `json:"networks,omitempty"`
}

// Network is a container's attachment to a Docker network.
type Network struct {
	ID string `json:"id"`
	IP string `json:"ip"`
}

// BridgeInterface returns the host interface of a Docker bridge network:
// docker0 for the default "bridge" network, br-<first 12 of the id> for a
// user-defined one (Docker's naming unless the network sets its own name).
func BridgeInterface(name string, n Network) string {
	if name == "bridge" {
		return "docker0"
	}
	if len(n.ID) < 12 {
		return ""
	}
	return "br-" + n.ID[:12]
}

// Inspect returns the container with this name or id.
func (c *Client) Inspect(ctx context.Context, nameOrID string) (Container, error) {
	var raw struct {
		ID     string
		Name   string
		Config struct {
			Image  string
			Labels map[string]string
		}
		State struct {
			Running bool
			Pid     int
		}
		HostConfig struct {
			NetworkMode string
		}
		NetworkSettings struct {
			Networks map[string]struct {
				NetworkID string
				IPAddress string
			}
		}
	}
	if err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(nameOrID)+"/json", nil, &raw); err != nil {
		return Container{}, err
	}
	ct := Container{ID: raw.ID, Name: strings.TrimPrefix(raw.Name, "/"), Image: raw.Config.Image,
		Running: raw.State.Running, PID: raw.State.Pid, Labels: raw.Config.Labels, NetworkMode: raw.HostConfig.NetworkMode}
	for name, n := range raw.NetworkSettings.Networks {
		if ct.Networks == nil {
			ct.Networks = map[string]Network{}
		}
		ct.Networks[name] = Network{ID: n.NetworkID, IP: n.IPAddress}
	}
	return ct, nil
}

// List returns the running containers.
func (c *Client) List(ctx context.Context) ([]Container, error) {
	var raw []struct {
		ID     string `json:"Id"`
		Names  []string
		Image  string
		State  string
		Labels map[string]string
	}
	if err := c.do(ctx, http.MethodGet, "/containers/json", nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Container, 0, len(raw))
	for _, r := range raw {
		name := ""
		if len(r.Names) > 0 {
			name = strings.TrimPrefix(r.Names[0], "/")
		}
		out = append(out, Container{ID: r.ID, Name: name, Image: r.Image, Running: r.State == "running", Labels: r.Labels})
	}
	return out, nil
}

// ---- exec --------------------------------------------------------------------

// ErrNotAllowed is returned for a command outside SPEC §10.5.
var ErrNotAllowed = errors.New("docker exec: command not allowed (SPEC §10.5)")

// Allowed reports whether cmd may be run in a container (SPEC §10.5):
// fb_lock_print, tail, and cat of a firebird.conf.
func Allowed(cmd []string) bool {
	if len(cmd) == 0 {
		return false
	}
	switch path.Base(cmd[0]) {
	case "fb_lock_print", "tail":
		return true
	case "cat":
		return len(cmd) == 2 && path.Base(cmd[1]) == "firebird.conf"
	}
	return false
}

// MaxOutput caps what Exec collects from one stream.
const MaxOutput = 8 << 20

// ExecResult is a finished command.
type ExecResult struct {
	Stdout    []byte
	Stderr    []byte
	ExitCode  int
	Truncated bool // output went over MaxOutput and was cut
}

// Exec runs an allowed command in container and waits for it. env holds
// KEY=value pairs (not shown in the container's process list).
func (c *Client) Exec(ctx context.Context, container string, cmd, env []string) (ExecResult, error) {
	if !Allowed(cmd) {
		return ExecResult{}, fmt.Errorf("%w: %s", ErrNotAllowed, strings.Join(cmd, " "))
	}
	var created struct{ ID string }
	err := c.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(container)+"/exec", map[string]any{
		"AttachStdout": true, "AttachStderr": true, "Tty": false, "Cmd": cmd, "Env": env,
	}, &created)
	if err != nil {
		return ExecResult{}, err
	}

	conn, err := c.dial(ctx)
	if err != nil {
		return ExecResult{}, fmt.Errorf("docker %s: %w", c.socket, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	body := `{"Detach":false,"Tty":false}`
	fmt.Fprintf(conn, "POST /%s/exec/%s/start HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\n"+
		"Connection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: %d\r\n\r\n%s", apiVersion, created.ID, len(body), body)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		return ExecResult{}, ctxErr(ctx, fmt.Errorf("docker exec start: %w", err))
	}
	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return ExecResult{}, decodeError(resp)
	}

	var res ExecResult
	var outBuf, errBuf limitedBuffer
	if err := demux(br, &outBuf, &errBuf); err != nil {
		return ExecResult{}, ctxErr(ctx, fmt.Errorf("docker exec read: %w", err))
	}
	res.Stdout, res.Stderr = outBuf.b.Bytes(), errBuf.b.Bytes()
	res.Truncated = outBuf.cut || errBuf.cut

	var info struct {
		ExitCode int
		Running  bool
	}
	if err := c.do(ctx, http.MethodGet, "/exec/"+created.ID+"/json", nil, &info); err != nil {
		return res, err
	}
	res.ExitCode = info.ExitCode
	return res, nil
}

func ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// demux splits Docker's multiplexed stream: an 8-byte header (stream type,
// 3 zero bytes, big-endian length) before each frame.
func demux(r io.Reader, stdout, stderr io.Writer) error {
	var hdr [8]byte
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		n := int64(binary.BigEndian.Uint32(hdr[4:]))
		var w io.Writer = io.Discard
		switch hdr[0] {
		case 1:
			w = stdout
		case 2:
			w = stderr
		}
		if _, err := io.CopyN(w, r, n); err != nil {
			return err
		}
	}
}

type limitedBuffer struct {
	b   bytes.Buffer
	cut bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := MaxOutput - l.b.Len(); len(p) > room {
		l.cut = true
		if room > 0 {
			l.b.Write(p[:room])
		}
		return len(p), nil
	}
	return l.b.Write(p)
}
