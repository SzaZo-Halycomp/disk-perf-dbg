package netlatency

import (
	"fmt"

	"golang.org/x/net/bpf"
)

// Snap is how much of each packet the kernel filter keeps: Ethernet, the
// largest IPv4 header and the largest TCP header. No payload leaves the
// kernel beyond what fits after short headers, and fbmon never reads it.
const Snap = 14 + 60 + 60

// FilterProgram returns a classic BPF program for Ethernet frames that keeps
// the first Snap bytes of IPv4/IPv6 TCP segments to or from one of ports
// and drops everything else in the kernel.
func FilterProgram(ports []uint16) ([]bpf.RawInstruction, error) {
	if len(ports) == 0 {
		return nil, fmt.Errorf("no ports")
	}
	a := &asm{}
	a.op(bpf.LoadAbsolute{Off: 12, Size: 2}) // ethertype
	a.jeq(0x0800, "ipv4", "")
	a.jeq(0x86dd, "ipv6", "reject")

	a.label("ipv4")
	a.op(bpf.LoadAbsolute{Off: 23, Size: 1}) // protocol
	a.jeq(6, "", "reject")
	a.op(bpf.LoadAbsolute{Off: 20, Size: 2}) // flags + fragment offset
	a.jset(0x1fff, "reject", "")
	a.op(bpf.LoadMemShift{Off: 14}) // X = IPv4 header length
	a.op(bpf.LoadIndirect{Off: 14, Size: 2})
	a.ports(ports, "accept")
	a.op(bpf.LoadIndirect{Off: 16, Size: 2})
	a.ports(ports, "accept")
	a.jump("reject")

	a.label("ipv6")
	a.op(bpf.LoadAbsolute{Off: 20, Size: 1}) // next header
	a.jeq(6, "", "reject")
	a.op(bpf.LoadAbsolute{Off: 54, Size: 2})
	a.ports(ports, "accept")
	a.op(bpf.LoadAbsolute{Off: 56, Size: 2})
	a.ports(ports, "accept")
	a.jump("reject")

	a.label("accept")
	a.op(bpf.RetConstant{Val: Snap})
	a.label("reject")
	a.op(bpf.RetConstant{Val: 0})
	return a.assemble()
}

// asm is a tiny assembler with named jump targets ("" = next instruction).
type asm struct {
	ins    []bpf.Instruction
	labels map[string]int
	fix    []fixup
}

type fixup struct {
	at            int
	skipTrue      string
	skipFalse     string
	unconditional bool
}

func (a *asm) op(i bpf.Instruction) { a.ins = append(a.ins, i) }

func (a *asm) label(name string) {
	if a.labels == nil {
		a.labels = map[string]int{}
	}
	a.labels[name] = len(a.ins)
}

func (a *asm) jeq(v uint32, t, f string) {
	a.fix = append(a.fix, fixup{at: len(a.ins), skipTrue: t, skipFalse: f})
	a.op(bpf.JumpIf{Cond: bpf.JumpEqual, Val: v})
}

func (a *asm) jset(v uint32, t, f string) {
	a.fix = append(a.fix, fixup{at: len(a.ins), skipTrue: t, skipFalse: f})
	a.op(bpf.JumpIf{Cond: bpf.JumpBitsSet, Val: v})
}

func (a *asm) jump(to string) {
	a.fix = append(a.fix, fixup{at: len(a.ins), skipTrue: to, unconditional: true})
	a.op(bpf.Jump{})
}

// ports jumps to target when A is one of ports, else falls through.
func (a *asm) ports(ports []uint16, target string) {
	for _, p := range ports {
		a.jeq(uint32(p), target, "")
	}
}

func (a *asm) assemble() ([]bpf.RawInstruction, error) {
	skip := func(from int, name string) (uint8, error) {
		if name == "" {
			return 0, nil
		}
		to, ok := a.labels[name]
		if !ok {
			return 0, fmt.Errorf("bpf: no label %q", name)
		}
		d := to - from - 1
		if d < 0 || d > 255 {
			return 0, fmt.Errorf("bpf: jump to %q out of range", name)
		}
		return uint8(d), nil
	}
	for _, f := range a.fix {
		t, err := skip(f.at, f.skipTrue)
		if err != nil {
			return nil, err
		}
		if f.unconditional {
			a.ins[f.at] = bpf.Jump{Skip: uint32(t)}
			continue
		}
		fl, err := skip(f.at, f.skipFalse)
		if err != nil {
			return nil, err
		}
		j := a.ins[f.at].(bpf.JumpIf)
		j.SkipTrue, j.SkipFalse = t, fl
		a.ins[f.at] = j
	}
	return bpf.Assemble(a.ins)
}
