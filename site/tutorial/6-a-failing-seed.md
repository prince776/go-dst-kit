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

Seed 6 fails anyway:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ KV_PLANT=NoWriteDeadline go test -run TestPlanted -v
    seed 6 failed: workload goroutines too slow (finished only after the recovery phase: lengthen RecoveryPhase if that's expected):
          workload1: finished ~1.33s after the recovery phase ended (was: read from kv:7000)
          workload3: finished ~1.29s after the recovery phase ended (was: read from kv:7000)
        ...
        replay: go test -run '^TestPlanted$' -v github.com/prince776/go-dst-kit/examples/tutorial/ch6 -dst.seed=6 -dst.v
        bundle: /var/folders/…/dst-bundles/github.com_prince776_go-dst-kit_examples_tutorial_ch6/TestPlanted/6 (dst explain …)
```

No check failed: the workload finished late. When the fault-free
recovery phase ended, `workload1` and `workload3` were still reading
from `kv:7000`, and they finished 1.3s later. A goroutine that never finishes (a deadlock, a
leak, a lost wakeup) is reported the same way, as stuck, so the report
names what each one waits on.

## The bundle and `dst explain`

Every failing seed writes a **bundle** of events, stacks and the fault
timeline. `dst explain` says where to look:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ go install github.com/prince776/go-dst-kit/cmd/dst@latest
$ dst explain /var/folders/…/TestPlanted/6
TestPlanted 6 failed: unfinished
  workload goroutines too slow (finished only after the recovery phase: lengthen RecoveryPhase if that's expected):
  workload1: finished ~1.33s after the recovery phase ended (was: read from kv:7000)
  workload3: finished ~1.29s after the recovery phase ended (was: read from kv:7000)
  ...
  at step 21503, 21.33s simulated
  ...

faults active around it:
  none
```

The faults stopped at 10s and the run ended at 20s, so each client spent
the whole recovery phase in one read: it had sent its `PUT` and was
waiting for the reply. What happened to the other end?

## `dst trace`

`dst trace` filters events by host, goroutine, kind or time:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ dst trace /var/folders/…/TestPlanted/6 -kind fault | grep -e power -e restart
   16720   5.922345696s  kv         ch6.Serve.func1      fault  inject: kv lost power inside an I/O call; restart in 1.166026866s
   16724   7.088372562s  test       inject/ioloss        fault  inject: restart kv
$ dst trace /var/folders/…/TestPlanted/6 | grep keep-alive
   21431   21.24804248s                                  net    network: keep-alive probe test:40758 -> kv:7000 answered with a reset (the host rebooted)
   21456  21.282345696s                                  net    network: keep-alive probe test:40762 -> kv:7000 answered with a reset (the host rebooted)
```

`kv` lost power at 5.9s with requests in hand, and like a real power cut
sent no FIN or reset. Peers notice only when they next send and get a
reset. A client that only reads never sends. Its kernel does, in the
end: TCP keep-alive, which Go turns on for every connection, probes a
peer it hasn't heard from for 15 seconds. At 21.2s, 15 seconds after the
clients last heard from `kv`, their probes reached the rebooted host,
drew resets, and the clients retried. The deadline turned the silence
into a retry within a second; without it each power loss at the wrong
moment stalls a client for 15 seconds, and for 154 if the host stays
down.

A read without a deadline can still hang for ever: with keep-alive
turned off, or against a peer that stays paused (its kernel answers every
probe). After a write to a host that had already lost power it waits
for over 15 minutes: with data unacknowledged the kernel sends no
probes, and its retransmission timer gives up only after 949.7s (see
[Limits](/limits)).

## Replay and a debugger

When the bundle isn't enough, replay with `-dst.v` to print every event,
or stop a debugger at any step:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ dst debug /var/folders/…/TestPlanted/6 -at 21909
dlv test github.com/prince776/go-dst-kit/examples/tutorial/ch6 -- -test.run '^TestPlanted$' -dst.seed=6 -dst.breakat=21909
```

`-dst.breakat=N` stops at the start of step N (a `runtime.Breakpoint`).
The run is deterministic, so breakpoints and prints don't change it.

A failure can also be the test's own: a check that promises too much,
or a workload no client would run. [When a seed
fails](/guides/debugging#_5-is-it-the-system-or-the-test) has the checklist.

## What's missing

[Chapter 7](/tutorial/7-ci-and-guided-exploration) runs this on every
change, and reaches bugs a few hundred seeds never do.
