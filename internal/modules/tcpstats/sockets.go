package tcpstats

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// Conn is one TCP connection on a server port, seen from the server.
type Conn struct {
	Client     netip.Addr
	ClientPort uint16
	ServerPort uint16
	State      string
	// From TCP_INFO (netlink only; HasInfo false in the /proc fallback).
	HasInfo  bool
	RttMs    float64
	RttvarMs float64
	Retrans  uint32 // retransmitted segments over the connection's life
	Unacked  uint32 // segments sent and not acknowledged yet
	SendQ    uint32 // bytes not yet acknowledged by the client (/proc: tx_queue)
	RecvQ    uint32 // bytes received and not yet read by Firebird
	Cookie   uint64 // netlink socket cookie; 0 in the fallback
}

// Key identifies a connection between samples.
func (c Conn) Key() string {
	return c.Client.String() + "|" + strconv.Itoa(int(c.ClientPort)) + "|" + strconv.Itoa(int(c.ServerPort))
}

var tcpStates = [...]string{1: "ESTABLISHED", 2: "SYN_SENT", 3: "SYN_RECV", 4: "FIN_WAIT1", 5: "FIN_WAIT2",
	6: "TIME_WAIT", 7: "CLOSE", 8: "CLOSE_WAIT", 9: "LAST_ACK", 10: "LISTEN", 11: "CLOSING"}

const stateListen = 10

func stateName(s uint8) string {
	if int(s) < len(tcpStates) && tcpStates[s] != "" {
		return tcpStates[s]
	}
	return "STATE_" + strconv.Itoa(int(s))
}

// ParseProcNetTCP reads /proc/<pid>/net/tcp or tcp6 and returns the
// non-listening sockets whose local port is one of ports.
func ParseProcNetTCP(text string, ports map[uint16]bool) ([]Conn, error) {
	var out []Conn
	sc := bufio.NewScanner(strings.NewReader(text))
	first := true
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if first {
			first = false
			if len(f) > 0 && f[0] == "sl" {
				continue
			}
		}
		if len(f) < 5 {
			continue
		}
		_, lport, err := procAddr(f[1])
		if err != nil {
			return nil, err
		}
		if !ports[lport] {
			continue
		}
		raddr, rport, err := procAddr(f[2])
		if err != nil {
			return nil, err
		}
		st, err := strconv.ParseUint(f[3], 16, 8)
		if err != nil {
			return nil, fmt.Errorf("state %q: %w", f[3], err)
		}
		if st == stateListen {
			continue
		}
		tx, rx, ok := strings.Cut(f[4], ":")
		if !ok {
			return nil, fmt.Errorf("queues %q", f[4])
		}
		txq, err1 := strconv.ParseUint(tx, 16, 32)
		rxq, err2 := strconv.ParseUint(rx, 16, 32)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("queues %q", f[4])
		}
		out = append(out, Conn{Client: raddr, ClientPort: rport, ServerPort: lport, State: stateName(uint8(st)),
			SendQ: uint32(txq), RecvQ: uint32(rxq)})
	}
	return out, sc.Err()
}

// procAddr decodes "0100007F:0BEA" (IPv4) or the 32-hex-digit IPv6 form.
// The address is in host byte order per 32-bit word (little-endian on x86
// and arm64, the only platforms fbmon is built for).
func procAddr(s string) (netip.Addr, uint16, error) {
	h, p, ok := strings.Cut(s, ":")
	if !ok {
		return netip.Addr{}, 0, fmt.Errorf("address %q", s)
	}
	port, err := strconv.ParseUint(p, 16, 16)
	if err != nil {
		return netip.Addr{}, 0, fmt.Errorf("port %q", s)
	}
	b, err := hex.DecodeString(h)
	if err != nil || (len(b) != 4 && len(b) != 16) {
		return netip.Addr{}, 0, fmt.Errorf("address %q", s)
	}
	for i := 0; i < len(b); i += 4 { // each word is little-endian
		binary.BigEndian.PutUint32(b[i:], binary.LittleEndian.Uint32(b[i:]))
	}
	if len(b) == 4 {
		return netip.AddrFrom4([4]byte(b)), uint16(port), nil
	}
	return netip.AddrFrom16([16]byte(b)).Unmap(), uint16(port), nil
}
