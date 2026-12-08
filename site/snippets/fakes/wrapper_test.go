package fakes

import (
	"context"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

func unavailable() error { return ErrUnavailable }
func timedOut() error    { return ErrTimeout }

// #region wrapper

// faulty wraps any Store with fault points. It is test code: the program
// is given a Store and never sees it.
type faulty struct{ s Store }

var (
	readErrs  = dst.Errors{Before: unavailable, After: unavailable} // a lost read reply changes nothing
	writeErrs = dst.Errors{Before: unavailable, After: timedOut}    // a lost write reply is ambiguous
)

func (f faulty) Put(ctx context.Context, key string, data []byte, ifMatch string) (string, error) {
	return dst.Call(dst.FromContext(ctx), ctx, "objstore.put", writeErrs, func(ctx context.Context) (string, error) {
		return f.s.Put(ctx, key, data, ifMatch)
	})
}

// #endregion wrapper

// #region service

// In the test's setup, the endpoint the objstore.* calls cross; its
// process does nothing but stay up. The fake, created outside the host,
// outlives an outage.
func serviceHost(h *dsttest.Harness) {
	h.Service("objstore", func(w *dst.World) { w.Sleep(time.Hour) })
}

// #endregion service

var _ = readErrs
var _ = serviceHost
