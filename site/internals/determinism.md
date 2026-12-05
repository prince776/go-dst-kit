# Determinism and replay

A failure you can't reproduce is a flake you can't debug, so everything
depends on replay.

## Where nondeterminism comes from, and where it goes

A simulated World controls every source but one:

| Source | In a simulation |
|---|---|
| which goroutine runs | the scheduler, from the seed |
| the clock | virtual time, advanced by the scheduler |
| `w.Rand()`, `w.MathRand()` | per-process streams seeded from the run's seed |
| the disk, the network | simulated, with faults from the seed |
| `GOMAXPROCS`, `NumCPU` | drawn per seed (1, 2, 4 or 8) |
| map iteration order | **not controlled.** Sort keys if order decides behaviour |

Anything that bypasses the World (a raw goroutine, `time.Now`,
`math/rand`, real I/O) is out of its control.

## Checking determinism

The **first few seeds** of a sweep (`Options.DeterminismChecks`, default
5) and **every failing seed** run twice, and the runner compares their
[fingerprints](/internals/scheduler#the-fingerprint), hashes of every
decision checkpointed every 1,000 steps. The second run is in **another
process**, which also catches inputs that differ per process, like keys
generated at test start.

## Locating a divergence

Checkpoints narrow a divergence to 1,000 steps. The runner then reruns
the seed up to four times with **step recording**: per step, the
fingerprint, the goroutine that ran, the code site it resumed at, the
site where the previous one handed off, and every random stream's state.
Recording costs a stack walk per step and changes no decision.

It reports the first differing step, with each run's goroutine and code
sites around it, and what differs:

- **the scheduling decisions:** a different goroutine ran, or a timer
  fired at a different time;
- **the code that ran:** the same goroutine took a different path;
- **the random draws:** a different number of values was drawn;
- **the time.**

The code that ran just before decided something the seed didn't.

## Paths

A failing run is reported as a **path**: a seed plus any forks, each
saying "here, continue with this new seed":

```text
17                                   a plain seed
17/"leader elected"#2:99             after the 2nd Sometimes("leader elected"), continue with seed 99
9014/@3783:6272193282253205629!      at step 3783, continue with that seed, and strike (inject a fault)
13725~3,7                            seed 13725 with fault events 3 and 7 left out
```

A fork reseeds every stream of choices by label, so the run replays
exactly up to it and is new after. Guided exploration builds its runs as
paths, so each replays on its own.

## What replay promises, and what it doesn't

A path replays exactly given **the same code**, yours and the library's.
Change either and it explores a different history.

**Across CPU architectures** (amd64 and arm64) a path usually replays,
but it isn't promised:

- **The kit's side is checked.** The determinism golden, 32 seeds of a
  program that uses every facility of the World under every built-in
  fault, must give the same histories on linux/amd64 and darwin/arm64,
  and CI runs it on both. Where a draw multiplies and adds floats, the
  kit writes the product as `float64(a*b)`, which the spec says rounds,
  so arm64 can't fuse it into a multiply-add.
- **Two things can still differ.** Some of the kit's draws use
  `math.Pow`, `Exp` or `Log`, whose last bit can differ between
  architectures; that rarely changes a run, but it can. And your own
  code's floating-point arithmetic: on arm64 the compiler may fuse
  `x*y + z` into one instruction that rounds once, where amd64 rounds
  twice (the spec allows both). A decision taken on such a value (a
  jittered backoff, a load threshold) can then go the other way. Write
  `float64(x*y) + z` where it matters.

So a seed is entropy, not a test case.

## Bundles

A sweep's first failing seed gets a **bundle**: the run reruns that
seed's path once with a recorder and writes a directory
([bundle-complete]):

| File | Holds |
|---|---|
| `manifest.json` | the path, seed and fingerprint, the failure, its faults, settings and coverage, the kit's and Go's versions and the platform |
| `events.jsonl` | every logged line and fault event, with its step, host and process; the failure last |
| `timeline.json`, `index.html` | the run's timeline, and a page of it |
| `stacks.txt` | the run's goroutines when it failed (at most 500) |
| `steps.tsv.gz` | every step: the goroutine, the code it ran between handoffs, the lock or channel it handed off at, the goroutines it woke, and the fingerprint's and the random streams' hashes so far |

A passing sweep records nothing; a failing one pays one rerun
([bundle-zero-cost]). The rerun must reproduce the sweep's fingerprint,
or no bundle is written and the test says why ([bundle-replays]). A
**nondeterministic** seed is rerun four more times recording every
step, each writing a bundle; two runs that played differently are kept
as `A` and `B` beside the seed's bundle directory, for `dst diff`
([nondeterministic-bundles]). The
format is experimental: a reader accepts any `dst-bundle/2.x` and
refuses another major ([bundle-format]).

**Replay** doesn't play the recording back. `dst replay BUNDLE` runs the
bundle's replay command, the test with `-dst.seed` or `-dst.path`, which
runs the same path again from the start, and compares the fingerprint it
prints with the bundle's: equal is the same run, step for step
(`replayed: fingerprint …, as the bundle's`); different means the code,
the kit, Go or the platform changed, and it warns which of the last
three differ before it runs.

## The corpus

`-dst.save` stores each failing path under `testdata/dst/<test>`, with
its fingerprint, why it was kept, the date, and the Go release and kit
version that saved it. `Run` replays the corpus before sweeping
(`-dst.corpus`, on by default), each entry reported as:

- **fails, an exact replay**: the same run fails again;
- **fails, drifted**: the code changed (or Go or the kit, named) and
  the path ran differently, but still fails: a real failure of the
  current code;
- **passes, drifted**: proves nothing about the bug it was kept for;
  `-dst.save` refreshes it;
- **passes, an exact replay**: the same run now passes, so only the
  checks changed: was the bug fixed in the checks alone?

The fingerprint hashes scheduling decisions and events, not the values
the code draws, so a run whose schedule doesn't depend on its data can
change without drifting. In practice data feeds back into scheduling (a
retry, a branch that sends) and the drift shows. Either way a saved path
is a head start, not a regression test: when a sweep finds a bug, also
write a plain test of the code that was wrong.

An entry carries its format's version; one from a newer kit is refused,
saying to update or delete it ([corpus-entry-versioned]).

## The golden: seeds stay the same runs

`internal/determinism` runs a program that uses every facility of the
World at once (goroutines, channels, timers, files, sockets, random
streams) under every built-in fault, and records each of 32 seeds'
history: the trace's fingerprint (the schedule), its steps and simulated
time, and a digest of every value the program read
([one-history-per-seed]). CI compares them with the record in every
lane: in one process at several GOMAXPROCS values, in workers, with and
without `-race`, on each Go release and platform it tests. Its negative
cases plant a decision from the real clock, from a map's order and from
the process's global generator, and the comparison must tell.

For users this is a promise about kit releases: a seed of your test is
the same run on the next release unless the CHANGELOG says seeds moved.
When the golden fails in one lane only, the kit lost determinism there,
a bug. When it fails in every lane the same way, a kit change moved
seeds: existing seeds in every user's tests are now other runs, and a
seed that failed before may not replay. Such a change re-records the
golden and says so in the CHANGELOG.
