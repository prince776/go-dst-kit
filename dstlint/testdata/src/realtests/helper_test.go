package realtests

import (
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// A helper simulations may call: it imports dst, not realworld, so it is
// checked.
func nap(w *dst.World) { _ = w; time.Sleep(0) } // want `time.Sleep escapes the World`
