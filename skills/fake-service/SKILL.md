---
name: fake-service
description: Fake a service a go-dst-kit simulation can't run (an object store, a database, a payments API) so it fails the way the real one does - fault points with dst.Call, dst.Inject and dst.Step.
---

# Fake a service you don't run

A fake that always succeeds tests nothing. Keep the fake plain: a correct,
in-memory version of the client interface. Then add faults in a wrapper
with the same interface, one `dst.Call` per method. Site page
`guides/fakes` is the long form.

```go complete
package bank

import (
	"context"
	"errors"

	"github.com/prince776/go-dst-kit/dst"
)

var (
	ErrUnavailable = errors.New("bank: unavailable") // refused: nothing happened
	ErrTimeout     = errors.New("bank: timeout")     // reply lost: it may have happened
)

// Fake is a plain, correct bank. Create it in the test's setup function,
// outside every host, so its state survives crashes.
type Fake struct{ balance map[string]int }

// Faulty wraps the fake with fault points named "service.operation".
type Faulty struct {
	w *dst.World
	b *Fake
}

var writeErrs = dst.Errors{Before: func() error { return ErrUnavailable }, After: func() error { return ErrTimeout }}

func (f Faulty) Transfer(ctx context.Context, from, to string, n int) error {
	_, err := dst.Call(f.w, ctx, "bank.transfer", writeErrs, func() (struct{}, error) {
		f.b.balance[from] -= n
		if err := dst.Step(f.w, "debited"); err != nil {
			return struct{}{}, err // stopped partway: debited, never credited
		}
		f.b.balance[to] += n
		return struct{}{}, nil
	})
	return err
}
```

1. **Pick the errors.** Return what the real client returns. Before (Fail)
   means refused: nothing happened. After (FailAfter) means the reply was
   lost after the service acted. If the real client can't tell them
   apart, use the same error for both. A read maps both to one error; a
   write is where FailAfter finds bugs.
2. **Partial operations.** Put a `dst.Step` between the effects of an
   operation that can stop halfway, and return at once on its error
   (dstlint's `step-result` rule reports one thrown away).
3. **Error answers.** `dst.Call` can't make the service *answer* with an
   error (a 429, a failed precondition). For that, call `dst.Inject` in
   the fake and return the error response on `dst.Fail`.
4. **Enable them.** Put `"points"` in `fault.Enable`. Name points
   `service.operation`; add `"service.outage"` and run the service on
   `h.Service` to take a whole service down. `Options.Points` overrides
   rates by name prefix. Give points some latency (`Slow`), or crashes
   never land inside a call.
5. **Check they fired.** Each firing counts as a coverage marker, so
   `h.Expect("point bank.transfer: fail-after")` fails a sweep that never
   reached the ambiguous case.
