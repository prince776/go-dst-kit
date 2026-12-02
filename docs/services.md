# Services you don't run

A program calls services the simulation doesn't run: a bank's API, a
cloud table, a managed queue. In a test each is a fake, and each call to
it goes through `dst.Call`, a fault point the runner can make fail. Give
the fake a **service host** and each call also crosses the simulated
network to it and back, so a cut link, a slow link or an outage reaches
it the way it would reach the real one.

The examples are `examples/payments` (a payer and a bank) and
`examples/hsm` (a signer storing to Azure Table).

## The call

```go
ctx, cancel := dst.WithTimeout(p.w, context.Background(), 100*time.Millisecond)
_, err := dst.Call(p.w, ctx, "bank.transfer", dst.Errors{Before: func() error { return ErrUnavailable }},
	func() (struct{}, error) {
		if err := dst.Step(p.w, "received"); err != nil {
			return struct{}{}, err
		}
		p.bank.transfer(order, key)
		if err := dst.Step(p.w, "paid"); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, nil
	})
cancel()
```

The name is `service.operation`. `op` is the call itself: the fake's
method in a test, the real client's in production. `dst.Errors` says
what the caller sees when the call fails before the operation happened
(`Before`) or after it (`After`): the two failures a client can't tell
apart, and the reason for idempotency keys.

## Stopping partway: `dst.Step`

A real service can fail in the middle of a request: debited, not yet
credited; paid, not yet replied. `dst.Step(w, name)` marks such a point
inside `op`. Once a point's calls have taken a Step, some seeds stop some
of its calls (`dsttest.Point.Stop`, drawn per seed during the fault phase,
with fault points on): each Step of a stopping call stops it with chance
1/2, the steps before it having taken effect, and `Call` returns
`Errors.Before` (the client hears "unavailable" though something
happened). If no Step stops it, it ends as `FailAfter`. Some stops also
crash a service host (`Point.StopCrash`): its process dies there, and
the caller gets no reply, only its context's error.

The stop is cooperative: `op` must return when `Step` returns an error.
One that ignores it runs on, and its later effects happen though the
call stopped. A Step outside a `Call`, or in a call not chosen to stop,
does nothing and draws nothing; in production it returns nil.

`examples/payments` plants `NewKeyOnUnavailable`, a payer that treats
"unavailable" as "nothing happened" and retries under a new idempotency
key: only a transfer that stopped after paying (or a reply lost before an
outage) shows it pays twice.

## The service host

```go
bank := payments.NewBank() // outside the host's start: its ledger outlives an outage
h.Service("bank", func(w *dst.World) { w.Sleep(time.Hour) })
```

`h.Service(name, start)` makes a host the calls named `name.*` reach. A
`dst.Call` to it then:

1. sends the request across the network. A cut holds it (nothing has
   happened yet) until the link heals or the caller's context ends;
2. is refused on arrival if the service is off (`service.outage` powers
   it off) or its process is dead: `Errors.Before`, and the operation
   doesn't run;
3. meets the call's own fault point (latency, errors);
4. runs `op`, and sends the reply back. A cut now holds the reply: the
   operation **happened**, and the caller's context may end first.

Step 4 is the one a retry without an idempotency key gets wrong. The
payments example's planted bug retries a timed-out transfer with no key,
and is caught by `link.cut-one-way` in 82 of 300 seeds and by `link.cut`
in 43 of 300. `service.outage` alone never catches it (0 of 300 seeds):
an outage refuses calls before anything happens.

## Keeping the fake's state

The fake stands for a service that outlives the test's faults. Keep what
must survive an outage outside the service host's start (as the bank's
ledger is), or on the service host's disk. Host faults (power loss,
kills, pauses) leave service hosts alone. Link faults and
`service.outage` don't, and device faults may strike a service host's
own disks.

The fault choosers keep service hosts apart: `fault.AnyHost()` and
`fault.AnyProcess()` never pick one, and `fault.AnyService()` does.
