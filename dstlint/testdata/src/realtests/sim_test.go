package realtests

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/realworld"
)

// A simulation test: checked, though it uses the real World too.
func TestSim(t *testing.T) {
	var n int32
	atomic.AddInt32(&n, 1) // want `sync/atomic.AddInt32`
	time.Sleep(0)          // want `time.Sleep escapes the World`
	_ = realworld.New(realworld.Options{})
	dsttest.Run(t, dsttest.Options{}, func(h *dsttest.Harness) {})
}
