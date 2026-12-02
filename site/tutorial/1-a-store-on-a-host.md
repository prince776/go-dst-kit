# 1. A store on a host

Over seven chapters you'll take a small key-value store from one host to
a replicated service, and test it against crashes, partitions, a flaky
dependency and rare interleavings. Each chapter adds one capability and
the API for it. This one writes the first test, puts the store on a
host, and shows the seed deciding how goroutines interleave. The code is
in [`examples/tutorial/ch1`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch1).

## The store

Each key has a version: `Put` returns 1 for the key's first write and
one more for each write after. The store promises that every write gets
a version of its own.

<<< @/../examples/tutorial/ch1/kv.go#store

Two types come from `dst`. The `*dst.World` is what the store waits and
chooses through: here only `Sleep`, which stands for the time writing a
value takes. The `dst.Mutex` is `sync.Mutex`, except that a simulation
schedules it. In production the store gets the real World, and both are
the standard library's own.

## The test

The test runs the store on a host, lets three goroutines write the same
key five times each, and checks that the fifteen versions they got back
are 1 to 15, each once.

<<< @/../examples/tutorial/ch1/kv_test.go#test

`h.Host("kv", start)` declares a host named kv. Its function is the
host's main process: it makes the store, starts the clients with `w.Go`,
and waits for them. The `returned` map is declared outside the host, so
it belongs to the test rather than to the system: it's the test's record
of what the store promised. `h.Final` is the check, run once the run is
over.

`Seeds: 100` runs the test a hundred times. The simulation runs one
goroutine at a time, and wherever one waits (in `Sleep`, on the lock)
the seed picks which runs next. Each seed is one interleaving, and the
same seed is the same interleaving every time.

```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20s simulated in 17ms (115538x), 5267 steps
--- PASS: TestStore (0.02s)
```

Thirty-three minutes of simulated time in 17 milliseconds: a `Sleep` in
a simulation advances a virtual clock and costs nothing, and each run
lasts the default fault and recovery phases, 20 seconds.

## Breaking it

Take the lock away and the first seed fails. The store's `Bugs` plant
exactly that mistake (`UnlockedPut`), and each chapter's `TestPlanted`
runs the test with the bug `KV_PLANT` names:

```text
$ KV_PLANT=UnlockedPut go test -run TestPlanted -v
seed 1 failed: final check "every write got a version of its own" failed: version 1 was returned 3 times
    faults: none
    ...
    replay: go test -run '^TestPlanted$' -v github.com/prince776/go-dst-kit/examples/tutorial/ch1 -dst.seed=1 -dst.v
```

All three clients read version 0, then each slept writing its value,
and the scheduler ran the others in between. An ordinary test with real
goroutines finds this only when the timing happens to line up; here the
seed chooses the timing, so seed 1 fails the same way on every run and
on every machine. The replay line reruns it with a log of every
goroutine's steps.

A planted bug is also how you keep a check honest. The chapter's second
test asserts that the check catches it, so a later change that blinds
the check fails CI:

<<< @/../examples/tutorial/ch1/kv_test.go#planted

## What's missing

The store lives and dies with its one host, and its clients share its
process. Real clients are elsewhere, on a network that delays, drops
and cuts their messages. [Chapter 2](/tutorial/2-the-network) moves the
clients off the store's host and makes them reach it over the simulated
network.
