package realworlduse

import (
	"testing"

	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/realworld"
)

// A test picks its World on purpose: a simulation test running the code
// on the real World too isn't reported.
func TestBoth(t *testing.T) {
	_ = (&Config{World: realworld.Default()}).world()
	dsttest.Run(t, dsttest.Options{}, func(h *dsttest.Harness) {})
}
