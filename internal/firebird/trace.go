package firebird

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"

	"github.com/nakagami/firebirdsql"
)

// Trace sessions run over the Services API (ADR 002): no docker exec and no
// configuration file in the Firebird container.

// TraceInfo is one session from the server's list.
type TraceInfo struct {
	ID   int32
	Name string
}

func (c *Client) addr() string { return net.JoinHostPort(c.cfg.Host, strconv.Itoa(c.cfg.Port)) }

func (c *Client) serviceOptions() firebirdsql.ServiceManagerOptions {
	opts := []firebirdsql.ServiceManagerOption{}
	if c.cfg.AuthPlugin != "" {
		opts = append(opts, firebirdsql.WithAuthPlugin(c.cfg.AuthPlugin))
	}
	if strings.EqualFold(c.cfg.WireCrypt, "disabled") || strings.EqualFold(c.cfg.WireCrypt, "false") {
		opts = append(opts, firebirdsql.WithoutWireCrypt())
	}
	return firebirdsql.NewServiceManagerOptions(opts...)
}

var reTraceList = regexp.MustCompile(`(?m)^Session ID: (\d+)\s*\n\s*name:\s*(.*?)\s*$`)

// ListTraces returns the trace sessions the user can see.
func (c *Client) ListTraces(ctx context.Context) ([]TraceInfo, error) {
	tm, err := firebirdsql.NewTraceManager(c.addr(), c.cfg.User, c.cfg.Password, c.serviceOptions())
	if err != nil {
		return nil, err
	}
	out, err := tm.ListContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("list trace sessions: %w", err)
	}
	return parseTraceList(out), nil
}

func parseTraceList(out string) []TraceInfo {
	var list []TraceInfo
	for _, m := range reTraceList.FindAllStringSubmatch(out, -1) {
		id, _ := strconv.ParseInt(m[1], 10, 32)
		list = append(list, TraceInfo{ID: int32(id), Name: m[2]})
	}
	return list
}

// StopTrace stops session id (for example a stale one from an earlier run).
func (c *Client) StopTrace(ctx context.Context, id int32) error {
	svc, err := firebirdsql.NewServiceManagerContext(ctx, c.addr(), c.cfg.User, c.cfg.Password, c.serviceOptions())
	if err != nil {
		return err
	}
	defer svc.CloseContext(ctx)
	const actionTraceStop, spbTraceID = 23, 1 // isc_action_svc_trace_stop, isc_spb_trc_id
	if err := svc.ServiceStartContext(ctx, firebirdsql.NewXPBWriterFromTag(actionTraceStop).PutInt32(spbTraceID, id).Bytes()); err != nil {
		return err
	}
	reply, _, err := svc.GetStringContext(ctx)
	if err != nil {
		return err
	}
	if !strings.Contains(reply, "stopped") {
		return fmt.Errorf("stop trace session %d: %s", id, strings.TrimSpace(reply))
	}
	return nil
}

// TraceStream is a running trace session.
type TraceStream struct {
	sess *firebirdsql.TraceSession
}

// StartTrace starts a named session with config (Firebird 3+ syntax).
func (c *Client) StartTrace(ctx context.Context, name, config string) (*TraceStream, error) {
	if p := c.Problem(); p != "" {
		return nil, errors.New(p)
	}
	tm, err := firebirdsql.NewTraceManager(c.addr(), c.cfg.User, c.cfg.Password, c.serviceOptions())
	if err != nil {
		return nil, err
	}
	sess, err := tm.StartWithNameContext(ctx, name, config)
	if err != nil {
		return nil, fmt.Errorf("start trace session: %w", err)
	}
	return &TraceStream{sess: sess}, nil
}

// ID is the server's session id.
func (t *TraceStream) ID() int32 { return t.sess.ID() }

// Read sends the session's output to out, one line per string without its
// newline (the service API's isc_info_svc_line), until ctx ends or the
// stream breaks. It does not close out.
func (t *TraceStream) Read(ctx context.Context, out chan<- string) error {
	ch := make(chan string, 256)
	errc := make(chan error, 1)
	go func() { errc <- t.sess.WaitStringsContext(ctx, ch) }()
	for {
		select {
		case s := <-ch:
			select {
			case out <- s:
			case <-ctx.Done():
			}
		case err := <-errc:
			for { // what was read before the end
				select {
				case s := <-ch:
					out <- s
				default:
					if err == nil {
						err = errors.New("trace stream ended")
					}
					return err
				}
			}
		}
	}
}

// Close stops the session on the server and closes its connection.
func (t *TraceStream) Close(ctx context.Context) error { return t.sess.CloseContext(ctx) }
