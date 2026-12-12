// Package openedfake is a user-style fake store in a package that is not a
// test file (layout B of dst.Opened's open-site rule): it registers each
// reader it hands out with dst.Opened.
package openedfake

import (
	"context"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest/internal/openedprog"
)

// Reader is a blob reader that tracks itself.
type Reader struct{ track dst.Tracker }

func (r *Reader) Read(p []byte) (int, error) {
	r.track.Use("Read")
	return 0, openedprog.ErrRead
}

func (r *Reader) Close() error {
	r.track.Close()
	return nil
}

// Fake opens readers after Latency, on the machine its context belongs to.
type Fake struct {
	Latency time.Duration
	Opens   int
}

// Open hands out a reader.
func (f *Fake) Open(ctx context.Context, key string) (*Reader, error) {
	w := dst.FromContext(ctx)
	if f.Latency > 0 {
		w.Sleep(f.Latency)
	}
	f.Opens++
	r := &Reader{}
	r.track = dst.Opened(w, "blob reader", key, r)
	return r, nil
}
