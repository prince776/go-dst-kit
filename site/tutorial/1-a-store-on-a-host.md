# 1. A KV store on a host

Over seven chapters, you'll grow a key-value (KV) store into a replicated
service. You'll test it against crashes, partitions, a flaky dependency
and rare interleavings. This chapter writes the first test and shows the
seed deciding how goroutines interleave. The code is in
[`examples/tutorial/ch1`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch1).

## The program to test: a KV store

`Put` stores a value and returns the key's new version: 1 for the first
write, then one more for each write after it. Every write must get a
version of its own. This is the KV store's production code:

<<< @/../examples/tutorial/ch1/kv.go#store

The store uses two World replacements for the standard library:

- `s.w.Sleep` is the World's `time.Sleep`. Here it stands for the time a
  write takes.
- `dst.Mutex` is the World's `sync.Mutex`.

In production, the World is the real one, so these are exactly
`time.Sleep` and `sync.Mutex`. In a test, the simulation controls them:
the sleep advances a virtual clock, and the scheduler decides which
goroutine gets the lock next.

## The test

The test runs the KV store on a simulated host. Three client goroutines
write the same key five times each, and the test checks that the fifteen
versions returned are 1 to 15, each exactly once.

<<< @/../examples/tutorial/ch1/kv_test.go#test

- `h.Host("kv", ...)` declares a host named `kv`. Its function is the
  host's main function. It creates the KV store, starts the clients with
  `w.Go` (the World's `go` statement), and waits for them.
- The clients wait on a `dst.WaitGroup`, not a `sync.WaitGroup`. This
  code runs inside the simulation, where only one goroutine runs at a
  time. A `sync.WaitGroup` would block the host's goroutine without
  telling the scheduler, so no other goroutine could run and the
  clients would never finish. `dst.WaitGroup` makes the wait go through
  the World, which lets the scheduler run the clients meanwhile.
- `returned` lives in the test, outside the host. It is the test's
  record of what the store promised.
- `h.Final` checks that record once, at the end of the run.

Only one goroutine runs at a time. Whenever it calls the World, for
example to lock or to sleep, the seed picks which goroutine runs next.
Each of the 100 seeds gives one interleaving, and the same seed always
gives the same one.

<!-- recorded: examples/tutorial/ch1 -->
```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20s simulated in 101ms (19788x), 5267 steps
--- PASS: TestStore (0.02s)
```

A simulated `Sleep` only moves a virtual clock. That is why 100 runs of
20 simulated seconds each (the default length of a run) take
milliseconds of real time. A *step* in the summary is one turn of one
goroutine, from when the scheduler picks it until it next calls the
World.

## Breaking it

Now take the lock away. The store has a switch for this mistake, the
planted bug `UnlockedPut`. Each chapter has a `TestPlanted` test that
runs with the bug named in the `KV_PLANT` environment variable turned
on. With `UnlockedPut`, seed 1 fails:

<!-- recorded: examples/tutorial/ch1 -->
```text
$ KV_PLANT=UnlockedPut go test -run TestPlanted -v
seed 1 failed: final check "every write got a version of its own" failed: version 1 was returned 3 times
    faults: none
    ...
    replay: KV_PLANT="${KV_PLANT?}" go test -run '^TestPlanted$' -v github.com/prince776/go-dst-kit/examples/tutorial/ch1 -dst.seed=1 -dst.v
```

All three clients read version 0, then slept while the others ran. With
real goroutines this fails only when the timing happens to line up. Here
the seed picks the timing, so seed 1 fails the same way on every
machine, and the replay command logs every step.

## Keeping the check honest

A check is only useful while it can still catch the bug it is for. A
later change to the store or to the test could make the check miss the
unlocked `Put` without anyone noticing. So the chapter adds a regression
test: it turns the planted bug on and asserts that the check still
catches it.

<<< @/../examples/tutorial/ch1/kv_test.go#planted

`dsttest.Sweep` runs the seeds and returns the report instead of
failing the test. The test then asserts that some seed failed, and that
each one failed by the right check. The test always runs exactly the
100 seeds its options name. Command-line flags such as `-dst.seeds`
change sweeps started by `dsttest.Run`, not by `dsttest.Sweep`.

## What's missing

The clients share the store's process. [Chapter
2](/tutorial/2-the-network) moves them across a network that delays,
drops and cuts messages.
