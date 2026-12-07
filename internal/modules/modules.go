// Package modules lists every data-source module compiled into fbmon. Each
// module lives in its own subpackage (internal/modules/<name>) and is added
// to All as it is built (M1 onward).
package modules

import (
	"fbmon/internal/core"
	"fbmon/internal/modules/demo"
)

// All returns a fresh instance of every module.
func All() []core.Module {
	return []core.Module{
		demo.New(),
	}
}
