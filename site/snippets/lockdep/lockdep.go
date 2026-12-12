// Package lockdep holds the "Lock-order detection" guide's samples.
//
//dst:simulated
package lockdep

import (
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

func testLockdep(t *testing.T) {
	// #region turn-on
	dsttest.Run(t, dsttest.Options{
		Lockdep: true,
		// ... your faults and phases
	}, func(h *dsttest.Harness) {
		// ... your hosts, processes and goroutines
	})
	// #endregion turn-on
}

func testLockdepExcuse(t *testing.T) {
	// #region excuse
	dsttest.Run(t, dsttest.Options{
		Lockdep: true,
		LockdepExcuse: []string{
			// Read takes state -> recv; sendWindowUpdate holds recv and
			// calls sendFlags, which takes state. The entry names both
			// ends of both orders.
			"mypkg.(*Stream).Read <-> mypkg.(*Stream).sendWindowUpdate <-> mypkg.(*Stream).sendFlags",
		},
	}, func(h *dsttest.Harness) {
		// ... your hosts, processes and goroutines
	})
	// #endregion excuse
}

// #region inversion
// cache takes its two locks in opposite orders on two paths.
type cache struct {
	items dst.Mutex // guards entries
	ttl   dst.Mutex // guards expiry times
}

func (c *cache) put(key string) {
	c.items.Lock()
	defer c.items.Unlock()
	c.ttl.Lock() // items, then ttl
	defer c.ttl.Unlock()
	_ = key
}

func (c *cache) expire() {
	c.ttl.Lock()
	defer c.ttl.Unlock()
	c.items.Lock() // ttl, then items: the opposite order
	defer c.items.Unlock()
}

func testInversion(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Lockdep: true}, func(h *dsttest.Harness) {
		c := &cache{}
		h.Go(func(w *dst.World) { c.put("a") })
		h.Go(func(w *dst.World) {
			w.Sleep(time.Second) // the two paths never overlap in this run
			c.expire()
		})
	})
}

// #endregion inversion
