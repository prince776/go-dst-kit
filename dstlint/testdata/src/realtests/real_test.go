package realtests

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/realworld"
)

// A test on the real World: not checked.
func TestReal(t *testing.T) {
	var n int32
	atomic.AddInt32(&n, 1)
	time.Sleep(0)
	Wait(realworld.New(realworld.Options{}))
}
