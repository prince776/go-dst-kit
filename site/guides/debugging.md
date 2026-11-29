# When a seed fails

A failure in a simulation is the best kind of failure: it happens the
same way every time you ask. This page is the routine for turning one
into an understood bug.

## 1. Read the report

```text
seed 2891 failed: final check "converged" failed: db2 is missing key k17
    faults: crash every ~672ms (down ~480ms), partition every ~2.7s (for ~2.9s, one-way false),
            disk{ordered false, torn 0.22, power-loss-in-io 0.0018}, ...
    trace: 9b1f0c2e4d7a6b35
    replay: go test -run '^TestStore$' -dst.seed=2891 -dst.v
```

It tells you which promise broke, and the seed's fault mix. The mix is
already a clue: a failure that only occurs with `ordered false` is about
write ordering, one with `unordered dirs true` about directory
durability.

With `KeepGoing`, a sweep reports every failing seed. Group them by which
check failed, and by direction where there is one (credited more than
paid, or less). Each group is usually one bug, and its first seed is the
one to trace.

## 2. Replay with the event log

```sh
go test -run '^TestStore$' -dst.seed=2891 -dst.v
```

prints every scheduling decision, crash, partition, restart and lost
write, with simulated timestamps. Add `w.Logf` calls in your code to see
your own state in the same log. They print only in verbose replay. The
seed fails the same way every time, so a debugger or extra logging
doesn't make the bug go away.

A failure found by guided exploration is a **path**, not a seed:
`9014/@3783:6272193282253205629!` is seed 9014, forked at step 3783 with
a new seed, `!` marking that the fork injected a fault. Replay it with
`-dst.path='...'`.

## 3. If it's stuck, ask what it's waiting for

Liveness failures ("the workload didn't finish", "no leader after the
faults ended") are about what *didn't* happen. Ask each machine what its
goroutines are blocked on:

```go
for _, g := range m.Waiting() {
	t.Log(g) // "raft.(*Raft).runLeader.func3: select", "replicate: dial n0:7000", ...
}
```

On raft, a follower that never caught up was explained by its leader's
goroutines: the replication goroutine kept re-dialing the follower,
27,593 times in one run, sending the same snapshot forever.

## 4. Is it the system, or the harness?

Before calling it a bug, rule out your own test:

- **Does the check promise more than the system does?** Read the
  documented guarantee. See [Promise only what the system
  promises](/guides/checks#promise-only-what-the-system-promises).
- **Did the harness create the situation?** A workload that does
  something no real client would, or an operator that races the fault
  injector.
- **Is a fault outside the system's contract?** Silent disk corruption is
  only fair to a system that checksums its data.

Then look for a smaller version of the failure. `experimental/shrink`
switches fault classes off and drops single fault events while the run
still fails the same way, which tells you which few faults the failure
actually needs.

## 5. A seed that runs differently twice

A report looks like this:

```text
seed 7 is nondeterministic: runs diverged by step ~0 (pass vs fail). Something outside
the World decides behaviour: a raw goroutine, time.Now, math/rand, map iteration order,
or a pointer used as a key.
  first difference at step 4, in the scheduling decisions, the time (the code just
  before it decided something the seed didn't):
    run A at 1ms: ran peer.sync (resuming at app.(*Peer).broadcast:57); before it: ...
    run B at 5ms: ran peer.sync (resuming at app.(*Peer).broadcast:57); before it: ...
```

Something outside the World decided behaviour. The report names the first
step where two runs differ, says whether the scheduling decisions, the
code that ran, the random draws or the time differed, and names the code
that ran just before. The usual causes, roughly in order of frequency:

1. **Map iteration order** deciding what happens next. Sort the keys.
2. **A real clock or real randomness**: a `time.Now` or `math/rand`
   the migration missed, often passed as a function value.
3. **A goroutine the World didn't start**, so `dst.Current()` there is the
   real World.
4. **A shared `sync.Pool`** or other package-level state carrying data
   between seeds.
5. **Memory reuse**: code reading a buffer after releasing it, where the
   contents depend on what the allocator did. On pebble, this showed as
   two runs with the same schedule and the same draws reading different
   data.

## 6. Keep it fixed

A seed reproduces its bug only until the code changes, the fix included.
So once you understand a failure, write a small, ordinary test of the
exact scenario the trace showed. It should fail with the fix reverted.
Keep the sweep that found it too. And before trusting the fix, [hunt
wide](/guides/proving-checks#validating-a-fix-hunt-wide).

Next: [Finding rare bugs](/guides/guided-exploration).
