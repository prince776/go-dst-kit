package payments_test

import (
	"context"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/examples/systems/payments"
)

// #region fake

// Bank is the fake: balances moved by transfers, deduplicated by key. It
// is plain, correct Go with the real client's interface, except for the
// Steps that mark where the bank can stop partway through a transfer.
type Bank struct {
	paid map[string]int  // order -> times paid
	done map[string]bool // keys seen
}

// NewBank returns a bank with nothing paid. It lives outside the service
// host's start, as a real bank's ledger outlives an outage.
func NewBank() *Bank { return &Bank{paid: map[string]int{}, done: map[string]bool{}} }

// Paid is how many times order was paid.
func (b *Bank) Paid(order string) int { return b.paid[order] }

// Transfer pays order, once per key ("" never deduplicates).
func (b *Bank) Transfer(ctx context.Context, order, key string) error {
	w := dst.FromContext(ctx)
	if err := dst.Step(w, "received"); err != nil {
		return err // stopped before paying
	}
	if key == "" || !b.done[key] {
		if key != "" {
			b.done[key] = true
		}
		b.paid[order]++
	}
	return dst.Step(w, "paid") // stopped after paying, before replying
}

// #endregion fake

// #region wrapper

// faultyBank adds the faults: each method is one dst.Call around the
// plain fake's method. The program never sees it; the test hands it to
// the payer in place of the real client.
type faultyBank struct{ inner *Bank }

var transferErrs = dst.Errors{Before: func() error { return payments.ErrUnavailable }}

func (f faultyBank) Transfer(ctx context.Context, order, key string) error {
	_, err := dst.Call(dst.FromContext(ctx), ctx, "bank.transfer", transferErrs, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, f.inner.Transfer(ctx, order, key)
	})
	return err
}

// #endregion wrapper
