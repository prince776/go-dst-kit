// Package fakes holds the "Faking the services you call" guide's samples.
//
//dst:simulated
package fakes

import (
	"context"
	"errors"

	"github.com/prince776/go-dst-kit/dst"
)

// Store is the client interface of an object store.
type Store interface {
	Put(ctx context.Context, key string, data []byte, ifMatch string) (string, error)
}

type faulty struct {
	w *dst.World
	s Store
}

var (
	ErrUnavailable = errors.New("objstore: unavailable")
	ErrTimeout     = errors.New("objstore: timeout")
)

func unavailable() error { return ErrUnavailable }
func timedOut() error    { return ErrTimeout }

// #region wrapper
// Faulty wraps any Store with fault points.
func Faulty(w *dst.World, s Store) Store { return faulty{w, s} }

var (
	readErrs  = dst.Errors{Before: unavailable, After: unavailable} // a lost read reply changes nothing
	writeErrs = dst.Errors{Before: unavailable, After: timedOut}    // a lost write reply is ambiguous
)

func (f faulty) Put(ctx context.Context, key string, data []byte, ifMatch string) (string, error) {
	return dst.Call(f.w, ctx, "objstore.put", writeErrs, func() (string, error) {
		return f.s.Put(ctx, key, data, ifMatch)
	})
}

// #endregion wrapper

var _ = readErrs

func flushSize(w *dst.World) int {
	// #region buggify
	batch := 64
	if dst.Buggify(w, "tiny-batch") {
		batch = 1
	}
	// #endregion buggify
	return batch
}

var _ = flushSize
