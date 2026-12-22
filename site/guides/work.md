# Work that takes time: dst.Work

In a simulation, your code runs in almost no simulated time. A merge of
two large files that takes a second in production is over in an instant,
so no write arrives during it, no lease runs out, and the host doesn't
crash halfway through.

The clock does move a little while goroutines work, in half the seeds
([how time moves](/internals/scheduler)). But the simulation can't tell a
merge of a gigabyte from an addition. `dst.Work` tells it.

## What it is

`dst.Work(w, name, typical)` marks a place in your production code where
real work takes noticeable time, and says how long. Here it is in a
compaction:

<<< @/snippets/work/compact.go#compact

In a simulation the goroutine is now busy there for about a microsecond a
row. Meanwhile other goroutines flush new tables. A version that ended
with `s.tables = [][]string{merged}` would lose them. In a test of this
store that counts the rows at the end, all 50 seeds caught that bug.
Without the marker, 1 of the 50 did.

In production `dst.Work` does nothing. It costs one comparison.

## Where to put it

Mark the few places where the work is long enough for something else to
happen: a merge, a sort, a compression, a checksum of a large file, a
snapshot being encoded. Messages and `Sync` take simulated time of their
own. Reading or writing a file doesn't, however large, so mark that too
where it matters.

- **Put it between reading the inputs and publishing the result.** The
  code around the marker still runs in an instant, so the marker is the
  one moment when something else can happen.
- **Keep the locks as they are.** If your code holds a lock during the
  work, put the marker inside it. Others then wait for that lock, as they
  would in production.
- **Compute the time from the size of the work**, as above. A rough
  figure is enough, because each seed runs it faster or slower.

## How long it takes

| | |
|---|---|
| **Per seed** | In the fault phase, each name has a speed of its own, from an eighth of `typical` to eight times it. |
| **Per call** | Each call takes within half of that, either way: at most twelve times `typical`. If a chain of long calls has to finish in the recovery phase, make that phase long enough. |
| **Outside the fault phase** | Exactly `typical`: in setup, in the recovery phase, and always with `Options.ExactTime`. A call under way when the recovery phase starts keeps the time it drew. |
| **A paused host** | Gets no work done. The call takes longer by the length of the pause. |
| **A crash** | Ends the work, like anything else on that host. |
| **Coverage** | Each call is counted as the marker `work NAME`. |

To require that a sweep reaches the work, declare it in setup:

<<< @/snippets/work/compact_test.go#require

Two calls on one host run side by side, however few CPUs it has. The
simulation doesn't model a limited number of cores.

Next: [Proving your checks work](/guides/proving-checks).
