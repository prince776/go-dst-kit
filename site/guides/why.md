# Why did it fail? dst why

The log of a failing seed holds many faults and thousands of steps. Most of
them have nothing to do with the bug. Which ones do?

**`dst why`** finds out by trying. It runs the seed again hundreds of times,
each time with something changed, and sees which changes make the failure go
away. It answers three questions:

1. When did the failure become certain?
2. Which faults does it need?
3. What single change avoids it?

It is part of [time-travel debugging](/guides/time-travel), and experimental
too.

## An example

In [chapter 6](/tutorial/6-a-failing-seed) of the tutorial, clients wait on
a store with no deadline, and seed 6 gets stuck. Give `dst why` the bundle
that the seed wrote:

<!-- recorded: examples/tutorial/ch6 | KV_PLANT=NoWriteDeadline go test -run '^TestPlanted$' -dst.corpus=false -->
```text
$ KV_PLANT=NoWriteDeadline dst why /var/folders/…/TestPlanted/6
TestPlanted 6 failed at step 23122: workload goroutines too slow (finished only after the recovery phase: lengthen RecoveryPhase if that's expected):
the same way: kind unfinished, Signature "workload goroutines too slow (finished only after the recovery phase: lengthen RecoveryPhase if that's expected):"

When it became certain: at each step, 16 futures (the run up to it, then fresh randomness)
      step  same way  pass other
         0  2 of 16     14     0  ##
      1445  3 of 16     13     0  ###
...
     17341  0 of 16     16     0
     18063  0 of 16     16     0
     18153  3 of 16     13     0  ###
>    18198  4 of 16     12     0  #####
>    18220  16 of 16     0     0  ####################
     18243  16 of 16     0     0  ####################
...
     23121  16 of 16     0     0  ####################
from the start (step 0, only the configuration kept), 2 of 16 futures fail this way

certain after steps 18199-18220: 4 of 16 the same way at step 18198, 16 of 16 at step 18220
in steps 18199-18220:
     18201    5.91952306s  kv         kv.main              sched  spawn kv/ch6.Serve.func1#1289
     18211   5.922345696s  kv         ch6.Serve.func1      fault  inject: call fault 4 at 5.922345696s: disk.power-loss-in-io on kv/root
     18211   5.922345696s  kv         ch6.Serve.func1      disk   power loss at disk kv/root inside an I/O call
...
     18215   7.088372562s  test       inject/ioloss        fault  inject: restart kv
...
look there: KV_PLANT="${KV_PLANT?}" dst explain … 18220; KV_PLANT="${KV_PLANT?}" dst debug … 18199

What it needs (11 runs):
  1 of its 8 numbered faults (some only took effect once others were dropped); with the other 7 dropped it still fails the same way, and dropping one of these too doesn't:
    call fault 4: disk.power-loss-in-io at 5.922s, step 18211 (dst explain … 'fault c4')
  replay it with only those: -dst.path='6~1,2,3,c1,c2,c3,c5'
  its fault points (dst.Inject, Buggify, dst.Call points: index.add) fired 52 times; dst why can't drop those yet, so it can't say whether the failure needs them
  per-call faults switched off by class (weaker: it moves every later draw):
    without link.reset: fails the same way
    without disk.power-loss-in-io: passes

What single change avoids it (steps 18199-23122, rise, then on to the failure (PCT): 645 single changes in them, tried the first 64: drops, then swaps where the curve rose most; -trials 645 for all; 129 runs):
  avoids it: without call fault 4 (disk.power-loss-in-io, step 18211)
      futures that fail this way: 3 of 32 with the change, 32 of 32 as it was (with the fault firing)
      replay: -dst.path='6~c4'
  fails the same way without fault event 2 (link.cut, step 18376)
  fails the same way without fault event 3 (link.cut, step 18381)
  61 swaps fail the same way

509 runs in …
```

The answer is in there three times over: **`kv` lost power inside a disk
call at step 18211.** The next sections read the three parts.

## When it became certain

Take the run up to some step, then let it go on with fresh randomness. Do
that 16 times. If the failure isn't decided yet, few of these **futures**
fail. If it is, all of them do.

Each row of the first table is a step and its 16 futures. Up to step 18198,
at most 4 in 16 fail. From step 18220 on, all 16 do. So whatever decided the
failure happened in the steps between, the **window**, which the rows marked
`>` show. The window's events are listed below the table, and the power loss
is among them.

The `look there` line has the commands to go to either end of the window.

A future counts only if it fails **the same way**: the same kind of failure,
of the same check. Others are counted under `other`.

## What it needs

`dst why` leaves faults out, one by one, and keeps each out if the seed
still fails without it. What remains is what the failure needs.

Here that is one fault of eight, call fault 4: the power loss. The link cuts
in the log are noise. The `-dst.path=` it prints replays the seed with only
the needed faults, which is easier to read and to debug.

Leaving a fault out changes what happens after it, so a fault can appear
that the seed's own run didn't have. `dst why` tries those too, and says so.

Faults from your own [fault points](/guides/custom-faults) (`dst.Inject`,
`dst.Call`, `Buggify`) can't be left out yet. It says how many fired.

## What single change avoids it

The last part changes one thing in the window and keeps every other random
choice as it was. The change is either a fault left out, or a **swap**:
another goroutine runs at some step.

Here, leaving out call fault 4 avoids the failure. None of the 61 swaps it
tried does, so in those the order of goroutines isn't the problem.

For an ordering bug it is the other way round. In the example
`examples/mistakes/workerpool`, each worker calls `wg.Add(1)` itself, so
`wg.Wait()` can return before a worker has started:

<!-- recorded: examples/mistakes/workerpool | WP_PLANT=AddInWorker go test -run '^TestPlanted$' -dst.corpus=false -dst.first=213 -->
```text
$ WP_PLANT=AddInWorker dst why /var/folders/…/TestPlanted/213
TestPlanted 213 failed at step 886: result 0 is 0, want 400
...
certain after steps 858-885: 2 of 16 the same way at step 857, 16 of 16 at step 885
...
What single change avoids it (steps 858-885, rise: 29 single changes, all tried; 206 runs):
  avoids it: at step 880 test/workerpool.Map.func1#53 runs instead of test/workerpool.Map.func3#55
      test/workerpool.Map.func1#53 was at go workerpool.Map.func1
      test/workerpool.Map.func3#55 was at go workerpool.Map.func3 and ran to workerpool.Map.func3:96
      futures that fail this way: 1 of 32 with the change, 17 of 32 as it was (the original pick)
      replay: -dst.path='213/@880="test/workerpool.Map.func1#53"'
  passes on this path only (4: futures fail about as often with the change as without it):
...
    at step 879 test/workerpool.Map.func2#54 runs instead of test/workload3#5 (futures that fail: 6 of 16 with the change, 4 of 16 as it was; -dst.path='213/@879="test/workerpool.Map.func2#54"')
...
  24 swaps fail the same way
```

At step 880, running the worker (`Map.func1`) instead of the goroutine that
waits for the group (`Map.func3`) avoids the failure. That pair is the bug.

A changed run can also pass by luck. So `dst why` forks more futures after
the change and counts how many still fail. "**Avoids it**" means far fewer
do: 1 of 32 here, against 17 of 32. "**Passes on this path only**" means the
futures fail about as often as before, so the change isn't the reason.

If it tried every change and none helped, the failure **needs more than one
change**.

## Other answers you can get

- **Certain from the start.** Almost every run with this seed's settings
  fails, so no moment decided it. Look at the setup, or for a bug that any
  run hits.
- **Never certain.** The failure took luck up to its last step. It is a
  rare seed.
- **Not stable across futures.** The share that fails rises and falls again,
  so take the window as a hint only.
- **Not the cause.** A fault fired in the window, but the failure doesn't
  need it.

[Each answer in detail](/reference/time-travel#dst-why-in-detail)

## How long it takes

`dst why` makes hundreds of runs as long as the seed's: 5 to 8 seconds for
chapter 6 on 8 cores, minutes for a seed of 10 million steps. It shows its
progress, stops after 3 minutes, and prints what it has with the command to
go on.

For a slow seed, ask for less:

| Flag | Effect |
|---|---|
| `-when-only` | only the first question |
| `-k 8` | 8 futures a step instead of 16: faster, rougher |
| `-trials 16` | fewer single changes (64 by default) |
| `-wall 10m` | more time |

[All the flags](/reference/time-travel#flags-of-dst-why)

Like the other time-travel commands, it needs the same code and the same
environment variables as the run that failed, and
[refuses](/guides/time-travel#when-it-refuses) when they differ.

Next: [Finding rare bugs](/guides/guided-exploration).
