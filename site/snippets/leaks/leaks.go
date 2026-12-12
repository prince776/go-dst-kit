// Package leaks holds the "Leak detection" guide's samples.
//
//dst:simulated
package leaks

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

func testLeaks(t *testing.T) {
	// #region turn-on
	dsttest.Run(t, dsttest.Options{
		Leaks: true,
		// ... your faults and phases
	}, func(h *dsttest.Harness) {
		// ... your hosts, processes and goroutines
	})
	// #endregion turn-on
}

func testLeaksAtExit(t *testing.T) {
	// #region at-exit
	dsttest.Run(t, dsttest.Options{
		LeaksAtExit: true, // implies Leaks
	}, func(h *dsttest.Harness) {
		// ... your hosts, processes and goroutines
	})
	// #endregion at-exit
}

func testUseAfterClose(t *testing.T) {
	// #region use-after-close
	dsttest.Run(t, dsttest.Options{
		UseAfterClose: true, // reports; never fails a seed
	}, func(h *dsttest.Harness) {
		// ... your hosts, processes and goroutines
	})
	// #endregion use-after-close
}

// #region error-path
// appendEntry forgets to close the file on its error path.
func appendEntry(w *dst.World, entry []byte) error {
	f, err := w.FS().OpenFile("wal.log", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(entry); err != nil {
		return err // the handle is dropped open
	}
	return f.Close()
}

// #endregion error-path

// #region liveness
func waitForever(w *dst.World, wait time.Duration) {
	f, err := w.FS().OpenFile("held.dat", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write([]byte("x")) // f's last use
	w.Sleep(wait)               // from here on nothing reaches f: it is a leak
	runtime.KeepAlive(f)        // a use after the wait keeps it reachable
}

// #endregion liveness
