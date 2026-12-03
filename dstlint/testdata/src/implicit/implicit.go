// Package implicit imports dst and carries no marker: it is simulated
// code all the same.
package implicit

import (
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

func f(w *dst.World) {
	w.Sleep(time.Second)
	time.Sleep(time.Second) // want `time.Sleep escapes the World`
}
