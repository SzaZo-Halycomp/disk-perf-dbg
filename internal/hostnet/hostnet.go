// Package hostnet looks into another process's network namespace (the
// Firebird container's): where its namespace file is, and which host
// interface is the other end of its veth. It needs the host's pid namespace
// (pid: host) and CAP_SYS_ADMIN to open a netlink socket in that namespace.
package hostnet

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

// NSPath is the network namespace file of pid: under /proc when it is the
// host's (pid: host), else under the host proc mount (proc, e.g. /host/proc).
func NSPath(proc string, pid int) string {
	p := filepath.Join("/proc", strconv.Itoa(pid), "ns", "net")
	if _, err := os.Stat(p); err != nil && proc != "" {
		return filepath.Join(proc, strconv.Itoa(pid), "ns", "net")
	}
	return p
}

// Handle opens a netlink handle in the namespace at nsPath for the given
// netlink families.
func Handle(nsPath string, families ...int) (*netlink.Handle, error) {
	ns, err := netns.GetFromPath(nsPath)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", nsPath, err)
	}
	defer ns.Close()
	h, err := netlink.NewHandleAt(ns, families...)
	if err != nil {
		return nil, fmt.Errorf("netlink in %s: %w", nsPath, err)
	}
	return h, nil
}

// VethPeer returns the host-side interface of the namespace's one veth
// (Docker's container end is eth0, its peer is vethXXXX on the host). Every
// packet to or from the container crosses it once, also traffic from other
// containers on the same bridge, which a capture on the bridge itself does
// not see.
func VethPeer(nsPath string) (string, error) {
	h, err := Handle(nsPath, unix.NETLINK_ROUTE)
	if err != nil {
		return "", err
	}
	defer h.Close()
	links, err := h.LinkList()
	if err != nil {
		return "", fmt.Errorf("links in %s: %w", nsPath, err)
	}
	var peers []int
	for _, l := range links {
		if l.Type() == "veth" && l.Attrs().ParentIndex > 0 {
			peers = append(peers, l.Attrs().ParentIndex)
		}
	}
	if len(peers) != 1 {
		return "", fmt.Errorf("%d veth interfaces in the namespace, want 1", len(peers))
	}
	ifi, err := net.InterfaceByIndex(peers[0])
	if err != nil {
		return "", fmt.Errorf("host side of the veth (index %d): %w (is fbmon on the host network?)", peers[0], err)
	}
	return ifi.Name, nil
}
