// Package concepts holds the mental model page's samples, and the small
// stand-ins they call.
//
//dst:simulated
package concepts

import (
	"context"
	"errors"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dst/dstbugs"
)

// DB stands in for the program under test.
type DB struct {
	w *dst.World
	f dst.File
}

// Open recovers from whatever the host's disk kept.
func Open(w *dst.World) *DB { return &DB{w: w} }

// Serve serves until the process ends.
func (db *DB) Serve() { db.w.Sleep(1 << 62) }

// Compact is a sidecar's work.
func Compact(w *dst.World) { w.Sleep(1 << 62) }

// Signer is a named device's interface: an HSM.
type Signer interface {
	Sign(data []byte) ([]byte, error)
}

// FakeHSM is the test's fake of it.
type FakeHSM struct{}

func (FakeHSM) Sign(data []byte) ([]byte, error) { return data, nil }

// Bank is the program's client for a bank's API: the real client in
// production, the test's fake in a test.
type Bank interface {
	Transfer(order string) error
}

var ErrUnavailable = errors.New("bank unavailable")

// sign shows a named device in use.
func sign(w *dst.World, msg []byte) ([]byte, error) {
	// #region device-use
	hsm := dst.Device[Signer](w, "hsm") // the fake in a test, the real client in production
	sig, err := hsm.Sign(msg)
	// #endregion device-use
	return sig, err
}

// pay shows a call to a service.
func pay(ctx context.Context, w *dst.World, bank Bank, order string) error {
	// #region call
	_, err := dst.Call(w, ctx, "bank.transfer", // the fault point's name: service "bank", operation "transfer"
		dst.Errors{Before: func() error { return ErrUnavailable }},           // the error a refused call returns
		func() (struct{}, error) { return struct{}{}, bank.Transfer(order) }) // the call itself
	// #endregion call
	return err
}

// ack shows a planted bug.
func (db *DB) ack(reply func()) error {
	// #region plant
	if dstbugs.Bug("ack-before-fsync") {
		reply() // the bug: acknowledged before it is durable
	}
	if err := db.f.Sync(); err != nil {
		return err
	}
	// #endregion plant
	reply()
	return nil
}

var _ = sign
