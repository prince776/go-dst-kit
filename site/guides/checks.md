# Checks that mean something

You need this when you're deciding what a test asserts, or when a
failure turns out to be the check's fault rather than the system's.

A simulation finds bugs only through its checks. A check too weak lets
bugs through. A check too strong reports bugs that aren't there, and
those cost more than they look: in one round of the raft adoption, two
of the three new failures first blamed on raft were the harness's own
checks promising more than raft does. This page is about writing checks
that are exactly as strong as the system's contract.

## The four kinds

<<< @/snippets/reference/reference_test.go#checks

**`Always`** runs between scheduling steps, so it sees the system at
every instant. It may read your servers' fields without locks, but it
must not use the World (no sleeps, channels or `dst.Mutex`). It runs
after every step, so keep it cheap.

**`Final`** runs once, after the workload has finished and the faults
have stopped. It may use the World: query servers, or crash a host
and read what its disk kept (`m.Crash()`, then `m.World().FS()`).

**`Failf`** is for checks the workload makes as it goes, like the
quickstart's. Prefer `Always` or `Final` when the check has a name worth
keeping, though, because [planted-bug proofs](/guides/proving-checks)
match failures to checks by name.

**`Sometimes`** counts a behaviour, and **`Expect`** fails the sweep if
some behaviour never happened in any seed. Coverage checks keep a test
from quietly testing nothing. A workload that stops writing, or a fault
class that never fires, would otherwise pass forever.

## Write checks that stay true under faults

A step-by-step check ("after GC, the deleted items are gone") holds only
if the GC finished, and under faults it may not have. Split every check
in two:

- **Always true**, even mid-operation or right after a crash: no
  acknowledged data lost, no dangling reference, at most one leader per
  term. These go in `Always`.
- **True once an operation completes**: reclaimed items are gone, counts
  match. Check these only when the system's *durable record* says the
  operation completed, not when a call returned nil. A call can fail after
  completing (a lost reply) or return before its result is durable.

In the quiet recovery phase every operation completes, so a final pass
there can apply every check.

## Promise only what the system promises

This is the hard part. A check encodes your belief about the contract,
and the simulation is very good at finding where that belief is wrong.

Two examples from hashicorp/raft:

- The check "every leader holds every committed entry" failed on a
  candidate that won an election while paused. The candidate legitimately
  lacked entries committed in a *later* term. Raft's Leader Completeness
  property only covers entries committed in earlier terms. The check was
  stronger than Raft.
- The operator that drove membership changes promoted a server the
  simulation had just lost for good, leaving a cluster that could never
  elect a leader. Raft was right to stall; the harness had made the
  situation.

And from hashicorp/memberlist: with periodic state sync turned off,
nothing makes a node learn every member, so a check requiring full
membership promised more than memberlist does.

When a check fails, ask first whether the check or the harness is wrong,
and only then whether the system is. Read the system's documentation and
the protocol's paper for the exact guarantee, and write that.

## Check only what's observable

A goroutine records what it received after its receive returns, and the
scheduler may run others in between. With two consumers, the order the
model records isn't the order of the handoffs. Check what each consumer
saw (its own order) and what they saw together (no duplicates, nothing
missing). Keep exact ordering checks for a run with one consumer.

## Bounds that allow for the faults

Liveness checks have deadlines: "a new leader within two seconds of the
old one's crash". Under faults, a fixed bound is either too tight (a
false positive when a host was paused) or too loose (it hides a slow
recovery). The runner records what the faults did, so a bound can allow
for exactly that:

| Ask | For |
|---|---|
| `h.Timeline()` | every stretch something misbehaved: a host down or paused, a link cut, slow or lossy, a disk stalled, full or slow, with the fault that began it |
| `.For("db1")`, `.Of(dsttest.Down, dsttest.Paused)`, `.Without(dsttest.Slow)` | narrow it to some targets, kinds or faults |
| `h.Quiet(hosts...)` | the stretches where none of that touched those hosts |
| `h.Link(from, to)` | the link's added latency and loss this run |

<<< @/snippets/reference/reference_test.go#quiet

"Within two seconds, plus however long the leader was paused or its disk
stalled" is a bound that fails only on real slowness.

## Oracles in the `check` package

- **`check.Linearizable`** checks a client history (`check.History`)
  against a model, with `check.KVModel` for key-value stores. A timed-out
  write recorded with `Abandon` may take effect at any later point, and
  the checker allows exactly that.
- **`check.Prefix`** checks crash recovery for anything with an ordered
  commit log: after a crash, the state must be the state after some first
  writes, including at least every durable one.
- **`check.Value`** makes values identify their writes (key, id, size), so
  a value from another key, cut short, or with a changed byte is caught as
  corruption, not mistaken for a stale read.

## The runner's own checks

You get these without writing anything:

- **Deadlock:** every goroutine blocked, with what each waits for.
- **Leak or lost liveness:** workload goroutines not finished when recovery
  ends.
- **Panics**, with your stack.
- **Blocking outside the World:** a goroutine holding the baton for ten
  seconds of wall time.
- **Nondeterminism:** a seed whose two runs differ, with the first step
  where they did.

Next: [Proving your checks work](/guides/proving-checks).
