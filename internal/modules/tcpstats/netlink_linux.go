package tcpstats

import (
	"errors"
	"fmt"
	"net/netip"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"fbmon/internal/hostnet"
)

// readNetlink lists the TCP connections on ports inside the network
// namespace at nsPath (/proc/<pid>/ns/net) with SOCK_DIAG and TCP_INFO.
// Opening a netlink socket in another namespace needs CAP_SYS_ADMIN, and
// the path is only visible with the host's pid namespace.
func readNetlink(nsPath string, ports map[uint16]bool) ([]Conn, error) {
	h, err := hostnet.Handle(nsPath, unix.NETLINK_INET_DIAG)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	var out []Conn
	for _, fam := range []uint8{unix.AF_INET, unix.AF_INET6} {
		res, err := h.SocketDiagTCPInfo(fam)
		if err != nil && !errors.Is(err, netlink.ErrDumpInterrupted) {
			return nil, fmt.Errorf("sock_diag: %w", err)
		}
		for _, r := range res {
			s := r.InetDiagMsg
			if s == nil || !ports[s.ID.SourcePort] || s.State == stateListen {
				continue
			}
			client, ok := netip.AddrFromSlice(s.ID.Destination)
			if !ok {
				continue
			}
			c := Conn{Client: client.Unmap(), ClientPort: s.ID.DestinationPort, ServerPort: s.ID.SourcePort,
				State: stateName(s.State), SendQ: s.WQueue, RecvQ: s.RQueue,
				Cookie: uint64(s.ID.Cookie[0]) | uint64(s.ID.Cookie[1])<<32}
			if ti := r.TCPInfo; ti != nil {
				c.HasInfo = true
				c.RttMs = float64(ti.Rtt) / 1000
				c.RttvarMs = float64(ti.Rttvar) / 1000
				c.Retrans = ti.Total_retrans
				c.Unacked = ti.Unacked
			}
			out = append(out, c)
		}
	}
	return out, nil
}
