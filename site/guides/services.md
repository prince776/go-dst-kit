# Services you don't run

A service you don't run, such as a bank's API, a cloud table or a
managed queue, becomes a [fake](/guides/fakes) in a test: an ordinary Go
type with the real client's interface. Your program doesn't change for
it. `main` passes the real client, and the test passes the fake, wrapped
so that its calls fail. If you also give the fake a **service host**,
each call crosses the simulated network, so cuts, slow links and
outages reach it as they would reach the real service. Two examples in
the repository use this:

- `examples/systems/payments`: a payer and a bank.
- `examples/systems/hsm`: a signer that stores to Azure Table.

Things on your own host, such as a disk, the network or a hardware
security module, are different: the program gets them from the World
(`w.FS()`, `w.Net()`, `dst.Device[T](w, name)`). Things on another
machine are passed in.

## The program

The payer's production code calls the bank through the client it was
given, with a 100ms timeout. It has no fault code:

<<< @/../examples/systems/payments/payments.go#call

The retry logic around this call is the program's own, and it is where
the bugs live.

## The fault wrapper

In the test, a wrapper has the client's interface. Each method is one
`dst.Call` around the plain fake's method:

<<< @/../examples/systems/payments/bank_test.go#wrapper

The name is `service.operation`. The function passed last calls the
fake, and takes the context `dst.Call` hands it: on a service host that
context carries the service's World and isn't cancelled when the caller
gives up, so the fake's work belongs to the service. `dst.Errors` gives
the error the caller sees when a call fails before the operation
(`Before`) or after it (`After`). A real client usually can't tell these
two apart. The wrapper takes its World from the context, which the payer
made with `dst.WithTimeout`.

## The service host

The test creates the fake and gives it a service host:

<<< @/../examples/systems/payments/payments_test.go#service

The service host is the network endpoint for calls named `bank.*`. Its
process does nothing but stay up (`w.Sleep(time.Hour)`);
`service.outage` powers the host off, and calls are then refused. The
fake's state is created outside any host, so it outlives an outage. Each
call then goes through four stages:

1. It crosses the network. A cut holds it until the link heals or the
   caller's context ends.
2. It is refused if the service is off (`service.outage`) or its process
   is dead. The operation doesn't run, and the caller gets
   `Errors.Before`.
3. It meets its own fault point, which can add latency or errors.
4. The operation runs, and the reply is sent. A cut now holds the reply.
   The operation **happened**, but the caller's context may end before
   the reply arrives.

Stages 2 to 4 run on the service host, as a process of it: the service's
in-flight work belongs to the service, so a crash, power loss or kill of
the service host interrupts it (the effect never lands), while a crash
of the caller's host doesn't (the effect lands, the reply dropped). A
caller whose context ends while the service works gets the context's
error, and the service finishes the request anyway.

Stage 4 breaks a retry that has no idempotency key, as in the payments
example's planted bug for timed-out transfers. `link.cut-one-way`,
`link.cut` and `points.latency` catch that bug -- the first two by
losing the reply, the last by making the caller give up while the
transfer runs, so the retry pays again while the first is still going --
but `service.outage` alone never does, because an outage refuses calls
before anything happens.

## Half-done operations: `dst.Step`

A real service can fail partway through a request. It may have written
to one table and not the other, or paid but not replied. That progress
belongs to the remote service, so mark those points inside the fake's
method with `dst.Step`, and return as soon as a step returns an error.
Never put a step in the program or in the wrapper. The fake bank does
this after "received" and after "paid":

<<< @/../examples/systems/payments/bank_test.go#fake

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
