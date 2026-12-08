// Package payments pays orders through a bank: a service the system
// calls but doesn't run. It takes the bank's client as a parameter and
// has no fault code of its own. In a test the client is a fake with a
// fault wrapper (bank_test.go), on a service host (dsttest's
// Harness.Service), so each call crosses the network to it and back, and
// a partition can lose a request or its reply. Ordinary Go written
// against a dst.World.
//
// A transfer isn't idempotent: done twice, it moves the money twice. The
// bank deduplicates by an idempotency key. Bugs plants the classic
// mistake of retrying a timed-out transfer without one; the test shows
// a cut catches it (the reply lost after the transfer happened) and so
// does a slow call (the caller gives up while the transfer runs, and
// the first lands after it left), but that an outage alone can't, since
// it refuses calls before anything happens. It also plants trusting
// "unavailable" to mean nothing happened: the bank can stop partway, after
// paying (the fake's transfer takes dst.Steps), and a retry under a new key then
// pays again; only fault points' stops catch it.
//
// Verified:
//   - [paid-once] Every order is paid exactly once by the end of the
//     recovery phase, under partitions, one-way cuts and outages of the
//     bank.
//
// Depends on: dst
//
//dst:simulated
package payments

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Bank is the client of the bank's API: the real client in production,
// the test's fake (bank_test.go) in a test.
type Bank interface {
	// Transfer pays order once per key ("" never deduplicates).
	Transfer(ctx context.Context, order, key string) error
}

// ErrUnavailable is the bank refusing a request (an outage).
var ErrUnavailable = errors.New("bank unavailable")

// Bugs are planted mistakes.
type Bugs struct {
	// RetryWithoutKey retries a failed transfer with no idempotency key.
	RetryWithoutKey bool
	// NewKeyOnUnavailable retries a transfer the bank refused
	// (ErrUnavailable) under a new key, as a payment that never started:
	// wrong when the bank stopped partway, having paid.
	NewKeyOnUnavailable bool
}

// Payer pays orders through the bank.
type Payer struct {
	w    *dst.World
	bank Bank
	bugs Bugs
}

// NewPayer returns a payer using bank.
func NewPayer(w *dst.World, bank Bank, bugs Bugs) *Payer {
	return &Payer{w: w, bank: bank, bugs: bugs}
}

// Pay pays order, retrying until the bank confirms it.
func (p *Payer) Pay(order string) {
	key := "pay-" + order // the same key for every attempt: the bank pays once
	if p.bugs.RetryWithoutKey {
		key = ""
	}
	for attempt := 1; ; attempt++ {
		// #region call
		ctx, cancel := dst.WithTimeout(p.w, context.Background(), 100*time.Millisecond)
		err := p.bank.Transfer(ctx, order, key)
		cancel()
		// #endregion call
		if err == nil {
			return
		}
		if p.bugs.NewKeyOnUnavailable && errors.Is(err, ErrUnavailable) && key != "" {
			key = fmt.Sprintf("pay-%s-%d", order, attempt) // "nothing happened": a new payment
		}
		p.w.Sleep(50 * time.Millisecond)
	}
}

// Order is an order's name.
func Order(i int) string { return fmt.Sprint("order-", i) }
