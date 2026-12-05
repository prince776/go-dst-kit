# Checks that mean something

A simulation finds bugs only through its checks. A weak check misses
bugs. A check that promises more than the system does reports bugs that
aren't there.

## The kinds of check

There are four kinds of check. This is how each one is declared in a
test's setup function:

<<< @/snippets/reference/reference_test.go#checks

| Call | When it runs | Use it for |
|---|---|---|
| `h.Always(name, fn)` | after every scheduling step | invariants that hold at every instant |
| `h.Final(name, fn)` | once, after the recovery phase | the end state: replicas converged, the history linearizable |
| `h.Fail(err)`, `h.Failf(...)` | where your code calls it | a check the workload or the system makes inline |
| `h.Sometimes(name)` | declared in setup, marked where it happens | coverage: something that must happen in at least one seed |

**`Always`** is an invariant. It runs after every scheduling step (each
time a goroutine reaches a World operation and the scheduler picks who
runs next). It runs while no goroutine of the system is running, so it
can read the system's fields without taking their locks. It must not
use the World: a World operation from it that would wait, yield or start
a goroutine (a sleep, a channel operation, a `dst.Mutex` someone holds)
fails the run as misuse, with the stack. Reading the clock and taking a
free `dst.Mutex` are fine. It runs on every step, so keep it cheap. If
it returns an error, the run fails at that step.

**`Final`** runs once, after the fault and recovery phases. It may use
the World, for example to query the servers, or to cut a host's power
and read its disk (`m.PowerOff()`, then `m.World().FS()`). A
powered-off host's World gives only its disk, clock and randomness.
Starting a goroutine, sleeping, setting a timer or using the network on
it fails the run as misuse.

**`Fail` and `Failf`** fail the run immediately, like `t.Errorf` in an
ordinary test, as in `if broken { h.Failf(...) }`. Use them for checks
the workload makes inline. Prefer the named form, **`FailCheck(name,
err)`**, because [planted-bug proofs](/guides/proving-checks) match
failures by name. It can be called from any goroutine of the run,
including the system's own code: a host that boots and finds its
recovered state wrong can fail the run as the check `name`, and a plant
can name that check like an `Always` or a `Final`.

**`Sometimes`** checks coverage, not correctness. `h.Sometimes(name)`
declares in the setup function that something must happen in at least
one seed of the sweep, and returns a function that you call where it
happens. If no seed calls it, the sweep fails. This stops a workload
that quietly stops writing, or a fault that never fires, from passing
for ever.

## Black-box and white-box checks

A check can look at the system from outside, as a client does, or from
inside, at its state. A good test has both.

| | Black-box | White-box |
|---|---|---|
| **Checks** | what clients observe: results, acknowledgements, the history of operations | internal invariants: one leader per term, a log's indexes increasing, a commit index that never goes back |
| **How** | the workload records each operation and its outcome; `Final` (or `Failf`) checks them, with an oracle such as `check.Linearizable` | `Always` reads every replica's state on every step; `Final` reads it at the end |
| **Finds** | violations of the system's guarantees, the bugs users see | a broken invariant at the step it breaks, before it reaches a client, or when no client would ever notice |
| **Costs** | nothing tied to the implementation | it changes when the implementation does |

Use black-box checks for the system's promises: they are what must
hold. Add white-box checks for the invariants the code relies on: they
fail closer to the cause, which makes a failing seed faster to debug.

**White-box state.** The test builds the system in its host functions,
so it can keep a pointer to each instance and read it in `Always`.
Read only what is consistent at every scheduling point: a goroutine may
be stopped mid-update, between two World operations, when `Always`
runs. Something consistent only at the end belongs in `Final`.

**Assertions in the code under test.** A panic in a simulated goroutine
fails the run with its seed and stack, so the system's own assertions
(`if term < r.term { panic(...) }`) are checks too, at no extra cost.
`h.OnPanic` marks the panics that are a process stopping on purpose
(fail-stop), which then crash the process instead.

**Coverage from inside.** `h.Sometimes` records that a state was
reached; `h.Expect` fails the sweep if no seed reached it. Call it from
the workload, or from a hook your code exposes for tests.

### Check what was recorded, not what you assume

Other goroutines may run between a receive and its recording, so with
two consumers the recorded order isn't the handoff order. Check each
consumer's order and their union (no duplicates, nothing missing); check
exact order only with one consumer.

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

This is the hard part. Take the exact guarantee from the system's docs
and the protocol's paper, not from memory. Raft's Leader Completeness,
for example, says a leader holds every entry committed in *earlier*
terms; "every leader holds every committed entry" is stronger. It fails
on a correct implementation when an old term's leader, paused while a
later term commits entries, doesn't have them.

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
