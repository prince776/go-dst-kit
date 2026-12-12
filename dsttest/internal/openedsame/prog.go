// Package openedsame is the in-package layout of dst.Opened's open-site
// rule: the program (this file) and the fake with its wrapper (fake_test.go)
// are one package, as in an ordinary internal test.
package openedsame

import (
	"context"
	"errors"
)

// Reader is what the program gets from the store.
type Reader interface {
	Read(p []byte) (int, error)
	Close() error
}

// Store opens readers.
type Store interface {
	Open(ctx context.Context, key string) (Reader, error)
}

var errRead = errors.New("openedsame: read failed")

// ReadFirst opens key, reads it, and forgets to close it on the error path.
//
//go:noinline
func ReadFirst(ctx context.Context, s Store, key string) error {
	r, err := s.Open(ctx, key)
	if err != nil {
		return err
	}
	var buf [1]byte
	if _, err := r.Read(buf[:]); err != nil {
		return err // the reader is dropped open
	}
	return r.Close()
}
