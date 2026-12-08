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
| `h.Sometimes(name)`, in setup; the marker it returns, where it happens | declared in setup, marked where it happens | coverage: something that must happen in at least one seed |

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

**`Fail` and `Failf`** fail the run immediately, as in `if broken {
h.Failf(...) }`. They are like `t.Fatalf` in an ordinary test: the run
stops at its next scheduling step, and the seed is reported. Use them
for checks the workload makes inline. Prefer the named form, **`FailCheck(name,
err)`**, because [planted-bug proofs](/guides/proving-checks) match
failures by name. It can be called from any goroutine of the run,
including the system's own code: a host that boots and finds its
recovered state wrong can fail the run as the check `name`, and a plant
can name that check like an `Always` or a `Final`.

**`T(name)`** is the same named failure through a `testing.TB`, for
assertion libraries and the test helpers you already have:
`require.NoError(h.T("transfer"), err)` from any goroutine of the run
fails the seed as the check `"transfer"`. See [Assertions and your test
helpers](/guides/assertions).

**`Sometimes`** checks coverage, not correctness. `h.Sometimes(name)`
declares in the setup function that something must happen in at least
one seed of the sweep, and returns a function that you call where it
happens. If no seed calls it, the sweep fails. This stops a workload
that quietly stops writing, or a fault that never fires, from passing
for ever. Each call of the marker counts the behaviour in the seed's
coverage. If no seed failed and no seed reached a declared behaviour,
`Run` fails the test with `no seed ever reached "leader changed"` for
each. Replaying one seed (`-dst.seed`) never fails for it. A name the
runner records needs no marker call: `h.Sometimes("fault: link.cut")`
requires that a link cut fired. `h.Mark(name)` counts a behaviour
without requiring it.

## Black-box and white-box checks

A check can look at the system from outside, as a client does, or from
inside, at its state. A good test has both.

| | Black-box | White-box |
|---|---|---|
| **Checks** | what clients observe: results, acknowledgements, the history of operations | internal invariants: one leader per term, a log's indexes increasing, a commit index that never goes back |
| **How** | the workload records each operation and its outcome; `Final` (or `Failf`) checks them, with an oracle such as `check.Linearizable` | `Always` reads every replica's state on every step; `Final` reads it at the end |
| **Finds** | violations of the system's guarantees, the bugs users see | a broken invariant at the step it breaks, before it reaches a client, or when no client would ever notice |
| **Costs** | nothing tied to the implementation | it changes when the implementation does |

Use black-box checks for the system's promises, because those are what
must hold. Add white-box checks for the invariants the code relies on.
They fail closer to the cause, which makes a failing seed faster to
debug.

**White-box state.** The test builds the system in its host functions,
so it can keep a pointer to each instance and read it in `Always`. Read
only what is consistent at every scheduling point. When `Always` runs, a
goroutine may be stopped in the middle of an update, between two World
operations. Something that is consistent only at the end belongs in
`Final`.

**Assertions in the code under test.** A panic in a simulated goroutine
fails the run with its seed and stack. The system's own assertions, such
as `if term < r.term { panic(...) }`, are therefore checks too, at no
extra cost. `h.OnPanic` marks the panics that mean a process stops on
purpose (fail-stop). Those crash the process instead of failing the run.

**Coverage from inside.** `h.Sometimes` can also mark a state the system
reaches internally. Call its function from the workload, or from a hook
your code exposes for tests.

### Check what was recorded, not what you assume

Other goroutines may run between a receive and its recording. With two
consumers, the recorded order is therefore not the order in which items
were handed off. Check each consumer's order, and check their union for
duplicates and missing items. Check the exact order only when there is
one consumer.

## Write checks that stay true under faults

A check such as "after GC, the deleted items are gone" holds only if GC
finished. Split every check in two:

- **Always true,** even in the middle of an operation or after a crash.
  Examples: no acknowledged data is lost, no reference dangles, there is
  at most one leader per term. Use `Always` for these.
- **True once an operation completes,** such as reclaimed items being
  gone, or counts matching. Check these when the system's *durable
  record* says the operation completed, not on a call's result. A call
  can fail after it completed (its reply was lost), or return before its
  effect is durable.

Everything completes in the quiet recovery phase, so a `Final` check can
apply every check.

## Promise only what the system promises

This is the hard part. Take the exact guarantee from the system's
documentation and the protocol's paper, not from memory. For example,
Raft's Leader Completeness property says that a leader holds every entry
committed in *earlier* terms. "Every leader holds every committed entry"
is stronger, and it fails on a correct implementation: a leader of an
old term that was paused while a later term committed entries doesn't
have them.

## Bounds that allow for the faults

A fixed liveness bound, such as "a leader within two seconds of a
crash", is either too tight under faults or too loose to catch slow
recovery. Instead, base the bound on what the faults did. The runner
records it:

| Ask | For |
|---|---|
| `h.Timeline()` | every stretch of time in which something misbehaved (a host down or paused, a link cut, slow or lossy, a disk stalled, full or slow), with its fault |
| `.For("db1")`, `.Of(dsttest.Down, dsttest.Paused)`, `.Without(dsttest.Slow)`, `.By("link.cut")` | narrow it to targets, kinds or faults |
| `h.Quiet(hosts...)` | stretches where none of that touched those hosts |
| `h.Link(from, to)` | the latency and loss added in this run |

For example, a liveness check in the test can allow for the time a
leader was paused:

<<< @/snippets/reference/reference_test.go#quiet

A bound like "two seconds plus however long the leader was paused" fails
only on real slowness. `Intervals()` turns a timeline into its
stretches. `Covered(from, to)` says how much of a window they cover,
counting overlaps once, and `Overlaps(from, to)` says whether any of
them meets the window:

<<< @/snippets/reference/reference_test.go#covered

The timeline is in true time. A check that compares times with it takes
them from `h.Now()`, never from a host's `w.Now()`, because each host's
clock has its own offset and rate.

## Oracles in the `check` package

- **`check.Linearizable`** checks a `check.History` against a model
  (`check.KVModel` for key-value stores). A write marked with `Abandon`
  may take effect at any later point.
- **`check.Prefix`** checks the crash recovery of an ordered commit
  log. The recovered state must be the state after some first writes,
  including every durable one.
- **`check.Value`** makes each value identify its write (key, id and
  size). A value with the wrong key, cut short or altered is then
  reported as corruption, not as a stale read. `check.DecodeValue` reads
  the id back, or says how the value is wrong.

### Recovery as a prefix of the writes

A store with a write-ahead log promises that after a crash, its state is
the state after some first writes, and at least after the durable ones.
The workload records each write as it makes it. After each restart, the
test asks which prefix the recovered state is:

<<< @/snippets/reference/prefix_test.go#prefix

Invoke the writes in the order the store commits them. Concurrent writes
go in the order of the sequence numbers the store gave them. For reads,
`m.Now()` stamps the start of a read, and `m.Window(since)` is the range
of prefixes the read may have seen.

## The runner's own checks

The runner fails a run on its own for:

- **Deadlock:** every goroutine is blocked. The report says what each
  one waits for.
- **Leaks and lost liveness:** workload goroutines are unfinished when
  the recovery phase ends.
- **Panics,** with your stack.
- **Blocking outside the World:** a goroutine kept running for ten
  seconds of wall time without reaching a World operation.
- **Nondeterminism:** two runs of the same seed differ. The report gives
  the first step where they differ.

Next: [Proving your checks work](/guides/proving-checks).
