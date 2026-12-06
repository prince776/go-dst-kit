package fakes

import (
	"context"

	"github.com/prince776/go-dst-kit/dst"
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
	return dst.Call(dst.FromContext(ctx), ctx, "objstore.put", writeErrs, func() (string, error) {
		return f.s.Put(ctx, key, data, ifMatch)
	})
}

// #endregion wrapper

var _ = readErrs
