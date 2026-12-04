# Services you don't run

A service you don't run (a bank's API, a cloud table, a managed queue)
is a [fake](/guides/fakes) in a test, called through `dst.Call`. Give
the fake a **service host** and each call also crosses the simulated
network, so cuts, slow links and outages reach it as they would the real
one. Examples: `examples/systems/payments` (a payer and a bank) and
`examples/systems/hsm` (a signer storing to Azure Table).

## The call

<<< @/../examples/systems/payments/payments.go#call

The name is `service.operation`. `op` is the fake's method in a test,
the real client's in production. `dst.Errors` is what the caller sees on
a failure before the operation (`Before`) or after it (`After`), which a
client can't tell apart.

## The service host

<<< @/../examples/systems/payments/payments_test.go#service

Calls named `name.*` reach the host `h.Service(name, start)` makes. Each
one:

1. crosses the network. A cut holds it until the link heals or the
   caller's context ends;
2. is refused (`Errors.Before`, `op` doesn't run) if the service is off
   (`service.outage`) or its process is dead;
3. meets its own fault point (latency, errors);
4. runs `op` and sends the reply. A cut now holds the reply: the
   operation **happened**, and the caller's context may end first.

Step 4 breaks a retry without an idempotency key, as in the payments
example's planted bug for timed-out transfers. `link.cut-one-way`
catches it in 82 of 300 seeds, `link.cut` in 43, `service.outage` alone
in 0: an outage refuses calls before anything happens.

## Half-done operations: `dst.Step`

A real service can fail partway through a request: written to one table
and not the other, paid and not replied. Mark those points inside the
operation with `dst.Step`, and return as soon as one returns an error,
as the bank's side of the transfer in [the call](#the-call) does after
"received" and after "paid".

A **step** is a place the operation may stop. In the fault phase some
calls are chosen to stop (the point's `Stop` chance, drawn per seed once
one of its calls took a step); each step of such a call stops it with
chance 1/2, returning `dst.ErrStopped`, and the caller gets
`errs.Before()` though the earlier steps took effect. If no step stops
it, the call ends as a failure after the fact (`errs.After()`). A share
of stops (`StopCrash`) also kills the service host's process there, and
the caller sees no reply until its context ends.

The stop is cooperative. An operation that ignores `Step`'s error runs
on, and its later effects happen though the call reported a stop, so
the test checks a history that didn't happen. `dstlint` reports a
`dst.Step` whose result is thrown away (rule `step-result`). Outside a
`Call`, or in a call not chosen to stop, `Step` returns nil and draws
nothing; in the real World it is nil, always.

`examples/systems/payments` plants `NewKeyOnUnavailable`: a payer that takes
"unavailable" to mean nothing happened and retries under a new
idempotency key. Only a transfer stopped after paying (or a reply lost
before an outage) shows that it pays twice.

## Keeping the fake's state

Keep what must survive an outage outside the service host's start (like
the bank's ledger), or on its disk. Host faults (power loss, kills,
pauses) skip service hosts; link faults, `service.outage` and device
faults don't. `fault.AnyHost()` and `fault.AnyProcess()` never pick a
service host; `fault.AnyService()` does.
