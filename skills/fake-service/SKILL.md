---
name: fake-service
description: Fake a service a go-dst-kit simulation can't run (an object store, a database, a payments API) so it fails the way the real one does - a plain fake, a test-side wrapper with dst.Call fault points, dst.Inject for error answers, dst.Step in the fake for half-done operations, a service host for outages.
---

# Fake a service you don't run

A fake that always succeeds tests nothing, and a fake that fails in ways
the real service never does reports bugs that aren't. Pages named below
are under `$KIT/site/`, where
`KIT=$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)`.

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

// Client is what the program takes through its constructor: the real
// client in main, the wrapped fake in a test. The program has no fault
// code of its own.
type Client interface {
	Transfer(ctx context.Context, from, to string, n int) error
}

// Fake is a plain, correct bank. Create it in the test's setup function,
// outside every host, so its state survives crashes. The Steps mark where
// the remote bank can stop partway.
type Fake struct{ balance map[string]int }

func (f *Fake) Transfer(ctx context.Context, from, to string, n int) error {
	w := dst.FromContext(ctx)
	f.balance[from] -= n
	if err := dst.Step(w, "debited"); err != nil {
		return err // stopped partway: debited, never credited
	}
	f.balance[to] += n
	return nil
}

// Faulty is the test's wrapper: one dst.Call per method, named
// "service.operation". The test passes it to the program in place of the
// real client.
type Faulty struct{ inner *Fake }

var writeErrs = dst.Errors{Before: func() error { return ErrUnavailable }, After: func() error { return ErrTimeout }}

func (f Faulty) Transfer(ctx context.Context, from, to string, n int) error {
	_, err := dst.Call(dst.FromContext(ctx), ctx, "bank.transfer", writeErrs, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, f.inner.Transfer(ctx, from, to, n)
	})
	return err
}
```

In the test's setup, the endpoint calls cross:

```go
bank := &Fake{...} // outside every host
h.Service("bank", func(w *dst.World) { w.Sleep(time.Hour) })
h.Host("shop", func(w *dst.World) { run(w, Faulty{bank}) })
```

**Production code stays unchanged.** The program takes the client
through its constructor and `main` passes the real one. Put no
`dst.Call` or `dst.Step` in it: the only DST change in production code
is World indirection, plus the deliberate, opt-in exceptions of
`dst.Buggify` and `dstbugs`' planted-bug switches (each a no-op in
production, compiled out without the `dstbugs` build tag). (Things on
the host, such as a disk or an HSM, come from the World: `w.FS()`,
`dst.Device[T](w, name)`.)

1. **Keep the fake plain and correct.** An in-memory version of the
   client interface, usable in any test. Faults go in a test-side wrapper
   with the same interface, one `dst.Call` per method, one per remote
   round trip (a multipart upload gets one per part). Don't use fault
   points to fake crashes or partitions of your own system: the runner does those.

2. **Choose the errors from the real client.** `dst.Call` decides per
   call: None (the operation runs), Fail (`Errors.Before`, the operation
   doesn't run: refused), FailAfter (the operation runs, the caller gets
   `Errors.After`: the reply was lost). Most bugs live in FailAfter: the
   write happened and the caller thinks it didn't.
   - Map "definitely not done" (a 503 before processing, a failed
     precondition) to Before, "don't know" (a timeout) to After. If the
     real client can't tell them apart, use one error for both, so the
     code under test treats every error as possibly applied.
   - A read maps both to one error. A read with side effects (a
     consuming receive, a lease renewal) is a write.

3. **Act like a server that has the request.** Injected latency waits on
   the caller's context; if it ends first, `Call` returns the context's
   error, but the operation still happens unless the decision was Fail.
   So the fake must not give up because the caller's context is done. A
   context already done means the request is never sent.

4. **Model the answers too.** `dst.Call` can't make the service *answer*
   with an error (a 429, a precondition failure, an error inside a 200).
   For those, call `dst.Inject` in the fake and return the error response
   when it says so. Model the service's documented failure modes:
   [failure-modes.md](failure-modes.md).

5. **Half-done operations.** Put a `dst.Step` inside the fake's method,
   between the effects of an operation that can stop partway (debited,
   not credited), and return at once on its error; dstlint's
   `step-result` rule reports one thrown away. A stopped call returns `Errors.Before` though earlier steps took
   effect: the case where "unavailable" doesn't mean "nothing happened".
   The payments example's planted bug, a payer that retries an
   "unavailable" transfer under a new idempotency key, pays twice only
   in a call stopped after paying.

6. **Enable and size them.** Put `"points"` in `fault.Enable`. Names are
   `service.operation`. Rates are drawn per seed: a third of seeds keep a
   point quiet; the rest fail 0.1% to 20% of calls, some slowed 1ms to 1s.
   Points fire only in the fault phase. `Options.Points` overrides by
   name prefix (`{"bank.": {}}` silences the bank). Give points latency,
   or crashes never land inside a call.

7. **A whole service down.** Declare the endpoint the calls cross:
   `h.Service("bank", func(w *dst.World) { w.Sleep(time.Hour) })`. Its
   process only stays up; `"service.outage"` powers it off, and calls are
   then refused. Enable `"service.outage"`. Keep what must survive an
   outage outside the service host's start function, or on its disk. Host faults (power
   loss, kills, pauses) skip service hosts; link faults and outages
   don't.

8. **Check they fired.** Each firing counts as a marker (`point NAME:
   fail`, `: fail-after`, `: slow`, `: stopped`, `: outage`), so
   `h.Sometimes("point bank.transfer: fail-after")` fails a sweep that never
   reached the ambiguous case.

9. **Free it at the run's end.** A goroutine still blocked when a run
   ends stays parked, holding the fake. If the fake holds much, empty it
   with `h.OnRelease`.

## Read when

- The tools for each kind of fault, rates, overrides, Buggify: `$KIT/site/guides/fakes.md` (/guides/fakes)
- Service hosts, `dst.Step`, keeping the fake's state: `$KIT/site/guides/services.md` (/guides/services)
- A worked example end to end: `$KIT/site/tutorial/5-faking-a-service.md` (/tutorial/5-faking-a-service)
- What a fault point does exactly: `$KIT/site/reference/fault-model.md` (/reference/fault-model)
