# Lock-order detection

Two goroutines that take the same two locks in opposite orders can
deadlock. They do it only when their timing lines up, so a test can pass
thousands of times with the bug in place.

**Lock-order detection** records the order in which a run takes its
locks, and fails the seed at its end when two orders form a cycle, even
if this run never deadlocked. It is the idea behind Linux's lockdep.

```sh
go test -dst.lockdep ./...
```

or in the test itself, so CI and everyone else gets it:

<<< @/snippets/lockdep/lockdep.go#turn-on

It is one of the [detectors](/guides/detectors).

## What it finds

This cache takes `items` then `ttl` in `put`, and `ttl` then `items` in
`expire`:

<<< @/snippets/lockdep/lockdep.go#inversion

The two paths never overlap in this run, so it doesn't deadlock. The
seed still fails with a `LockOrderError`, kind `lockorder`:

```text
1. lock order inversion: this run took these locks in a cycle of orders,
   so a schedule between its steps deadlocks (this one didn't):
   L1 -> L0, first taken by test/workload2#2 at
   example.com/cache.(*cache).expire (/src/cache/cache.go:59);
   L0 -> L1, first taken by test/workload1#1 at
   example.com/cache.(*cache).put (/src/cache/cache.go:51)
```

## Reading a finding

- **`L0`, `L1`** number the locks the run saw, in the order it first saw
  them. The numbers are local to this report.
- **`L0 -> L1`** is an order: L1 was taken while L0 was held. "First
  taken by" names the goroutine and the function and file:line of the
  acquisition. Look there. The order was recorded when the lock was
  taken, not when the cycle formed.
- **The cycle is the finding.** Here one goroutine holds `items` and
  wants `ttl`, while another holds `ttl` and wants `items`. This run
  didn't reach that moment, but a schedule between its steps can.
- **A lock read-locked twice by one goroutine** is reported on its own.
  A writer that queues between the two read locks wedges the goroutine
  against itself.

To fix one, take the locks in one order everywhere, or don't hold one
while taking the other. A third lock taken around both also prevents the
deadlock, but the detector still reports the cycle.

## How it's controlled

| | |
|---|---|
| **Enabled by** | `-dst.lockdep` or `Options.Lockdep`. |
| **What's tracked** | Every `dst.Mutex` and `dst.RWMutex` that a simulated goroutine takes while holding another. Try-locks and read locks follow [special rules](/internals/lockdep#try-locks-and-read-locks). Raw `sync` locks are invisible ([limits](/limits#lock-order-detection)). With a service host, a fake's locks are the service's process's, so they never form a cycle with your program's. |
| **When a seed is judged** | At its end. Each process incarnation has its own graph of orders. |
| **On a finding** | The seed fails. |
| **Effect on the run** | None. The same seed takes the same steps on or off. |
| **Cost** | About 20% in a loop that only takes locks. [Internals](/internals/lockdep#what-it-costs). |

## What it reports that may be safe

The detector knows lock orders, not your program's rules. Two patterns
look like cycles and are safe:

- **Orders kept apart by a contract.** Your code may guarantee that two
  orders never overlap, such as "only the reader side of a stream runs
  before close". The detector can't know that.
- **Read-read cycles on a lock that never sees a writer.** A writer
  queueing between the two read locks would deadlock, so the report
  stands even when this lock has no writers.

Weigh these, don't chase them. Usually the fix is to make the guarantee
visible, with one order everywhere or a lock that serialises both. When
the guarantee is an ownership handoff the code can't express, excuse the
cycle.

## Excusing a cycle

`Options.LockdepExcuse` lists cycles the sweep should not fail on. An
entry is the cycle's functions joined by ` <-> `:

<<< @/snippets/lockdep/lockdep.go#excuse

A name matches a function exactly, or as a suffix at a package boundary.
So `mypkg.(*Stream).Read` matches `example.com/mod/mypkg.(*Stream).Read`.

An excuse must cover every function on both ends of every order in the
cycle. In the example, `Read` takes `state` then `recv`. The reverse
order is taken in `sendFlags`, under the `recv` lock that
`sendWindowUpdate` holds. So the entry names all three. An entry that
named fewer would also hide other paths that take the same orders.

An excused cycle doesn't fail its seed. The sweep summary counts it, as
in `0 findings, 1 excused`. An entry that excused nothing in the sweep
is reported once as stale, which is a note and not a failure.

## The knobs

| Option | Flag | Default | Meaning |
|---|---|---|---|
| `Lockdep` | `-dst.lockdep` | off | detect lock-order cycles |
| `LockdepExcuse` | none | none | cycles to excuse, by their functions; an entry with fewer than two names fails the sweep once, naming it |
| `LockdepMaxOrders` | `-dst.lockdepmax=N` | 32768 | the most orders recorded in a run; negative fails the sweep once |

A run records at most `LockdepMaxOrders` orders. After that, later
orders go unrecorded and a cycle through them is missed. The sweep says
so once, beside its other warnings, whether the seeds failed or not.
Raise the cap when that note appears and your workload really takes that
many distinct orders. The cap alone never fails a seed. Memory use is in
[the internals](/internals/lockdep#the-cap).

Each sweep ends with a summary line:

```text
lockdep: 100 seeds: max 5575 locks, 6014 orders in a seed; 0 findings, 0 excused
```

Next: [Race detection](/guides/race).
