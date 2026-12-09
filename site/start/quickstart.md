# Quickstart

In ten minutes you'll test a small payment service and watch the
simulation find three ways it charges a card twice: through a lost
reply, two requests at once, and a power cut. The finished code is in
[`site/snippets/quickstart/pay`](https://github.com/prince776/go-dst-kit/tree/main/site/snippets/quickstart/pay).

Add the module to your project:

```sh
go get github.com/prince776/go-dst-kit   # Go 1.25 or later; no dependencies
```

## The service

A shop sends the service a charge for an order. The service charges the
card through the bank, writes the order to its ledger file, and answers
"ok". Networks drop replies, so the shop retries until it hears "ok".
The service promises two things:

- **A card is charged at most once per order,** however often the shop
  retries.
- **An order it acknowledged is in its ledger,** even after a crash.

This is the service's production code:

<<< @/snippets/quickstart/naive/pay.go#service

The bank's API works like real payment APIs: it makes a charge only
once per *idempotency key*, so a request repeated with the same key
charges nothing. The service sends a fresh key with each request.

Where you would call `os.OpenFile`, the service calls `w.FS()` on its
`*dst.World` (the ledger is opened in [`Open`](https://github.com/prince776/go-dst-kit/blob/main/site/snippets/quickstart/naive/pay.go)).
In production, `w.FS()` is the `os` package itself. In a test, it is a
simulated disk, and the network is a simulated network.

## The test

The test runs the service on a simulated host, a shop that sends ten
orders and retries each until it hears "ok", and a fake bank. It lives
in an ordinary `_test.go` file next to the service:

<<< @/snippets/quickstart/naive/pay_test.go#test

- **`h.Host("pay", ...)`** declares a host: a simulated machine with its
  own disk and network address. Its function is the host's main
  function. It runs at boot, and again after every restart, on a disk
  that kept only what was durable. At each boot it checks that every
  acknowledged order is still in the ledger.
- **`h.Go`** runs the shop on a host that never fails. Its client times
  out after a second, then retries.
- **`acked` and `cards`** live in the test, outside the hosts, so they
  survive the hosts' crashes. They are the test's record of what was
  promised and what was charged.
- **`Seeds: 100`** runs a hundred different histories. Each seed decides
  when links fail, how slow each one is, which goroutine runs next, and
  every other choice.
- **`Faults: fault.Enable("link.*")`** starts with the network's
  faults: cut links, one-way cuts, resets, lost packets and slow links.
  Enabling one family of faults at a time keeps each failure easy to
  read.

The bank is a fake, also in the test. It is slow now and then, it keeps
one charge per idempotency key, and it fails the run the moment a card
is charged twice for one order:

<<< @/snippets/quickstart/naive/pay_test.go#bank

## Run it

<!-- recorded: site/snippets/quickstart/naive -->
```text
$ go test -run TestChargeOnce
--- FAIL: TestChargeOnce (0.05s)
    8 seeds from 1: 1m15.109s simulated in 41ms (1813x), 1807 steps
    seed 1 failed: order-0: the card was charged twice
        faults: link.cut (every ~1.62s, for ~2.4s, a split of the hosts, half of them one way); …
        replay: go test -run '^TestChargeOnce$' -v github.com/prince776/go-dst-kit/site/snippets/quickstart/naive -dst.seed=1 -dst.v
```

A card was charged twice. Replay seed 1 with its log. It runs the same
history again, step for step:

<!-- recorded: site/snippets/quickstart/naive -->
```text
$ go test -run '^TestChargeOnce$' -dst.seed=1 -dst.v
 112.95263ms bank: charged order-0, key 14883075587210371741
114.007086ms network: block pay -> test
5.226503457s bank: charged order-0, key 4020631505407906990
```

The bank charged order-0. A millisecond later the link from the service
to the shop was cut, and the "ok" never arrived. The shop retried, as
it should, and the service charged the card again. **Bug one: a retry
charges again.** Check the ledger first:

<<< @/snippets/quickstart/idempotent/pay.go#charge

## Run it again

<!-- recorded: site/snippets/quickstart/idempotent | go test -run TestChargeOnce -->
```text
seed 1 failed: order-3: the card was charged twice
```

Still charged twice. The replay:

<!-- recorded: site/snippets/quickstart/idempotent | go test -run '^TestChargeOnce$' -dst.seed=1 -dst.v -->
```text
7.760194261s bank: charged order-3, key 15786581163772422616
8.864734887s bank: charged order-3, key 3887355089334166268
```

No reply was lost this time. The bank was slow: the first request for
order-3 waited two seconds for it. The shop gave up after one and
retried, and the retry arrived while the first request was still at
the bank, before it had written the ledger. Both passed the check.
**Bug two: two requests for one order at once.** Hold a lock from the
check to the ledger write:

<<< @/snippets/quickstart/locked/pay.go#charge

A `dst.Mutex` is a `sync.Mutex` that the simulation schedules. One lock
keeps this example short. A real service would lock per order.

## Now cut the power

That run passes. Add the next family of faults: power loss on the
service's host, with what a power loss does to its disk.

<<< @/snippets/quickstart/locked/pay_test.go#faults

<!-- recorded: site/snippets/quickstart/locked | go test -run TestChargeOnce -->
```text
seed 1 failed: order-3: the card was charged twice
```

<!-- recorded: site/snippets/quickstart/locked | go test -run '^TestChargeOnce$' -dst.seed=1 -dst.v -->
```text
8.540648395s bank: charged order-3, key 15786581163772422616
9.106615102s inject: power off pay
9.388800824s restart pay (incarnation 4)
10.740596074s bank: charged order-3, key 3887355089334166268
```

The service lost power while the bank was charging order-3, before the
ledger had a line for it. After the restart, the shop's retry wasn't in
the ledger, and its new key looked like a new payment to the bank.
**Bug three: the key must survive a crash.** No lock or ledger check
can close this window, because the crash lands between two systems.
The bank can: send the order id as the idempotency key, so every
attempt at one order is the same request to the bank.

<<< @/snippets/quickstart/pay/pay.go#charge

This is what idempotency keys are for, and it's a mistake real payment
integrations make.

## Green

<!-- recorded: site/snippets/quickstart/pay -->
```text
$ go test -v -run TestChargeOnce
    100 seeds from 1: 33m20s simulated in 71ms (28361x), 49881 steps
--- PASS: TestChargeOnce (0.07s)
```

That is over half an hour of cut links, slow banks and power failures
in a tenth of a second. A pass means that these hundred sampled
histories charged no card twice and lost no acknowledged order. It
doesn't prove that no history could.

**Try it:** delete the `s.ledger.Sync()` call and run the test again.
The check at boot fails: an order the service acknowledged is gone from
its ledger after a power loss, because `Write` returns once the data is
in the operating system's page cache, before it is on disk.

## What just happened

You found three bugs from three different sources: a lost reply on the
network, two goroutines interleaving, and a power cut between two
systems. Each showed up within the first few seeds, and each replayed
exactly, so you could read what happened instead of guessing. The test
stated the service's promises, and the simulation supplied the
histories that broke them.

## Where next

- [The mental model](/start/concepts): hosts, processes, devices,
  services and faults.
- [The tutorial](/tutorial/1-a-store-on-a-host): a replicated KV
  store in seven steps.
- [Faking the services you call](/guides/fakes): fakes like the bank,
  failing the way the real service does.
- [Migrating your code](/guides/migrating): bring an existing project
  onto a World.
- [Finding rare bugs](/guides/guided-exploration): `-dst.explore=N` forks
  runs at rare states and works from day one, with no setup.
