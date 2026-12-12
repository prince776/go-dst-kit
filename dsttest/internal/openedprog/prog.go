// Package openedprog is the "program" side of the tests of dst.Opened
// (dsttest's opened_internal_test.go): production-style code, in a package
// that is not a test file, that uses a store through an interface and
// mishandles it on purpose. The open site of a fake's resource must be a
// line here.
package openedprog

import (
	"context"
	"errors"
	"runtime"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// ErrRead is what the fakes' Read reports.
var ErrRead = errors.New("openedprog: read failed")

// Reader is what the program gets from the store.
type Reader interface {
	Read(p []byte) (int, error)
	Close() error
}

// Store opens readers.
type Store interface {
	Open(ctx context.Context, key string) (Reader, error)
}

// ReadFirst opens key and reads it; the read fails, and with leak set the
// error path forgets to close the reader.
//
//go:noinline
func ReadFirst(ctx context.Context, s Store, key string, leak bool) error {
	r, err := s.Open(ctx, key)
	if err != nil {
		return err
	}
	var buf [1]byte
	if _, err := r.Read(buf[:]); err != nil {
		if !leak {
			r.Close()
		}
		return err
	}
	return r.Close()
}

// Hold opens key, holds the reader across a long sleep (a use after it
// keeps it reachable), and closes it.
//
//go:noinline
func Hold(ctx context.Context, w *dst.World, s Store, key string) error {
	r, err := s.Open(ctx, key)
	if err != nil {
		return err
	}
	w.Sleep(time.Hour)
	err = r.Close()
	runtime.KeepAlive(r)
	return err
}

// Drop opens key and drops it without a read: unreachable at once.
//
//go:noinline
func Drop(ctx context.Context, s Store, key string) error {
	_, err := s.Open(ctx, key)
	return err
}

// ReadAfterClose closes the reader, then reads it.
//
//go:noinline
func ReadAfterClose(ctx context.Context, s Store, key string) error {
	r, err := s.Open(ctx, key)
	if err != nil {
		return err
	}
	r.Close()
	var buf [1]byte
	_, _ = r.Read(buf[:])
	return nil
}

// CloseTwice closes the reader twice.
//
//go:noinline
func CloseTwice(ctx context.Context, s Store, key string) error {
	r, err := s.Open(ctx, key)
	if err != nil {
		return err
	}
	r.Close()
	r.Close()
	return nil
}

// LockThenOpen holds mu across a call into the store: the program's half of
// a lock-order inversion with a fake that calls back (the order mu, then
// whatever lock the fake takes).
//
//go:noinline
func LockThenOpen(ctx context.Context, mu *dst.Mutex, s Store, key string) {
	mu.Lock()
	defer mu.Unlock()
	_, _ = s.Open(ctx, key)
}

// Callback is a program callback a fake invokes (holding its own lock):
// the order fake lock, then mu.
//
//go:noinline
func Callback(mu *dst.Mutex) func() {
	return func() { takeBriefly(mu) }
}

//go:noinline
func takeBriefly(mu *dst.Mutex) {
	mu.Lock()
	mu.Unlock()
}

// LockPair takes a then b, and releases both: one order of the program-only
// twin of the fake-lock inversion.
//
//go:noinline
func LockPair(a, b *dst.Mutex) {
	a.Lock()
	b.Lock()
	b.Unlock()
	a.Unlock()
}

// Lease is a resource a device hands out.
type Lease interface{ Release() error }

// Leaser is a user-written device the program calls directly.
type Leaser interface {
	Acquire(name string) (Lease, error)
}

// TakeLease acquires a lease and, with leak set, drops it unreleased.
//
//go:noinline
func TakeLease(l Leaser, name string, leak bool) error {
	ls, err := l.Acquire(name)
	if err != nil {
		return err
	}
	if leak {
		return nil
	}
	return ls.Release()
}
