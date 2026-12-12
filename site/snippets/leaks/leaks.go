// Package leaks holds the "Leak detection" guide's samples.
//
//dst:simulated
package leaks

import (
	"context"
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

// #region fake-resource
// blobReader is a reader a fake hands out. It lives in test code: the
// program never sees dst.Opened.
type blobReader struct {
	track dst.Tracker // the zero Tracker does nothing
	data  []byte
}

type blobFake struct{}

// Open registers the reader it hands out: the kind, the key the caller
// asked for, and the pointer the program will hold.
func (blobFake) Open(ctx context.Context, key string) (*blobReader, error) {
	r := &blobReader{data: []byte("...")}
	r.track = dst.Opened(dst.FromContext(ctx), "blob reader", key, r)
	return r, nil
}

func (r *blobReader) Read(p []byte) (int, error) {
	r.track.Use("Read") // optional: reports a Read after Close
	return copy(p, r.data), nil
}

func (r *blobReader) Close() error {
	r.track.Close()
	return nil
}

// #endregion fake-resource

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
