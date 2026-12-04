# 1. A store on a host

Over seven chapters you'll grow a key-value store into a replicated
service and test it against crashes, partitions, a flaky dependency and
rare interleavings. This chapter writes the first test and shows the
seed deciding how goroutines interleave. The code is in
[`examples/tutorial/ch1`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch1).

## The program to test: a store

`Put` returns a version per key: 1 for the first write, one more for
each after. Every write must get a version of its own.

<<< @/../examples/tutorial/ch1/kv.go#store

`w.Sleep` stands for the time a write takes, and `dst.Mutex` is a
`sync.Mutex` the simulation schedules. In production both are the
standard library's.

## The test

Three goroutines write the same key five times each, and the test checks
that the fifteen versions are 1 to 15, each once.

<<< @/../examples/tutorial/ch1/kv_test.go#test

`h.Host("kv", start)` declares a host whose main process makes the
store, starts the clients with `w.Go`, and waits. `returned` lives
outside the host: the test's record of what the store promised.
`h.Final` checks it at the end.

One goroutine runs at a time, and wherever one waits the seed picks who
runs next. Each of the 100 seeds is one interleaving, the same every
time.

<!-- recorded: examples/tutorial/ch1 -->
```text
$ go test -run TestStore -v
    100 seeds from 1: 33m20s simulated in 17ms (115538x), 5267 steps
--- PASS: TestStore (0.02s)
```

A simulated `Sleep` just moves a virtual clock, so 100 runs of 20
seconds each (the default phases) take milliseconds of real time.

## Breaking it

Take the lock away (the planted bug `UnlockedPut`) and seed 1 fails.
Each chapter's `TestPlanted` runs the bug `KV_PLANT` names:

<!-- recorded: examples/tutorial/ch1 -->
```text
$ KV_PLANT=UnlockedPut go test -run TestPlanted -v
seed 1 failed: final check "every write got a version of its own" failed: version 1 was returned 3 times
    faults: none
    ...
    replay: go test -run '^TestPlanted$' -v github.com/prince776/go-dst-kit/examples/tutorial/ch1 -dst.seed=1 -dst.v
```

All three clients read version 0, then slept while the others ran. Real
goroutines fail this only when timing lines up; here the seed picks the
timing, so seed 1 fails the same way everywhere, and the replay line
logs every step.

A second test asserts the check catches the plant, so a change that
blinds it fails CI. It calls `dsttest.Sweep`, which returns the report
instead of failing the test, and runs the 100 seeds it names whatever
`-dst.seeds` says: the flags shape `Run`, the test's sweep.

<<< @/../examples/tutorial/ch1/kv_test.go#planted

## What's missing

The clients share the store's process. [Chapter
2](/tutorial/2-the-network) moves them across a network that delays,
drops and cuts.
