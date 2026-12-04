# Checks that mean something

A simulation finds bugs only through its checks. A weak check misses
bugs; a strong one invents them. In one round of the raft adoption, two
of three new failures were checks promising more than raft does.

## The four kinds

<<< @/snippets/reference/reference_test.go#checks

**`Always`** sees every instant. It may read server fields without
locks but must not use the World (no sleeps, channels or `dst.Mutex`).
Keep it cheap.

**`Final`** may use the World: query servers, or crash a host and read
its disk (`m.PowerOff()`, then `m.World().FS()`). A powered-off host's
World gives only its disk, clock and randomness: starting a goroutine,
a sleep or timer, or the network on it fails the run as misuse.

**`Failf`** is for the workload's inline checks. Prefer a named check:
[planted-bug proofs](/guides/proving-checks) match failures by name.
**`FailCheck(name, err)`** is the named form, callable from any goroutine
of the run, a host's own code included: a boot that finds its recovered
state wrong fails the run as the check `name`, and a plant names it like
an `Always` or `Final`.

**`Sometimes`** and **`Expect`** stop a workload that quietly stops
writing, or a fault that never fires, from passing forever.

## Write checks that stay true under faults

"After GC, the deleted items are gone" holds only if GC finished. Split
every check in two:

- **Always true** (`Always`), even mid-operation or after a crash: no
  acknowledged data lost, no dangling reference, at most one leader per
  term.
- **True once an operation completes**: reclaimed items gone, counts
  match. Check these when the system's *durable record* says it
  completed, not on a call's result: a call can fail after completing
  (a lost reply) or return before it's durable.

Everything completes in the quiet recovery phase, so a final pass can
apply every check.

## Promise only what the system promises

This is the hard part. In hashicorp/raft, "every leader holds every
committed entry" failed on a candidate that won while paused and lacked
entries committed in a *later* term. Leader Completeness covers only
earlier terms. Elsewhere the harness itself lost a server for good and
then promoted it; raft was right to stall.

When a check fails, suspect the check and the harness first. Take the
exact guarantee from the system's docs and the protocol's paper.

## Check only what's observable

Other goroutines may run between a receive and its recording, so with
two consumers the recorded order isn't the handoff order. Check each
consumer's order and their union (no duplicates, nothing missing); check
exact order only with one consumer.

## Bounds that allow for the faults

A fixed liveness bound ("a leader within two seconds of a crash") is too
tight under faults or too loose to catch slow recovery. The runner
records what the faults did:

| Ask | For |
|---|---|
| `h.Timeline()` | every stretch something misbehaved (host down or paused; link cut, slow or lossy; disk stalled, full or slow), with its fault |
| `.For("db1")`, `.Of(dsttest.Down, dsttest.Paused)`, `.Without(dsttest.Slow)` | narrow to targets, kinds or faults |
| `h.Quiet(hosts...)` | stretches where none of that touched those hosts |
| `h.Link(from, to)` | added latency and loss this run |

<<< @/snippets/reference/reference_test.go#quiet

"Two seconds plus however long the leader was paused" fails only on
real slowness. `Intervals()` turns a timeline into its stretches:
`Covered(from, to)` is how long they cover of a window, overlaps counted
once, and `Overlaps(from, to)` is whether any meets it.

<<< @/snippets/reference/reference_test.go#covered

The timeline is in true time, so a check that windows it takes its
times from `h.Now()`, never from a host's `w.Now()`: each host's clock
has its own offset and rate.

## Oracles in the `check` package

- **`check.Linearizable`** checks a `check.History` against a model
  (`check.KVModel` for key-value stores). An `Abandon`ed write may take
  effect at any later point.
- **`check.Prefix`** checks crash recovery of an ordered commit log: the
  state must follow some first writes, including every durable one.
- **`check.Value`** makes values identify their write (key, id, size),
  so a wrong-key, short or altered value is corruption, not a stale read.
  `check.DecodeValue` reads the id back, or says how the value is wrong.

### Recovery as a prefix of the writes

A store with a write-ahead log promises that after a crash its state is
the state after some first writes, and at least the durable ones.
Record each write as the workload makes it; after each restart, ask
which prefix the recovered state is:

<<< @/snippets/reference/prefix_test.go#prefix

Invoke the writes in the order the store commits them: concurrent
writes go in the order of the sequence numbers the store gave them. For
reads, `m.Now()` stamps a read's start and `m.Window(since)` is the
range of prefixes it may have seen.

## The runner's own checks

- **Deadlock:** every goroutine blocked, with what each waits for.
- **Leak or lost liveness:** workload goroutines unfinished when
  recovery ends.
- **Panics**, with your stack.
- **Blocking outside the World:** a goroutine holding the baton for ten
  seconds of wall time.
- **Nondeterminism:** two runs of a seed differ, with the first
  differing step.

Next: [Proving your checks work](/guides/proving-checks).
