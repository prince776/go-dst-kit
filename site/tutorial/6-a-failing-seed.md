# 6. A failing seed

This chapter tracks down a bug that leaves no clue in the logs. It uses
the failure report, the failure bundle, the `dst explain` and `dst
trace` commands, and a debugger stopped at the failing step. The code is in
[`examples/tutorial/ch6`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch6).

## The bug

The planted bug `NoWriteDeadline` drops chapter 2's per-attempt
deadline for writes:

<<< @/../examples/tutorial/ch6/kv.go#deadline

It looks harmless, because cuts heal and resets make the client retry.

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

No check failed. Instead, the workload finished late. When the recovery
phase ended, `workload1` and `workload3` were still reading from
`kv:7000`, and they finished 1.3s later. A goroutine that never finishes,
because of a deadlock, a leak or a lost wakeup, is reported in the same
way, and the report names what each goroutine is waiting on.

## The bundle and `dst explain`

Every failing seed writes a **bundle**: a directory with the run's
events, goroutine stacks and the timeline of faults. `dst explain` reads
it and says where to look:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ go install github.com/prince776/go-dst-kit/cmd/dst@latest
$ dst explain /var/folders/…/TestPlanted/6
TestPlanted 6 failed: unfinished
  workload goroutines too slow (finished only after the recovery phase: lengthen RecoveryPhase if that's expected):
  workload1: finished ~1.33s after the recovery phase ended (was: read from kv:7000)
  workload3: finished ~1.29s after the recovery phase ended (was: read from kv:7000)
  ...
  at step 23122, 21.33s simulated
  ...

faults active around it:
  none
```

The faults stopped at 10s and the run ended at 20s, so each of these
clients spent the whole recovery phase in one read. It had sent its
`PUT` and was waiting for the reply. So what happened at the other end?

## `dst trace`

`dst trace` lists the bundle's events, filtered by host, goroutine,
kind or time:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ dst trace /var/folders/…/TestPlanted/6 -kind fault | grep -e power -e restart
   18211   5.922345696s  kv         ch6.Serve.func1      fault  inject: kv lost power inside an I/O call; restart in 1.166026866s
   18215   7.088372562s  test       inject/ioloss        fault  inject: restart kv
$ dst trace /var/folders/…/TestPlanted/6 | grep keep-alive
   23042   21.24804248s                                  net    network: keep-alive probe test:40758 -> kv:7000 answered with a reset (the host rebooted)
   23071  21.282345696s                                  net    network: keep-alive probe test:40762 -> kv:7000 answered with a reset (the host rebooted)
```

`kv` lost power at 5.9s while it had requests in hand. Like a real power
cut, it sent no FIN and no reset. A peer notices only when it next sends
something and gets a reset back, and a client that is only reading
never sends. Its kernel eventually does: TCP keep-alive, which Go turns
on for every connection, probes a peer it hasn't heard from for 15
seconds. At 21.2s, 15 seconds after the clients last heard from `kv`,
their probes reached the rebooted host and drew resets, and the clients
retried.

The deadline turned this silence into a retry within a second. Without
it, each power loss at the wrong moment stalls a client for 15 seconds,
or for 154 seconds if the host stays down.

A read without a deadline can also hang for ever, for example when
keep-alive is turned off, or when the peer stays paused (its kernel
still answers every probe). After a write to a host that had already
lost power, the read waits for over 15 minutes. While data is
unacknowledged, the kernel sends no keep-alive probes, and its
retransmission timer gives up only after 949.7s (see [Limits](/limits)).

## Replay and a debugger

When the bundle isn't enough, replay the seed with `-dst.v` to print
every event, or stop a debugger at any step:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ dst debug /var/folders/…/TestPlanted/6 -at 21503
dlv test github.com/prince776/go-dst-kit/examples/tutorial/ch6 -- -test.run '^TestPlanted$' -dst.seed=6 -dst.breakat=21503
```

`-dst.breakat=N` stops at the start of step N, with a
`runtime.Breakpoint`. The run is deterministic, so breakpoints and prints
don't change it.

A failure can also be the test's own fault, for example a check that
promises more than the system does, or a workload no real client would
run. [When a seed
fails](/guides/debugging#_5-is-it-the-system-or-the-test) has the checklist.

## What's missing

[Chapter 7](/tutorial/7-ci-and-guided-exploration) runs the test on
every change, and reaches bugs that a few hundred seeds never do.
