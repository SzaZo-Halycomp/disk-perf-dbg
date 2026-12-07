package netlatency

import (
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/gopacket/gopacket/afpacket"
)

// capture is an AF_PACKET ring on one interface with the kernel filter.
type capture struct {
	tp *afpacket.TPacket
}

// openCapture opens iface (Ethernet framing) for the server ports.
func openCapture(iface string, ports []uint16) (*capture, error) {
	ifi, err := net.InterfaceByName(iface)
	if err != nil {
		return nil, fmt.Errorf("interface %s: %w", iface, err)
	}
	if len(ifi.HardwareAddr) != 6 && ifi.Flags&net.FlagLoopback == 0 {
		return nil, fmt.Errorf("interface %s is not Ethernet", iface)
	}
	filter, err := FilterProgram(ports)
	if err != nil {
		return nil, err
	}
	tp, err := afpacket.NewTPacket(
		afpacket.OptInterface(iface),
		afpacket.OptFrameSize(1<<11), // filtered packets are at most Snap bytes
		afpacket.OptBlockSize(1<<20),
		afpacket.OptNumBlocks(8),
		afpacket.OptPollTimeout(200*time.Millisecond),
		afpacket.TPacketVersion3,
	)
	if err != nil {
		return nil, fmt.Errorf("AF_PACKET on %s (needs CAP_NET_RAW and host network): %w", iface, err)
	}
	if err := tp.SetBPF(filter); err != nil {
		tp.Close()
		return nil, fmt.Errorf("attach filter: %w", err)
	}
	return &capture{tp: tp}, nil
}

// read returns the next packet's bytes (valid until the next call) and
// its kernel timestamp. A poll timeout returns errTimeout.
func (c *capture) read() ([]byte, time.Time, error) {
	data, ci, err := c.tp.ZeroCopyReadPacketData()
	if err != nil {
		if errors.Is(err, afpacket.ErrTimeout) || errors.Is(err, afpacket.ErrPoll) {
			return nil, time.Time{}, errTimeout
		}
		return nil, time.Time{}, err
	}
	return data, ci.Timestamp, nil
}

// drops is how many packets the kernel dropped because the ring was full.
func (c *capture) drops() uint64 {
	_, v3, err := c.tp.SocketStats()
	if err != nil {
		return 0
	}
	return uint64(v3.Drops())
}

func (c *capture) close() { c.tp.Close() }

var errTimeout = errors.New("poll timeout")
