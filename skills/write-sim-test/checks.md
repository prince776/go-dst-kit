# Checks: the details

A weak check misses bugs; a strong one invents them. Each item says what
goes wrong without it.

## The four kinds

| Kind | When it runs | May use the World? | For |
|---|---|---|---|
| `h.Always(name, fn)` | after every scheduling step | no: no sleeps, channels or locks that wait | invariants over the servers' fields ("one leader per term") |
| `h.Final(name, fn)` | once, after the workload finished | yes | durable state, convergence ("acknowledged writes survive") |
| `h.FailCheck(name, err)` | from anywhere, inline (host code too) | yes | a boot judging its recovery, a client noticing something impossible; named, so a plant can name it |
| `h.Failf` / `h.Fail` | from anywhere, inline | yes | the same, unnamed: no plant can be matched to it |
| `h.Sometimes(name)` in setup; its marker where it happens | counted per seed, required across the sweep | n/a | coverage: the sweep must reach it |

A Final check can power a host off (`m.PowerOff()`) and read what its
disk kept through `m.World().FS()`, to judge durable state rather than
the page cache, as `examples/mistakes/wal` does. While the host is off,
its World gives its `FS()` (reads, and writes that the next boot sees,
such as a corrupted file), its clock and its randomness. Anything that
would run or wait on the dead host fails the run as misuse naming it:
`Go`, `Sleep`, a timer or ticker, `Net()`. If the library's open
function needs a whole World, power the host back on (`m.PowerOn()`)
and let its boot code judge recovery (`h.FailCheck`, below).

## Reusing existing helpers and `require`

A helper that takes a `testing.TB` (`mustOpen(t, ...)`, testify's
`require` and `assert`) runs inside the simulation when you hand it
`h.T("check")`: a failure fails the seed under that check's name. Use
that rather than the test function's own `t`, which belongs to the
test, not to a seed. See `site/guides/assertions.md`.

## Failing a named check from host code

The natural place to judge recovery is at boot, inside the host.
`h.FailCheck` fails the run there as a named check, which
`dsttest.Plants` matches as it matches `h.Always` and `h.Final` (`h.Failf`
carries no name, so no plant can be matched to it):

```go
h.Host("db", func(w *dst.World) {
	if err := verify(l.Records()); err != nil {
		h.FailCheck("recovery keeps every acknowledged write", fmt.Errorf("boot %d: %w", boots, err))
		return
	}
	// ...
})
```

The run keeps its first failure: later boots build on a recovery the
check already rejected.

## An injected error is not a violation

Under faults, calls fail: `Open` and `Read` return I/O errors, a full
disk refuses a write, a fault point refuses a request. Treating every
error as a broken guarantee reports bugs that aren't (one trial flagged
47 of 300 seeds this way under `dsttest.DefaultFaults()`). For each
call, state what must hold *when it fails*:

- the operation's effect is absent (a failed append's record never
  appears) or, for an ambiguous error, may or may not be there;
- the system recovers once the fault ends (retry the open, `h.Mark`
  that it failed);
- what was acknowledged before is still there.

Fail the check on those, not on the error itself.

## Stay true under faults

- A replica may lag; a leader may change; a write whose reply was lost
  may have happened. Check what the system promises *despite* those, not
  a fault-free picture.
- An `h.Always` that reads fields mid-step sees whatever the current
  step left: state the invariant so it holds at every step, not only
  between operations.

## Promise only what the system promises

Read the system's documented guarantee before writing the check. A check
stronger than the contract fails on correct behaviour, and the fix is to
weaken the *check* to the documented guarantee, citing it: never to
weaken it to make a failure go away. In hashicorp/raft, "every leader
holds every committed entry" failed on a candidate that won while paused
and lacked entries committed in a *later* term: Leader Completeness
covers only earlier terms. When a check fails, suspect the check and the
harness first, and take the exact guarantee from the system's docs and
the protocol's paper.

## Check only what's observable

Other goroutines may run between a receive and its recording. With two
consumers, check each consumer's order and their union (no duplicates,
nothing missing); check exact order only with one consumer.

## Bounds that allow for the faults

A fixed liveness bound is too tight under faults or too loose to catch
slow recovery. Ask the runner what the faults did:

| Ask | For |
|---|---|
| `h.Timeline()` | every stretch something misbehaved, with its fault; filter with `For`, `Of`, `Without` |
| `h.Quiet(hosts...)` | stretches where nothing touched those hosts |
| `Intervals.Covered(from, to)` | how long the stretches cover of a window, overlaps once |
| `h.Link(from, to)` | added latency and loss this run |

Window the timeline with `h.Now()` (true time), never a host's `w.Now()`
(each host's clock has its own offset and rate).

## Oracles (`check`, in `dsttest/check`)

- `check.Linearizable(check.KVModel(), hist.Ops(), check.Options{})`
  over a `check.History`: `Return` an answered call, `Fail` one that
  certainly didn't happen, `Abandon` one whose outcome is unknown (a
  timeout). Abandon lets the checker place the write at any later point;
  Fail on an ambiguous write invents a bug. A read with no answer may be
  `Fail`ed: it changed nothing.
- `check.NewPrefix`: after each crash, the recovered state must be the
  state after some first writes, at least the durable ones.
- `check.Value(key, id, size)` makes values identify their write, so a
  wrong-key, short or altered value is corruption, not a stale read.

## The runner's own checks

Deadlock (every goroutine blocked), a workload still running when
recovery ends (slow if it finishes one phase later, stuck if not),
panics, blocking outside the World, and nondeterminism. A stall bug is
planted against `dsttest.WorkloadFinishes`.
