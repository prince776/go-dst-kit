// Wiring for the real World only: out of scope.
//
//dst:real
package realworldreal

import (
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/realworld"
)

func world(w *dst.World) *dst.World {
	if w == nil {
		w = realworld.Default()
	}
	return w
}

var _ = world
