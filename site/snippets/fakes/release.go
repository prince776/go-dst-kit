package fakes

import (
	"bufio"

	"github.com/prince776/go-dst-kit/dsttest"
)

// memStore is an in-memory object store: a test's fake.
type memStore struct{ objects map[string][]byte }

func releaseSetup(h *dsttest.Harness) {
	// #region release
	store := &memStore{objects: map[string][]byte{}}
	// The run is over: a goroutine left parked may still hold store.
	h.OnRelease(func() { store.objects = nil })
	// #endregion release
}

var _ = releaseSetup

// transport is a system's connection pool, each connection with large
// buffers.
type transport struct{ pool map[string][]*bufio.Writer }

func poolSetup(h *dsttest.Harness, t *transport) {
	// #region pool
	// Drop the pool's connections, and their buffers, when the run ends;
	// close nothing: no simulated code runs again.
	h.OnRelease(func() { t.pool = nil })
	// #endregion pool
}

var _ = poolSetup
