# 6. A failing seed

This chapter tracks down a bug that leaves no clue in the logs. It uses
the failure report, the failure bundle, a watch, the `dst explain` and `dst
trace` commands at moments of the run, and a debugger that goes back to
them. The code is in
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
        replay: KV_PLANT="${KV_PLANT?}" go test -run '^TestPlanted$' -v github.com/prince776/go-dst-kit/examples/tutorial/ch6 -dst.seed=6 -dst.v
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

## A watch

The test follows one number through the run. A **watch** is a function
that returns a value, and the run logs each change of it:

<<< @/../examples/tutorial/ch6/kv_test.go#watch

Here it is the number of requests that have waited over a second. `dst
trace` lists its changes, in simulated time:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ dst trace /var/folders/…/TestPlanted/6 -kind watch
   15927   5.299459746s  kv         ch6.Serve.func1      watch  requests waiting over 1s: 0 -> 3
   15965   5.316367338s  test       workload2            watch  requests waiting over 1s: 3 -> 2
   15981   5.322078331s  test       workload3            watch  requests waiting over 1s: 2 -> 1
   16015   5.331410987s  test       workload1            watch  requests waiting over 1s: 1 -> 0
   18214   6.948508403s  test       workload2            watch  requests waiting over 1s: 0 -> 3
   18408    9.02343202s  test       workload2            watch  requests waiting over 1s: 3 -> 2
   23068   21.27432061s  test       workload3            watch  requests waiting over 1s: 2 -> 1
   23117  21.310847542s  test       workload1            watch  requests waiting over 1s: 1 -> 0
```

Three requests had waited a second by 5.3s, and all three finished
within 40 ms of each other. The count went up again at 6.9s, and two of
those requests stayed stuck until 21s. What was different at 6.9s?

## A moment: `dst explain`

A **moment** names a point in the run by what happened: a watch's change,
a fault, a log line, a time. `dst explain` takes one, and runs the seed
again to show the cluster at that point. The fifth change of the watch is
the one at step 18214. It runs the test again, so set `KV_PLANT` as for
the replay:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ KV_PLANT=NoWriteDeadline dst explain /var/folders/…/TestPlanted/6 'watch "requests waiting over 1s" #5'
TestPlanted 6 at step 18215, 7.088372562s simulated
  just after watch "requests waiting over 1s" changed (#5) in step 18214: 0 -> 3   [moment: watch "requests waiting over 1s" #5]
  step 18215, which starts here, is taken by test/inject/ioloss#1290
  ...

faults active:
  down kv since 5.922345696s (disk.power-loss-in-io, call fault 4)

test:
  ...
  test/workload1#4, workload3#6 [waiting] read from kv:7000
      last woken by the listener on kv:7000 (opened at step 24 by kv/kv.main#2) answering
      ch6.(*Client).try (kv.go:362)
      ch6.(*Client).Put (kv.go:340)
      ch6_test.TestPlanted.setup.func1.4 (kv_test.go:66)
  test/workload2#5 [waiting] dial kv:7000 on dst.Cond#2471
  ...

watches:
  requests waiting over 1s = 3
```

`kv` has been down since 5.9s: the disk lost power in the middle of an
I/O call. Two clients are in a read from `kv:7000`, and the third has
started to dial it. Each goroutine shows what woke it last. The two
readers were last woken when `kv`'s listener answered their dial, before
the power loss, so nothing wakes them until the host answers again. Their `PUT`s went to a
host that is now gone.

## `dst trace`

`dst trace` lists the bundle's events, filtered by host, goroutine,
kind or time:

<!-- recorded: examples/tutorial/ch6 -->
```text
$ dst trace /var/folders/…/TestPlanted/6 -kind fault | grep -e power -e restart
   18211   5.922345696s  kv         ch6.Serve.func1      fault  inject: kv lost power inside an I/O call; restart in 1.166026866s
   18215   7.088372562s  test       inject/ioloss        fault  inject: restart kv
$ dst trace /var/folders/…/TestPlanted/6 | grep keep-alive
   23042   21.24804248s                                  net    keep-alive probe test:40758 -> kv:7000 answered with a reset (the host rebooted)
   23071  21.282345696s                                  net    keep-alive probe test:40762 -> kv:7000 answered with a reset (the host rebooted)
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

## A debugger at a moment

When the bundle isn't enough, stop a debugger in the run. `dst debug`
takes a moment too, and needs [Delve](https://github.com/go-delve/delve).
The failure is the default. From there, `goto` replays to another
moment, here the first keep-alive probe that drew a reset:

<!-- session: captured from dst debug on this seed. It needs Delve, which the docs job doesn't have, so checksamples doesn't rerun it. -->
```text
$ KV_PLANT=NoWriteDeadline dst debug /var/folders/…/TestPlanted/6
...
(dlv) goto mark "keep-alive probe drew a reset"
step 23043, 21.24804248s simulated
moment mark "keep-alive probe drew a reset": marker "keep-alive probe drew a reset" #1 reached in step 23042
just before test/workload3#6 runs (on test)
  last woken by a reset of ...
recent events:
  step 23042 21.24804248s   net: keep-alive probe test:40758 -> kv:7000 answered with a reset (the host rebooted)
  step 23042 21.24804248s   mark: keep-alive probe drew a reset #1
where the goroutine waits:
  ch6.(*Client).try (kv.go:362)
  ch6.(*Client).Put (kv.go:340)
  ch6_test.setup.func1.4 (kv_test.go:66)
> github.com/prince776/go-dst-kit/examples/tutorial/ch6.(*Client).try() ./kv.go:362 (PC: 0x1047ef348)
Frame 0: ./kv.go:362 (PC: 1047ef348)
   359:		if _, err := fmt.Fprintf(conn, "PUT %s %s %s\n", id, key, val); err != nil {
   360:			return 0, err
   361:		}
=> 362:		reply, err := bufio.NewReader(conn).ReadString('\n') // workload1 waits here
   363:		// #endregion deadline
```

The stop is in the client's code: the read with no deadline, at the
moment the first reset arrives and wakes it. `where` prints this summary
again, `watches` prints the watch's value and changes, and `goroutines -l`
names each simulated goroutine (`test/workload3#6`). The run is
deterministic, so breakpoints and prints don't change it, and a `goto`
back to an earlier moment plays the same steps again. [Time-travel
debugging](/guides/time-travel) has the rest, including VS Code.

`dst debug DIR -print` prints the plain `dlv test` command, and
`-dst.v` replays a seed with every event printed.

## When did it become certain? `dst why`

`dst why DIR` forks the run at steps, with fresh randomness from each,
and finds the steps after which every future fails the same way. For this
seed it is steps 18199-18220, and in them step 18211: `kv` loses power
inside a disk call while the clients wait on it with no deadline. It also
drops the run's numbered faults to find the ones the failure needs: here
only that power loss (`call fault 4`), not the link cuts. Then it tries
single changes, one at a time, with everything else kept: leaving that
power loss out avoids the failure (the seed passes, and 29 of 32 futures
forked after the change pass). It tried 64 of the 645 single changes in
its range, and none of the 61 swaps among them, another goroutine taking
a step instead, avoids it. [Why did it fail?](/guides/time-travel#why-did-it-fail)
shows the whole output.

A failure can also be the test's own fault, for example a check that
promises more than the system does, or a workload no real client would
run. [When a seed
fails](/guides/debugging#_5-is-it-the-system-or-the-test) has the checklist.

## What's missing

[Chapter 7](/tutorial/7-ci-and-guided-exploration) runs the test on
every change, and reaches bugs that a few hundred seeds never do.
