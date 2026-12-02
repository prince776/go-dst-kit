// Package debugging holds the debugging guide's samples.
package debugging

import (
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// TestNondeterministic fails by design (SITE_NONDET=1 runs it): a map's
// iteration order decides which goroutine starts first.
func TestNondeterministic(t *testing.T) {
	if os.Getenv("SITE_NONDET") == "" {
		t.Skip("fails by design: SITE_NONDET=1 runs it")
	}
	dsttest.Run(t, dsttest.Options{Seeds: 5}, func(h *dsttest.Harness) {
		h.Host("app", func(w *dst.World) {
			// #region nondet
			peers := map[string]time.Duration{"a": time.Millisecond, "b": 2 * time.Millisecond, "c": 3 * time.Millisecond}
			for name, d := range peers { // the map's order, not the seed's
				w.GoNamed("sync "+name, func() { w.Sleep(d) })
				w.Sleep(d)
			}
			// #endregion nondet
		})
	})
}
