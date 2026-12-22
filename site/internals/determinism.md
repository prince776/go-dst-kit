# Determinism and replay

A failure you can't reproduce is a flake you can't debug, so everything
in the kit depends on replay.

## Where nondeterminism comes from, and where it goes

A simulated World controls every source but two:

| Source | In a simulation |
|---|---|
| which goroutine runs | the scheduler, from the seed |
| the clock | virtual time, advanced by the scheduler |
| `w.Rand()`, `w.MathRand()` | per-process streams seeded from the run's seed |
| the disk, the network | simulated, with faults from the seed |
| `GOMAXPROCS`, `NumCPU` | drawn per seed (1, 2, 4 or 8) |
| map iteration order | **not controlled.** Sort the keys if order decides behaviour |
| process-wide pools in libraries | not cleared by default; `-dst.freshpools` clears them before each seed. See below |

**Pools that decide how writes are chunked.** A library that keeps buffers
in a process-wide `sync.Pool` and writes when its buffer fills makes the
number of writes depend on the buffer it was handed, and so on the seeds
that ran earlier in the same process. Each write into a World stream is a
scheduling point, so the seed's schedule would then depend on that
history: a failure found in a sweep could run differently in a fresh
process. The known case is `encoding/json/v2`'s `MarshalWrite` into a
`dst.Pipe` or a connection: its streaming encoders are pooled and flush at
three quarters of their buffer. The determinism checks catch such a seed:
they rerun it in a worker that has run nothing else
([rerun-fresh-process]) and report it as nondeterministic. When that
happens, turn on `Options.FreshPools` (`-dst.freshpools`): each worker then
**clears the process-wide pools before every seed** by running
`runtime.GC()` twice ([pools-emptied-between-seeds]), and each seed carves
its writes as it would in a fresh process, whatever ran before it in that
worker. It's off by default because the two GCs cost about a millisecond
per seed, which is most of a small seed's time: a sweep of a small
example runs several times slower with it.

Anything that bypasses the World, such as a raw goroutine, `time.Now`,
`math/rand` or real I/O, is out of its control.

## Checking determinism

The **first few seeds** of a sweep (`Options.DeterminismChecks`, 5 by
default) and **every failing seed** run twice. The runner compares the
two runs' [fingerprints](/internals/scheduler#the-fingerprint), which
are hashes of every decision, checkpointed every 1,000 steps. The second
run is in **another process** — one that has run no job at all, so it
starts with fresh pools and package state ([rerun-fresh-process]) —
which also catches inputs that differ per process, such as keys generated
when the test starts, and seeds whose first run depended on what the
worker's earlier seeds left behind.

## Locating a divergence

Checkpoints narrow a divergence down to 1,000 steps. The runner then
reruns the seed with **step recording**: a batch of four reruns, then
more batches while they all play the same, up to twelve in all. For
each step it records the fingerprint, the goroutine that ran, the code
site where that goroutine resumed, the site where the previous goroutine
handed off, and the state of every random stream. Recording costs a
stack walk per step and changes no decision.

The runner reports the first step that differs, with each run's
goroutine and code sites around it, and what differs:

- **The scheduling decisions:** a different goroutine ran, or a timer
  fired at a different time.
- **The code that ran:** the same goroutine took a different path.
- **The random draws:** a different number of values was drawn.
- **The time.**

The code that ran just before that step decided something the seed
didn't.

If all twelve reruns play the same — possible when what decided the run
repeats within a process, as a map's iteration order or package-level
state usually does — there is nothing to compare, and the report says
so, and says why a source decided per process then needs a run with
worker processes (fresh hash seeds, fresh package state) to be located.
The reruns that found the divergence each ran in a fresh worker process;
the locating reruns run where workers are free.

## Paths

A failing run is reported as a **path**: a seed, plus any forks. Each
fork says "at this point, continue with this new seed":

```text
17                                   a plain seed
17/"leader elected"#2:99             after the 2nd "leader elected" marker, continue with seed 99
9014/@3783:6272193282253205629!      at step 3783, continue with that seed, and strike (inject a fault)
13725~3,7                            seed 13725 with fault events 3 and 7 left out
```

A fork reseeds every stream of choices by its label, so the run replays
exactly up to the fork and is new after it. Guided exploration builds
its runs as paths, so each of them replays on its own.

## What replay promises, and what it doesn't

A path replays exactly given **the same code**, both yours and the
library's. If either changes, the path explores a different history.

**Across CPU architectures** (amd64 and arm64), a path usually replays,
but this isn't promised:

- **The kit's side is checked.** The determinism golden (below), 32
  seeds of a program that uses every facility of the World under every
  built-in fault, must give the same histories on linux/amd64 and
  darwin/arm64, and the kit is tested on both. Where a draw multiplies
  and adds floats, the kit writes the product as `float64(a*b)`, which
  the Go spec says rounds, so arm64 can't fuse it into a multiply-add.
- **Two things can still differ.** First, some of the kit's draws use
  `math.Pow`, `Exp` or `Log`, whose last bit can differ between
  architectures. That rarely changes a run, but it can. Second, your
  own code's floating-point arithmetic can differ. On arm64 the compiler
  may fuse `x*y + z` into one instruction that rounds once, where amd64
  rounds twice, and the spec allows both. A decision based on such a
  value, such as a jittered backoff or a load threshold, can then go the
  other way. Write `float64(x*y) + z` where it matters.

So treat a seed as a source of randomness, not as a test case.

## Bundles

A sweep's first failing seed gets a **bundle**. The runner reruns that
seed's path once with a recorder, and writes a directory
([bundle-complete]):

| File | Holds |
|---|---|
| `manifest.json` | the path, seed and fingerprint, the failure, its faults, settings and coverage, the kit's and Go's versions and the platform |
| `events.jsonl` | every logged line and fault event, with its step, host and process; the failure last |
| `timeline.json`, `index.html` | the run's timeline, and a page of it |
| `stacks.txt` | the run's goroutines when it failed (at most 500) |
| `steps.tsv.gz` | every step: the goroutine, the code it ran between handoffs, the lock or channel it handed off at, the goroutines it woke, and the fingerprint's and the random streams' hashes so far |
| `links.tsv.gz` | what woke each goroutine whose network or disk call returned after it waited: the other side's write, close, send or dial, or its own disk call's end, with the certainty ([wakers across hosts](/internals/time-travel#wakers-across-hosts)) |

A bundle is made to be shared, so it records no value that can be a
secret: the environment variables the test read by name only
([bundle-names-env]), and likewise your test's own flags and `-ldflags`,
which its stored replay line leaves out and `manifest.json` names under
`withheld` ([bundle-withholds-values]). The line the sweep prints to your
terminal keeps the values. On such a bundle `dst explain` names the flags
to give again, `dst replay` prints the line to add them to and does not
run, and `dst explain DIR MOMENT`, `dst debug` and `dst why` warn that they
run without them. What your test logs or puts in a failure message is in
the bundle as written.

A passing sweep records nothing, and a failing one pays for one rerun
([bundle-zero-cost]). The rerun must reproduce the sweep's fingerprint.
If it doesn't, no bundle is written and the test says why
([bundle-replays]); the exception is the rerun's link wrappers, which
change nothing the sweep did, but ask each connection for its addresses:
a rerun with them that differs is run again without them, and the bundle
has no `links.tsv.gz` and a `links` note in its manifest.

A **nondeterministic** seed is rerun more times (up to twelve), recording
every step, and each rerun writes a bundle. Two runs that played differently
are kept as `A` and `B` beside the seed's bundle directory, for `dst
diff` ([nondeterministic-bundles]).

The bundle format is experimental. A reader accepts any
`dst-bundle/2.x` and refuses another major version ([bundle-format]).

**Replay** doesn't play the recording back. `dst replay BUNDLE` runs the
bundle's replay command, which is the test with `-dst.seed` or
`-dst.path`, and so runs the same path again from the start. It then
compares the fingerprint the test prints with the bundle's. Equal
fingerprints mean the same run, step for step (`replayed: fingerprint
…, as the bundle's`). Different ones mean that the code, the kit, Go or
the platform changed, and before it runs, `dst replay` warns which of
the last three differ.

## The corpus

`-dst.save` stores each failing path under `testdata/dst/<test>`, with
its fingerprint, the reason it was kept, the date, and the Go release
and kit version that saved it. `Run` replays this corpus before
sweeping (`-dst.corpus`, on by default), and reports each entry as one
of these:

- **fails, an exact replay:** the same run fails again.
- **fails, drifted:** the code changed (or Go or the kit, which the
  report names), and the path ran differently, but it still fails. This
  is a real failure of the current code.
- **passes, drifted:** the path ran differently and passed, which says
  nothing about the bug it was kept for. `-dst.save` refreshes it.
- **passes, an exact replay:** the same run now passes, so only the
  checks changed. Check whether the bug was "fixed" only in the checks.

The fingerprint hashes scheduling decisions and events, not the values
the code draws, so a run whose schedule doesn't depend on its data can
change without drifting. In practice, data feeds back into scheduling,
for example through a retry or a branch that sends a message, and the
drift shows. Either way, a saved path is a head start, not a regression
test. When a sweep finds a bug, also write a plain test of the code that
was wrong.

Each entry records the version of its format. An entry from a newer kit
is refused, with a message to update or delete it
([corpus-entry-versioned]).

## The golden: seeds stay the same runs

`internal/determinism` runs a program that uses every facility of the
World at once (goroutines, channels, timers, files, sockets and random
streams) under every built-in fault. For each of 32 seeds, it records
the history: the trace's fingerprint (the schedule), the number of steps
and the simulated time, and a digest of every value the program read
([one-history-per-seed]). The kit's tests compare these with the record
in every configuration the kit is tested in: in one process at several
GOMAXPROCS values, in worker processes, with and without `-race`, and on
each supported Go release and platform. As negative cases, the test
plants a decision taken from the real clock, from a map's order, and
from the process's global random generator, and the comparison must
catch each one.

For users, this is a promise about kit releases: a seed of your test is
the same run on the next release, unless the CHANGELOG says that seeds
moved. A change that moves seeds re-records the golden and says so in
the CHANGELOG. After such a change, existing seeds in your tests are
different runs, and a seed that failed before may not replay.
