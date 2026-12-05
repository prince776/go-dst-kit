# Rare paths in your own code: Buggify

Faults break things around your code, such as a crash, a cut link or a
failed call. Some bugs need your own code to take a path that is legal
but rare, for example:

- a write split into many small pieces;
- a timeout that fires early;
- a retry sent twice.

`dst.Buggify` makes those paths common in a simulation. It is modelled
on FoundationDB's `BUGGIFY`.

## What it is

`dst.Buggify(w, name)` is a named point in your production code. It
returns true now and then in a simulation, and never in production.
Here it is in a writer that batches records:

<<< @/snippets/fakes/faulty.go#buggify

In some seeds, the code flushes one record at a time instead of 64.
Both paths are correct, and the rare one exercises the code that reads,
merges and recovers partial batches.

## When to use it

Use it where the code *may* do something unusual and the rest of the
system must cope with it:

- **Sizes at their edge:** a batch of one, a buffer of a few bytes, a
  short read or write.
- **Timing at its edge:** a timeout or lease that expires early, a
  flush or compaction started sooner.
- **Choices a peer must tolerate:** a duplicate or spurious retry, an
  answer from a lagging replica, a cache miss.

Each path you buggify must be one that production could legitimately
take. A path that breaks the system's contract finds bugs that can't
happen.

## How it's controlled

| | |
|---|---|
| **Enabled by** | `points` in `Options.Faults`, the same switch as fault points. `dsttest.DefaultFaults()` includes it. |
| **Per seed** | Each point is active in about a quarter of the seeds. The choice is drawn from the point's own random stream, so adding a point leaves the other points' draws unchanged. |
| **Per call** | An active point returns true on about a quarter of its calls. |
| **When** | Only during the fault phase. It returns false in the recovery phase, and always false with the real World. |
| **Forced** | `Options.Points{"tiny-batch": {Fire: 1}}` makes it fire on every call in every seed, and `{}` silences it. |
| **Coverage** | Each firing is counted as the marker `buggify NAME`, so `h.Sometimes("buggify tiny-batch")` fails a sweep that never took the path. |

To require a path, declare it in setup. The runner counts the firings,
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
