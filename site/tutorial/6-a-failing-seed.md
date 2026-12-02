# 6. A failing seed

Chapter 5's replay told its story because the code already logged the
one thing that mattered. This chapter plants a bug that leaves no such
clue, and tracks it down with the tools a failing seed comes with: the
report, the bundle, `dst explain`, `dst trace`, the replay, and a
debugger stopped at the failing step. The code is in
[`examples/tutorial/ch6`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch6).

## The bug

The client sets a deadline on each attempt, and chapter 2 said why: over
a cut link nothing arrives and nothing fails. `NoWriteDeadline` drops it
for writes:

<<< @/../examples/tutorial/ch6/kv.go#deadline

It looks harmless. Cuts heal, and what they held arrives; resets fail
the attempt, and the client retries.

## The report

The first seed fails anyway:

```text
$ KV_PLANT=NoWriteDeadline go test -run TestPlanted -v
    seed 1 failed: workload goroutines stuck (deadlock, leak or lost liveness: still blocked after a further recovery phase):
          workload1: read from kv:7000
        ...
        replay: go test -run '^TestPlanted$' -v github.com/prince776/go-dst-kit/examples/tutorial/ch6 -dst.seed=1 -dst.v
        bundle: /var/folders/…/dst-bundles/github.com_prince776_go-dst-kit_examples_tutorial_ch6/TestPlanted/1 (dst explain …)
```

No check failed. The workload did not finish: chapter 2's rule that
every workload goroutine returns by the end of the recovery phase. The
runner gave the system one more fault-free recovery phase, and the first
client, `workload1`, was still blocked, reading from `kv:7000`. A
deadlock, a leak or a lost wakeup all look like this, so the report
names what each stuck goroutine waits on.

## The bundle and `dst explain`

Every failing seed writes a **bundle**: the run's events, the goroutines'
stacks at the failure, and its fault timeline, in one directory. `dst
explain` reads it and says where to look:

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
  1. examples/tutorial/ch6/kv.go:360  ch6.(*Client).try  (where workload1 waits)
  2. examples/tutorial/ch6/kv.go:258  ch6.ServeReplica  (where kv2.main waits)
```

Line 360 is the `ReadString`: the client sent its `PUT` and is waiting
for a reply that never comes. The question is what happened to the
other end.

## `dst trace`

`dst trace` filters the bundle's events by host, goroutine, kind or
time. The faults:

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

`kv` lost power three times, and that is the whole story. A machine that
loses power sends nothing: no FIN, no reset, as with a real power cut.
Its peers learn it's gone only when they send it something after it
comes back, and get a reset. A client that has sent its request and only
reads never sends again, so it waits forever. The deadline was what
turned that silence into an error and a retry.

## Replay and a debugger

The bundle answered this one. When it doesn't, the replay line reruns
the seed with every event printed (`-dst.v`), and `dst debug` gives the
command that stops a debugger at any step:

```text
$ dst debug /var/folders/…/TestPlanted/1 -at 13295
dlv test github.com/prince776/go-dst-kit/examples/tutorial/ch6 -- -test.run '^TestPlanted$' -dst.seed=1 -dst.breakat=13295
```

`-dst.breakat=N` stops the run in the debugger at the start of step N
(a `runtime.Breakpoint`), with every goroutine where the seed put it. Because the run is deterministic, a
breakpoint, a print statement or a slower machine doesn't change what
happens.

Before calling a failure a bug, also rule out the harness: a check that
promises more than the system does, or a workload no real client would
run. [When a seed fails](/guides/debugging) has that checklist, and what
to do when a seed runs differently twice.

## What's missing

Each chapter so far found its bug within a few seeds, on a developer's
machine. A real project needs this to run on every change, cover more
histories over time, and reach the bugs a few hundred seeds never do.
[Chapter 7](/tutorial/7-ci-and-guided-exploration) sets that up.
