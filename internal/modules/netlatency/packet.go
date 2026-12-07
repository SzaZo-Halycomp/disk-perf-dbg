package netlatency

import (
	"encoding/binary"
	"net/netip"
	"time"
)

// TCP flags.
const (
	flagFIN = 0x01
	flagSYN = 0x02
	flagRST = 0x04
	flagACK = 0x10
)

// Packet is the header information of one captured TCP segment. The payload
// itself is never captured (the kernel filter cuts each packet after its
// headers); Payload is its length, from the IP header.
type Packet struct {
	TS               time.Time
	Src, Dst         netip.Addr
	SrcPort, DstPort uint16
	Seq, Ack         uint32
	Flags            uint8
	Payload          int
}

// ParseEthernet reads an Ethernet frame with an IPv4 or IPv6 TCP segment.
// The frame may be cut after the TCP header. ok is false for anything else.
func ParseEthernet(b []byte, ts time.Time) (p Packet, ok bool) {
	if len(b) < 14 {
		return p, false
	}
	etype := binary.BigEndian.Uint16(b[12:14])
	off := 14
	if etype == 0x8100 { // one VLAN tag
		if len(b) < 18 {
			return p, false
		}
		etype = binary.BigEndian.Uint16(b[16:18])
		off = 18
	}
	return parseIP(b[off:], etype, ts)
}

func parseIP(b []byte, etype uint16, ts time.Time) (p Packet, ok bool) {
	p.TS = ts
	var tcp []byte
	var ipPayload int
	switch etype {
	case 0x0800:
		if len(b) < 20 || b[0]>>4 != 4 || b[9] != 6 {
			return p, false
		}
		ihl := int(b[0]&0x0f) * 4
		total := int(binary.BigEndian.Uint16(b[2:4]))
		if ihl < 20 || len(b) < ihl || total < ihl {
			return p, false
		}
		if binary.BigEndian.Uint16(b[6:8])&0x1fff != 0 {
			return p, false // a later fragment: no TCP header
		}
		p.Src = netip.AddrFrom4([4]byte(b[12:16]))
		p.Dst = netip.AddrFrom4([4]byte(b[16:20]))
		tcp, ipPayload = b[ihl:], total-ihl
	case 0x86dd:
		if len(b) < 40 || b[0]>>4 != 6 || b[6] != 6 { // no extension headers
			return p, false
		}
		p.Src = netip.AddrFrom16([16]byte(b[8:24])).Unmap()
		p.Dst = netip.AddrFrom16([16]byte(b[24:40])).Unmap()
		tcp, ipPayload = b[40:], int(binary.BigEndian.Uint16(b[4:6]))
	default:
		return p, false
	}
	if len(tcp) < 20 {
		return p, false
	}
	dataOff := int(tcp[12]>>4) * 4
	if dataOff < 20 || ipPayload < dataOff {
		return p, false
	}
	p.SrcPort = binary.BigEndian.Uint16(tcp[0:2])
	p.DstPort = binary.BigEndian.Uint16(tcp[2:4])
	p.Seq = binary.BigEndian.Uint32(tcp[4:8])
	p.Ack = binary.BigEndian.Uint32(tcp[8:12])
	p.Flags = tcp[13]
	p.Payload = ipPayload - dataOff
	return p, true
}
