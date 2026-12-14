// Package race holds the "Race detection" guide's samples.
//
//dst:simulated
package race

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

func testRace(t *testing.T) {
	// #region turn-on
	dsttest.Run(t, dsttest.Options{
		Race: true, // takes effect under go test -race
		// ... your faults and phases
	}, func(h *dsttest.Harness) {
		// ... your hosts, processes and goroutines
	})
	// #endregion turn-on
}

// #region racy
// counter counts the requests it served.
type counter struct {
	mu     dst.Mutex // guards served
	served int
}

// serve forgets the lock.
func (c *counter) serve() {
	c.served++
}

func testRacy(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Race: true}, func(h *dsttest.Harness) {
		c := &counter{}
		h.Go(func(w *dst.World) { c.serve() })
		h.Go(func(w *dst.World) { c.serve() })
	})
}

// #endregion racy

// #region fixed
func (c *counter) serveLocked() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.served++
}

// #endregion fixed

func testMonitor(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Race: true}, func(h *dsttest.Harness) {
		c := &counter{}
		h.Go(func(w *dst.World) { c.serveLocked() })
		// #region monitor
		// A goroutine of the test's that watches the program's state.
		h.Go(func(w *dst.World) {
			for range 10 {
				w.Sleep(time.Second)
				if c.served < 0 { // reads served without c.mu: a race
					h.Failf("negative count")
				}
			}
		})
		// #endregion monitor
	})
}

func testMonitorLocked(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Race: true}, func(h *dsttest.Harness) {
		c := &counter{}
		h.Go(func(w *dst.World) { c.serveLocked() })
		// #region monitor-locked
		h.Go(func(w *dst.World) {
			for range 10 {
				w.Sleep(time.Second)
				c.mu.Lock() // the program's lock, as its own readers take it
				n := c.served
				c.mu.Unlock()
				if n < 0 {
					h.Failf("negative count")
				}
			}
		})
		// #endregion monitor-locked
	})
}

// #region callback
// fakeStore is a test's fake of a key-value service.
type fakeStore struct {
	mu   dst.Mutex
	keys []string
}

// Walk calls fn for each key, as the real client's Walk does.
func (f *fakeStore) Walk(ctx context.Context, fn func(key string)) error {
	_, err := dst.Call(dst.FromContext(ctx), ctx, "store.walk", dst.Errors{},
		func(ctx context.Context) (struct{}, error) {
			f.mu.Lock()
			keys := slices.Clone(f.keys)
			f.mu.Unlock()
			for _, k := range keys {
				dst.Callback(ctx, func() { fn(k) }) // fn is the program's code
			}
			return struct{}{}, nil
		})
	return err
}

// #endregion callback
