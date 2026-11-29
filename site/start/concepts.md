# The mental model

Six ideas carry the whole library. Once they click, the rest of the docs
are detail.

## 1. The World

A `*dst.World` is everything your code uses to wait or to be
nondeterministic: goroutines, channels, `select`, locks, timers, the
clock, randomness, files and the network.

There are two kinds:

- **The real World** (`realworld.New`, or `realworld.Default()`) is the
  standard library. `w.Go(f)` is `go f()`, `w.FS()` is the `os` package,
  `w.Now()` is `time.Now()`. Production code runs on it, and pays one
  branch per call.
- **A simulated World** belongs to a simulated machine. Its goroutines run
  one at a time under a scheduler, its clock is virtual, its disk and
  network are simulated, and every choice it makes comes from a seed.

Code is written once, against `*dst.World`, and doesn't know which kind
it has. That's the whole trick, and the reason a migration is mostly
mechanical.

**What you can swap, and what you can't.** The World is a concrete type,
not an interface: its scheduler, clock, goroutines, channels, locks and
randomness are fixed, because they're what make a run replay. Its
filesystem and network are interfaces (`dst.FS`, `dst.Net`), and you can
bring your own, for production or for simulation ([Your own filesystem or
network](/guides/devices)). And the services your code calls, a database
or a payments API, aren't part of the World at all: they stay behind your
own interfaces, and a test plugs in a fake that fails on cue ([Faking the
services you call](/guides/fakes)).

## 2. Machines

A simulation runs several **machines** in one process. A machine is a
process on a host: its goroutines, its timers, its disk, its network
address.

```go
h.Machine("db1", func(w *dst.World) {
	db := Open(w)   // recover from whatever the disk kept
	db.Serve()
})
```

The function you give `h.Machine` is the machine's `main`. It runs at
boot, and again after every restart, on whatever the disk kept. A crash
stops every goroutine on the machine at once, wherever it is, without
running deferred functions, the way `kill -9` or a power cut would.

There's also the **test machine**, which never crashes. Workload
goroutines (`h.Go`) run there: they play your clients, and they keep the
test's records, the model of what the system promised.

## 3. Seeds and runs

A **seed** is a number that decides everything about one run: which
goroutine runs at each step, how long each packet takes, when crashes
happen, which unsynced writes survive, what your code's `w.Rand()`
returns. Same seed, same code: same run, step for step.

A **sweep** runs many seeds. Each is a different history of your system.
When one fails, the report prints its seed and the command to replay it.

A seed isn't an input that means something; it's entropy. Change the code
and the same seed explores a different history. So a seed reproduces a
bug until the next change, the fix included. To keep a fixed bug fixed,
write an ordinary test of the scenario the trace showed.

## 4. Phases and faults

Each run has two timed phases, in simulated time:

```text
 ┌──────────── fault phase ────────────┐┌────────── recovery phase ──────────┐
   crashes, partitions, torn writes,       every machine up, network whole,
   disk errors, pauses, slow links          no faults: the system must make
                                           progress and finish its work
 └─────────────────────────────────────┘└────────────────────────────────────┘
                                                                  final checks ▲
```

`Options.Faults` chooses which classes of fault may happen. Each seed
then draws its own rates: some seeds crash machines every few hundred
milliseconds, some never. This is **swarm testing**, and it matters,
because bugs that need a quiet system, or one fault class alone, get
reached too.

The recovery phase catches liveness bugs. A correct system has to make
progress once faults stop. A workload still stuck when recovery ends is a
failure.

## 5. Checks

A test says what must hold. The runner makes it hold, or tells you
when it doesn't.

| Check | When it runs | For |
|---|---|---|
| `h.Always(name, fn)` | after every scheduling step | safety invariants that hold even mid-operation: one leader per term, no committed entry lost |
| `h.Final(name, fn)` | once, after the workload finishes and faults have stopped | end-state properties: replicas converged, the history is linearizable |
| `h.Failf(...)` | anywhere, as the workload goes | checks the workload makes inline, like the quickstart's |
| `h.Sometimes(name)` + `h.Expect(names...)` | counted across the sweep | coverage: fail the sweep if something it's meant to exercise never happened |

The runner adds its own checks too. It catches deadlocks, goroutine
leaks, panics, code that blocks outside the World, and nondeterminism.

## 6. Proving the checks

A check that never fails proves nothing. The library's answer is to
**plant** the bug a check is for, behind a switch that only exists in a
test build, and show that the check catches it:

```go
if !dstbugs.Bug("ack-before-fsync") {
	f.Sync()
}
```

`dsttest.Plants` sweeps once with no bug (it must pass), then once per
planted bug (each must fail, by the check named for it). A sweep that
passes means something only after its checks have been seen to fail.

## Putting it together

```text
your code ──takes──▶ *dst.World ◀──real in main, simulated in tests
                          │
dsttest.Run ──for each seed──▶ machines (your code) + workload (your clients)
                          │        faults during the fault phase, then recovery
                          ▼
                 checks: Always / Final / runner's own
                          │
              pass ◀──────┴──────▶ fail: seed, faults, replay command
```

Next: [Writing a simulation test](/guides/writing-tests) builds a real
test from these pieces, and [How it works](/internals/) explains how a
single seed can decide everything.
