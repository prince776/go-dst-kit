# 6. A failing seed

This chapter tracks down a bug that leaves no log clue, with the report,
the bundle, `dst explain`, `dst trace`, and a debugger stopped at the
failing step. The code is in
[`examples/tutorial/ch6`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch6).

## The bug

`NoWriteDeadline` drops chapter 2's per-attempt deadline for writes:

<<< @/../examples/tutorial/ch6/kv.go#deadline

It looks harmless: cuts heal, and resets make the client retry.

## The report

Seed 1 fails anyway:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ KV_PLANT=NoWriteDeadline go test -run TestPlanted -v
    seed 1 failed: workload goroutines stuck (deadlock, leak or lost liveness: still blocked after a further recovery phase):
          workload1: read from kv:7000
        ...
        replay: go test -run '^TestPlanted$' -v github.com/prince776/go-dst-kit/examples/tutorial/ch6 -dst.seed=1 -dst.v
        bundle: /var/folders/…/dst-bundles/github.com_prince776_go-dst-kit_examples_tutorial_ch6/TestPlanted/1 (dst explain …)
```

No check failed: the workload didn't finish. After an extra fault-free
recovery phase, `workload1` was still reading from `kv:7000`. Deadlocks,
leaks and lost wakeups all look like this, so the report names what each
stuck goroutine waits on.

## The bundle and `dst explain`

Every failing seed writes a **bundle** of events, stacks and the fault
timeline. `dst explain` says where to look:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ go install github.com/prince776/go-dst-kit/cmd/dst@latest
$ dst explain /var/folders/…/TestPlanted/1
TestPlanted 1 failed: stuck
  workload goroutines stuck (deadlock, leak or lost liveness: still blocked after a further recovery phase):
  workload1: read from kv:7000
  at step 13295, 30s simulated
  ...

goroutines involved:
  workload1 on test: stuck: read from kv:7000
  main on test: took the failing step
  ...

look first:
  1. examples/tutorial/ch6/kv.go:363  ch6.(*Client).try  (where workload1 waits)
  2. examples/tutorial/ch6/kv.go:261  ch6.ServeReplica  (where kv2.main waits)
```

Line 363 is the `ReadString`: the client sent its `PUT` and waits for a
reply. What happened to the other end?

## `dst trace`

`dst trace` filters events by host, goroutine, kind or time:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ dst trace /var/folders/…/TestPlanted/1 -kind fault | grep 'power o'
    4370   4.081711318s  test       main                 fault  inject: power off kv
    4371   5.118755069s  test       main                 fault  inject: power on kv
    4388   5.290048704s  test       main                 fault  inject: power off kv2
    4389   5.565141784s  test       main                 fault  inject: power on kv2
    4395   6.752965815s  test       main                 fault  inject: power off kv
    4398   7.385320245s  test       main                 fault  inject: power on kv
    4791   9.106615102s  test       main                 fault  inject: power off kv
    4797   9.388800824s  test       main                 fault  inject: power on kv
```

`kv` lost power three times, and like a real power cut sent no FIN or
reset. Peers notice only when they next send and get a reset. A client
that only reads never sends, so it waits forever. The deadline turned
that silence into a retry.

## Replay and a debugger

When the bundle isn't enough, replay with `-dst.v` to print every event,
or stop a debugger at any step:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ dst debug /var/folders/…/TestPlanted/1 -at 13295
dlv test github.com/prince776/go-dst-kit/examples/tutorial/ch6 -- -test.run '^TestPlanted$' -dst.seed=1 -dst.breakat=13295
```

`-dst.breakat=N` stops at the start of step N (a `runtime.Breakpoint`).
The run is deterministic, so breakpoints and prints don't change it.

Before calling it a bug, rule out the harness: a check that promises too
much, or a workload no client would run. [When a seed
fails](/guides/debugging) has the checklist.

## What's missing

[Chapter 7](/tutorial/7-ci-and-guided-exploration) runs this on every
change, and reaches bugs a few hundred seeds never do.
