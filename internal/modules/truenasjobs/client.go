package truenasjobs

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"time"

	"golang.org/x/net/websocket"
)

// client is one short TrueNAS API session over its websocket: the JSON-RPC
// 2.0 API at /api/current (TrueNAS 25.04+) or, as fallback, the older
// protocol at /websocket (24.x).
type client struct {
	ws     *websocket.Conn
	legacy bool
	next   int
}

// RPCError is an error the API returned for a call.
type RPCError struct {
	Method  string
	Message string
}

func (e *RPCError) Error() string { return fmt.Sprintf("truenas %s: %s", e.Method, e.Message) }

// dial connects and logs in with the API key.
func dial(base string, insecure bool, key string, timeout time.Duration) (*client, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("truenas url: %w", err)
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "wss"
	case "http", "ws":
		u.Scheme = "ws"
	default:
		return nil, fmt.Errorf("truenas url %q: want https:// or http://", base)
	}
	origin := *u
	origin.Scheme = map[string]string{"wss": "https", "ws": "http"}[u.Scheme]
	var errs []error
	for _, p := range []struct {
		path   string
		legacy bool
	}{{"/api/current", false}, {"/websocket", true}} {
		u.Path = p.path
		cfg, err := websocket.NewConfig(u.String(), origin.String())
		if err != nil {
			return nil, err
		}
		cfg.TlsConfig = &tls.Config{InsecureSkipVerify: insecure, ServerName: u.Hostname()} //nolint:gosec // localhost or configured
		cfg.Dialer = &net.Dialer{Timeout: timeout}
		ws, err := websocket.DialConfig(cfg)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p.path, err))
			continue
		}
		_ = ws.SetDeadline(time.Now().Add(timeout))
		c := &client{ws: ws, legacy: p.legacy}
		if err := c.handshake(); err != nil {
			ws.Close()
			return nil, err
		}
		var ok bool
		if err := c.call("auth.login_with_api_key", []any{key}, &ok); err != nil {
			ws.Close()
			return nil, err
		}
		if !ok {
			ws.Close()
			return nil, errors.New("truenas: the API key was refused")
		}
		return c, nil
	}
	return nil, fmt.Errorf("truenas: cannot open the API websocket: %w", errors.Join(errs...))
}

func (c *client) Close() error { return c.ws.Close() }

func (c *client) handshake() error {
	if !c.legacy {
		return nil
	}
	if err := websocket.JSON.Send(c.ws, map[string]any{"msg": "connect", "version": "1", "support": []string{"1"}}); err != nil {
		return err
	}
	var m struct {
		Msg string `json:"msg"`
	}
	if err := websocket.JSON.Receive(c.ws, &m); err != nil {
		return err
	}
	if m.Msg != "connected" {
		return fmt.Errorf("truenas: handshake answered %q", m.Msg)
	}
	return nil
}

// call runs one method and decodes its result into out.
func (c *client) call(method string, params []any, out any) error {
	c.next++
	id := c.next
	var req map[string]any
	if c.legacy {
		req = map[string]any{"id": strconv.Itoa(id), "msg": "method", "method": method, "params": params}
	} else {
		req = map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	}
	if err := websocket.JSON.Send(c.ws, req); err != nil {
		return err
	}
	for {
		var resp struct {
			ID     json.RawMessage `json:"id"`
			Msg    string          `json:"msg"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
				Reason  string `json:"reason"`
				Data    *struct {
					Reason string `json:"reason"`
				} `json:"data"`
			} `json:"error"`
		}
		if err := websocket.JSON.Receive(c.ws, &resp); err != nil {
			return err
		}
		if c.legacy && resp.Msg == "ping" {
			_ = websocket.JSON.Send(c.ws, map[string]any{"msg": "pong"})
			continue
		}
		if !sameID(resp.ID, id) {
			continue // a notification or an event
		}
		if resp.Error != nil {
			msg := resp.Error.Message
			if resp.Error.Reason != "" {
				msg = resp.Error.Reason
			}
			if resp.Error.Data != nil && resp.Error.Data.Reason != "" {
				msg = resp.Error.Data.Reason
			}
			return &RPCError{Method: method, Message: msg}
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(resp.Result, out)
	}
}

func sameID(raw json.RawMessage, id int) bool {
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n == id
	}
	var s string
	return json.Unmarshal(raw, &s) == nil && s == strconv.Itoa(id)
}
