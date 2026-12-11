# Lock-order detection

Two goroutines taking the same two locks in opposite orders can
deadlock, but only when their timing lines up, so a test can pass
thousands of times with the bug in place. `-dst.lockdep` records the
order in which each run takes its locks and fails the seed at its end
when two orders form a cycle, even if this run never deadlocked. This
page is how to turn it on, what a finding looks like, and how to read
it. What the detector can and cannot see is in
[Limits](/limits#lock-order-detection); how it works is in [the internals
page](/internals/lockdep).

It is experimental and off by default.

## Turning it on

The flag, for a sweep you run by hand:

```console
$ go test -dst.lockdep ./...
```

or in the test itself, so CI and everyone else gets it:

<<< @/snippets/lockdep/lockdep.go#turn-on

The run itself is unchanged: same seed, same schedule, same steps, on
or off. Detection only watches.

## What a finding looks like

A seed whose goroutines took two locks in a cycle of orders fails with
a `LockOrderError`. Here is a real one, from a kit test with two
goroutines taking two mutexes in opposite orders (paths as the test
binary was built):

```text
1. lock order inversion: this run took these locks in a cycle of orders, so a schedule between its steps deadlocks (this one didn't): L0 -> L1, first taken by test/workload1#1 at github.com/prince776/go-dst-kit/dsttest.TestLockdepPlantedInversion.func1.1 (…/dsttest/lockdep_internal_test.go:37); L1 -> L0, first taken by test/workload2#2 at github.com/prince776/go-dst-kit/dsttest.TestLockdepPlantedInversion.func1.2 (…/dsttest/lockdep_internal_test.go:46)
```

One line per finding, numbered. When the seed also failed on its own,
the seed's own failure comes first and these findings follow it, so the
failure's first line -- the signature exploration, shrinking and
dstbench count -- is the seed's own failure's, not the findings'.

## How to read it

- **L0, L1, ...** number the locks this run saw, in the order they were
  first seen. They're local to this seed's report.
- **`L0 -> L1`** is an order: L1 was taken while L0 was held. **First
  taken by** names the goroutine that first took it that way, and where:
  the function and file:line of the acquisition. That site is where to
  look — the order was recorded when the lock was taken, not when the
  cycle formed.
- **The cycle is the finding.** L0 → L1 and L1 → L0 means one goroutine
  holds L0 and wants L1 while another holds L1 and wants L0. This run's
  schedule didn't reach that moment — the finding is of an order a
  schedule between the run's steps could reach, which is the point: in
  production the schedule varies, and so does the deadlock.
- **The seed fails at its end**, with kind `lockorder`. If the seed also
  failed on its own (a check, a panic), that failure stays the seed's
  story and the findings travel with it — `errors.As` finds the
  `*LockOrderError` either way.

To fix one, change one of the two orders: take the locks in one order
everywhere, or don't hold one while taking the other. (A third lock
taken around both also prevents the deadlock, but the detector still
reports the cycle; see below.)

## When it reports something that can't happen

The detector knows lock orders, not your program's rules, so it
conservatively reports two patterns that are safe but look like cycles:

- **Orders kept apart by an API contract.** If your code guarantees two
  orders never overlap — a gate taken around both, or a contract like
  "only the reader side of a stream runs before close" — the detector
  can't know that, and reports the cycle anyway.
- **Read-read cycles on a lock that never sees a writer.** A writer
  queueing between the two read locks would deadlock, so the report
  stands even though this lock happens to have no writers in the run.

Both are findings to weigh, not bugs to chase: if you're sure the
pattern is safe, the fix is usually to make the guarantee visible in
the code (one order everywhere, or the serialising lock). When you
can't — the guarantee is an ownership handoff the code can't express —
you can excuse the cycle.

## Excusing a known-safe cycle

`Options.LockdepExcuse` lists cycles the sweep should not fail on, for
orders an API contract keeps apart. Each entry is the cycle's functions
joined by ` <-> `:

<<< @/snippets/lockdep/lockdep.go#excuse

A name matches a function exactly, or as a suffix at a package
boundary, so `mypkg.(*Stream).Read` matches
`example.com/mod/mypkg.(*Stream).Read`.

Every recorded order records a **pair** of functions: where the held
lock was taken, and where the new one was. An entry excuses a cycle
only when it covers the **whole** cycle: both functions of every
recorded pair of every one of the cycle's orders must match one of the
entry's names, and every name must match a function. That way an excuse
never hides a different path that takes the same order — if the same
two locks are taken in the same order from a function the entry doesn't
name, or while holding a first lock a different function took, the
cycle is reported as usual. In the example above, the `recv -> state`
order is taken in `sendFlags`, but under the `recv` lock `sendWindowUpdate`
holds — so the entry names it too; an entry naming only the takers
would excuse any other function that holds `recv` and calls
`sendFlags`. A cycle is judged against the run's last recorded pairs,
so an order taken at any point in the run counts.

An excused cycle doesn't fail its seed; the sweep's summary counts it
(`0 findings, 1 excused`). An entry that excused nothing across the
whole sweep is reported once as stale — a note, not a failure: a stale
entry is a typo or a dead excuse, worth a look. A malformed entry
(fewer than two names, or an empty one) fails the sweep once, before
any seed or worker starts, naming the entry; so does a negative
`LockdepMaxOrders`, naming the knob.

## What each sweep prints

With detection on, each sweep ends with a one-line summary of what it
saw:

```text
lockdep: 100 seeds: max 5575 locks, 6014 orders in a seed; 0 findings, 0 excused
```

If a seed's graph reached the detector's cap, later orders went
unrecorded and a cycle through them would be missed; the sweep says so
once, beside the other warnings, whether the seeds failed or not (the
knob: [Large lock graphs](#large-lock-graphs)). The cap alone never
fails a seed. A stale excuse (one that excused nothing) is reported
once per sweep the same way.

## Large lock graphs

The detector caps each run's graphs at 32768 recorded orders
(`Options.LockdepMaxOrders`, `-dst.lockdepmax`): a long run of per-key
locks can otherwise grow the graph without bound. An order costs
about 330 bytes from a shallow stack and about 500 from a 40-frame one
(measured as heap after GC; about 30 more with excuses): its map
entries, the taking task's name and up to 32 program counters. The
bookkeeping is 11 to 17 MB at the cap. The detector holds no lock object (it knows a lock by
a number kept in the lock itself), so locks a request is done with can
be freed while the run goes on; the cap bounds what detection retains,
and nothing else. The two forks measured at 100 seeds (pebble, rosedb)
landed near 18% of the default.

Raise the cap when a sweep's note says a seed reached it and the
workload genuinely takes that many distinct orders. Hitting the cap is
reported, never silent: the seed says so in its own record whether it
found anything or not, and the sweep prints the note once, naming the
knob. The cap alone never fails a seed: reaching it means less was
checked, not that anything was found.