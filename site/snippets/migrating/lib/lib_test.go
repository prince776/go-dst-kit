package lib

import (
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// TestNilWorld shows the nil-World warning (SITE_NILWORLD=1 runs it): a
// Config whose World was never set.
func TestNilWorld(t *testing.T) {
	if os.Getenv("SITE_NILWORLD") == "" { //dst:ok process-state: the test's own switch, read before any simulation
		t.Skip("prints the guide's warning: SITE_NILWORLD=1 runs it")
	}
	dsttest.Run(t, dsttest.Options{Seeds: 50}, func(h *dsttest.Harness) {
		h.Host("app", func(w *dst.World) {
			c := &Config{} // World left unset
			c.world().Sleep(time.Millisecond)
		})
	})
}
