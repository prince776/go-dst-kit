# Rare paths in your own code: Buggify

Faults break things around your code: a crash, a cut link, a failed
call. Some bugs need your own code to take a path that is legal but
rare: a write split into many small pieces, a timeout that fires early,
a retry sent twice. `dst.Buggify` makes those paths common in a
simulation, after FoundationDB's `BUGGIFY`.

## What it is

`dst.Buggify(w, name)` is a named point in your code that returns true
now and then in a simulation, and never in production:

<<< @/snippets/fakes/faulty.go#buggify

Here the code flushes one record at a time instead of 64 in some
seeds. Both paths are correct; the rare one exercises the code that
reads, merges and recovers partial batches.

## When to use it

Use it where the code *may* do something unusual and the rest of the
system must cope:

- **Sizes at their edge:** a batch of one, a buffer of a few bytes, a
  short read or write.
- **Timing at its edge:** a timeout or lease that expires early, a
  flush or compaction started sooner.
- **Choices a peer must tolerate:** a duplicate or spurious retry, an
  answer from a lagging replica, a cache miss.

Each path you buggify must be one production could legitimately take.
A path that breaks the system's contract finds bugs that aren't there.

## How it's controlled

| | |
|---|---|
| **Enabled by** | `points` in `Options.Faults` (`dsttest.DefaultFaults()` has it), the same switch as fault points |
| **Per seed** | each point is active in about a quarter of seeds, drawn from its own stream: adding a point leaves the others' draws unchanged |
| **Per call** | an active point returns true on about a quarter of calls |
| **When** | only during the fault phase; false in the recovery phase and always false in the real World |
| **Forced** | `Options.Points{"tiny-batch": {Fire: 1}}` makes it fire on every call in every seed; `{}` silences it |
| **Coverage** | each firing counts as `buggify NAME`, so `h.Sometimes("buggify tiny-batch")` fails a sweep that never took the path |

To require a path, declare it in setup; the runner counts its firings,
so the marker `Sometimes` returns goes unused:

<<< @/snippets/fakes/require.go#require-buggify

## Buggify or an injected fault?

| | Injected fault | Buggify |
|---|---|---|
| **What changes** | the world around the code: a crash, a lost reply, a disk error | the code's own choice, between two correct behaviours |
| **Who decides** | the runner, or a fault point (`dst.Call`, `dst.Inject`) at a boundary | your code, at a `Buggify` point |
| **What it tests** | that the code handles a failure | that the rest of the system handles a legal but rare behaviour |
| **In production** | happens on its own | never: `Buggify` is false |

Next: [Proving your checks work](/guides/proving-checks).
