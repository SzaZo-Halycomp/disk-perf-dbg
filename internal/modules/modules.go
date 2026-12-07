// Package modules lists every data-source module compiled into fbmon. Each
// module lives in its own subpackage (internal/modules/<name>).
package modules

import (
	"fbmon/internal/core"
	"fbmon/internal/modules/demo"
	"fbmon/internal/modules/disks"
	"fbmon/internal/modules/fsyncprobe"
	"fbmon/internal/modules/host"
)

// All returns a fresh instance of every module, set up from cfg.
func All(cfg *core.Config) []core.Module {
	return []core.Module{
		host.New(cfg),
		disks.New(cfg),
		fsyncprobe.New(cfg),
		demo.New(),
	}
}
