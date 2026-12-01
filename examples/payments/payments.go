// Package payments pays orders through a bank: a service the system
// calls but doesn't run. In a test the bank is a fake on a service host
// (dsttest's Harness.Service), so each call crosses the network to it
// and back, and a partition can lose a request or its reply. Ordinary
// Go written against a dst.World.
//
// A transfer isn't idempotent: done twice, it moves the money twice. The
// bank deduplicates by an idempotency key. Bugs plants the classic
// mistake of retrying a timed-out transfer without one; the test shows
// a cut catches it (the reply lost after the transfer happened), and
// that without link faults nothing can.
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

// Bank is the fake: balances moved by transfers, deduplicated by key.
type Bank struct {
	paid map[string]int  // order -> times paid
	done map[string]bool // keys seen
}

// NewBank returns a bank with nothing paid. It lives outside the service
// host's start, as a real bank's ledger outlives an outage.
func NewBank() *Bank { return &Bank{paid: map[string]int{}, done: map[string]bool{}} }

// Paid is how many times order was paid.
func (b *Bank) Paid(order string) int { return b.paid[order] }

// transfer pays order, once per key ("" never deduplicates).
func (b *Bank) transfer(order, key string) {
	if key != "" {
		if b.done[key] {
			return
		}
		b.done[key] = true
	}
	b.paid[order]++
}

// ErrUnavailable is the bank refusing a request (an outage).
var ErrUnavailable = errors.New("bank unavailable")

// Bugs are planted mistakes.
type Bugs struct {
	// RetryWithoutKey retries a failed transfer with no idempotency key.
	RetryWithoutKey bool
}

// Payer pays orders through the bank.
type Payer struct {
	w    *dst.World
	bank *Bank
	bugs Bugs
}

// NewPayer returns a payer using bank.
func NewPayer(w *dst.World, bank *Bank, bugs Bugs) *Payer {
	return &Payer{w: w, bank: bank, bugs: bugs}
}

// Pay pays order, retrying until the bank confirms it.
func (p *Payer) Pay(order string) {
	key := "pay-" + order // the same key for every attempt: the bank pays once
	if p.bugs.RetryWithoutKey {
		key = ""
	}
	for {
		// #region call
		ctx, cancel := dst.WithTimeout(p.w, context.Background(), 100*time.Millisecond)
		_, err := dst.Call(ctx, p.w, "bank.transfer", dst.Errors{Before: func() error { return ErrUnavailable }},
			func() (struct{}, error) {
				p.bank.transfer(order, key)
				return struct{}{}, nil
			})
		cancel()
		// #endregion call
		if err == nil {
			return
		}
		p.w.Sleep(50 * time.Millisecond)
	}
}

// Order is an order's name.
func Order(i int) string { return fmt.Sprint("order-", i) }
