// Package lockdep holds the "Lock-order detection" guide's samples.
//
//dst:simulated
package lockdep

import (
	"testing"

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
			"mypkg.(*Stream).Read <-> mypkg.(*Stream).sendFlags",
		},
	}, func(h *dsttest.Harness) {
		// ... your hosts, processes and goroutines
	})
	// #endregion excuse
}
