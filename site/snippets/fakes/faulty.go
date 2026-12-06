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

var (
	ErrUnavailable = errors.New("objstore: unavailable")
	ErrTimeout     = errors.New("objstore: timeout")
)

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
