// Package modules lists every data-source module compiled into fbmon. Each
// module lives in its own subpackage (internal/modules/<name>).
package modules

import (
	"fbmon/internal/core"
	"fbmon/internal/docker"
	"fbmon/internal/firebird"
	"fbmon/internal/modules/cgroup"
	"fbmon/internal/modules/demo"
	"fbmon/internal/modules/disks"
	"fbmon/internal/modules/fbheader"
	"fbmon/internal/modules/fblocks"
	"fbmon/internal/modules/fblog"
	"fbmon/internal/modules/fbmon"
	"fbmon/internal/modules/fbprobe"
	"fbmon/internal/modules/fbtrace"
	"fbmon/internal/modules/fsyncprobe"
	"fbmon/internal/modules/host"
	"fbmon/internal/modules/netlatency"
	"fbmon/internal/modules/netpath"
	"fbmon/internal/modules/ping"
	"fbmon/internal/modules/smart"
	"fbmon/internal/modules/tcpstats"
	"fbmon/internal/modules/truenasjobs"
	"fbmon/internal/modules/zfs"
)

// All returns a fresh instance of every module, set up from cfg. fb is the
// shared Firebird client (nil when Firebird is not configured), dk the
// Docker client (nil without docker.socket).
func All(cfg *core.Config, fb *firebird.Client, dk *docker.Client) []core.Module {
	return []core.Module{
		host.New(cfg),
		disks.New(cfg),
		cgroup.New(cfg, dk),
		fsyncprobe.New(cfg),
		zfs.New(cfg),
		smart.New(cfg),
		truenasjobs.New(cfg),
		netlatency.New(cfg, dk),
		tcpstats.New(cfg, dk),
		ping.New(cfg),
		netpath.New(cfg),
		fbheader.New(fb),
		fbmon.New(cfg, fb),
		fbprobe.New(cfg, fb),
		fbtrace.New(cfg, fb),
		fblocks.New(cfg, dk),
		fblog.New(cfg, dk),
		demo.New(),
	}
}
