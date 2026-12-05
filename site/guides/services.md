# Services you don't run

A service you don't run, such as a bank's API, a cloud table or a
managed queue, becomes a [fake](/guides/fakes) in a test: an ordinary Go
type with the real client's interface. Your program calls it through
`dst.Call`. If you also give the fake a **service host**, each call
crosses the simulated network, so cuts, slow links and outages reach it
as they would reach the real service. Two examples in the repository
use this:

- `examples/systems/payments`: a payer and a bank.
- `examples/systems/hsm`: a signer that stores to Azure Table.

## The call

This is the payer's production code. It calls the bank's `transfer`
operation through `dst.Call`, with a 100ms timeout:

<<< @/../examples/systems/payments/payments.go#call

The name is `service.operation`. `op`, the function passed last, calls
the fake's method in a test and the real client's in production.
`dst.Errors` gives the error the caller sees when a call fails before
the operation (`Before`) or after it (`After`). A real client usually
can't tell these two apart.

## The service host

In the test, the setup function creates the fake bank and gives it a
service host:

<<< @/../examples/systems/payments/payments_test.go#service

Calls named `bank.*` now reach the host that `h.Service("bank", start)`
made. The host's own process does nothing but stay up. Each call then
goes through four stages:

1. It crosses the network. A cut holds it until the link heals or the
   caller's context ends.
2. It is refused if the service is off (`service.outage`) or its process
   is dead. `op` doesn't run, and the caller gets `Errors.Before`.
3. It meets its own fault point, which can add latency or errors.
4. `op` runs, and the reply is sent. A cut now holds the reply. The
   operation **happened**, but the caller's context may end before the
   reply arrives.

Stage 4 breaks a retry that has no idempotency key, as in the payments
example's planted bug for timed-out transfers. `link.cut-one-way` and
`link.cut` catch that bug, but `service.outage` alone never does,
because an outage refuses calls before anything happens.

## Half-done operations: `dst.Step`

A real service can fail partway through a request. It may have written
to one table and not the other, or paid but not replied. Mark those
points inside the operation with `dst.Step`, and return as soon as a
step returns an error. The bank's side of the transfer in [the
call](#the-call) does this after "received" and after "paid".

A **step** here is a place where the operation may stop:

- In the fault phase, some calls are chosen to stop. The chance comes
  from the point's `Stop` setting, drawn per seed.
- Each step of a chosen call stops it with chance 1/2, and returns
  `dst.ErrStopped`. The caller gets `errs.Before()`, even though the
  earlier steps took effect.
- If no step stops the call, it ends as a failure after the fact
  (`errs.After()`).
- A share of the stops (`StopCrash`) also kills the service host's
  process at that point. The caller then gets no reply until its
  context ends.

The stop is cooperative. An operation that ignores `Step`'s error runs
on, and its later effects happen even though the call reported a stop,
so the test checks a history that didn't happen. `dstlint` reports a
`dst.Step` whose result is thrown away (rule `step-result`). Outside a
`Call`, or in a call not chosen to stop, `Step` returns nil and draws
nothing from the seed. With the real World it always returns nil.

`examples/systems/payments` plants the bug `NewKeyOnUnavailable`: a
payer that takes "unavailable" to mean nothing happened, and retries
under a new idempotency key. Only a transfer that stopped after paying,
or a reply lost before an outage, shows that it pays twice.

## Keeping the fake's state

Keep what must survive an outage outside the service host's start
function, as the test does with the bank's ledger, or on the service
host's disk. Host faults (power loss, kills, pauses) skip service hosts.
Link faults, `service.outage` and device faults don't.
`fault.AnyHost()` and `fault.AnyProcess()` never pick a service host,
and `fault.AnyService()` does.
