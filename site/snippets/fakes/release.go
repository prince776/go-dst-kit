package fakes

import "github.com/prince776/go-dst-kit/dsttest"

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
