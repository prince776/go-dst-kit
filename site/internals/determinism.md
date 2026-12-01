# Determinism and replay

Replay is the promise everything else depends on. A failure you can't
reproduce is a flake, and a flake you can't debug. This page covers how a
run becomes a pure function of its seed, how the library checks that it
really is, and what happens when it isn't.

## Where nondeterminism comes from, and where it goes

A Go program's behaviour depends on the scheduler, the clock, random
numbers, the disk, the network and map iteration order. A simulated World
takes over all but the last:

| Source | In a simulation |
|---|---|
| which goroutine runs | the scheduler, from the seed |
| the clock | virtual time, advanced by the scheduler |
| `w.Rand()`, `w.MathRand()` | per-process streams seeded from the run's seed |
| the disk, the network | simulated, with faults from the seed |
| `GOMAXPROCS`, `NumCPU` | drawn per seed (1, 2, 4 or 8) |
| map iteration order | **not controlled.** Sort keys if order decides behaviour |

Anything that bypasses the World (a raw goroutine, `time.Now`,
`math/rand`, real I/O) is outside this table, and outside the
simulation's control.

## Checking determinism

A claim of determinism is cheap, so the runner tests it:

- The **first few seeds** of every sweep (`Options.DeterminismChecks`,
  default 5), and **every failing seed**, run twice in the same process,
  and the runner compares their fingerprints.
- One seed is also re-run in a **fresh process** of the test binary
  (`-dst.xprocess`, on by default). That catches inputs that differ
  between processes, like keys generated at test start, which a same-process
  rerun can't see.

The **fingerprint** is a hash of every scheduling decision, timer and
traced event, so two runs with the same fingerprint made the same
decisions. Every 1,000 steps the scheduler records a checkpoint of it.

## Locating a divergence

When two runs of a seed differ, the checkpoints narrow it to within 1,000
steps. To pin it to one step, the runner reruns the seed up to four times
with **step recording** on: for every step, it records the fingerprint,
the goroutine that ran, the code site it resumed at, the code site where
the previous goroutine handed off, and the state of every random stream.
Recording changes no decision; it's a stack walk per step, used only
here.

It then compares two runs step by step and reports the first step where
they differ, saying in what:

- **the scheduling decisions:** a different goroutine ran, or a timer
  fired at a different time;
- **the code that ran:** the same goroutine took a different path;
- **the random draws:** the code drew a different number of random values;
- **the time.**

along with each run's goroutine and code sites around that step. The code
that ran just before is where to look: it decided something the seed
didn't.

## Paths

A failing run is reported as a **path**: a seed, plus any forks. A fork
says "at this point, continue with this new seed":

```text
17                                   a plain seed
17/"leader elected"#2:99             after the 2nd Sometimes("leader elected"), continue with seed 99
9014/@3783:6272193282253205629!      at step 3783, continue with that seed, and strike (inject a fault)
13725~3,7                            seed 13725 with fault events 3 and 7 left out
```

Forking reseeds every stream of choices from the fork's seed, each by its
label, so the run up to the fork is replayed exactly and everything after
it is new. Guided exploration builds its runs as paths, which is why every
run it makes replays on its own.

## What replay promises, and what it doesn't

A path replays exactly given **the same code**: your code and the library
version. Change either, and the same seed explores a different history.

Today it also needs **the same CPU architecture**. On arm64 the Go
compiler may fuse a floating-point `x*y + z` into one instruction that
rounds once, where amd64 rounds twice, and the spec allows both. A few of
the simulation's random draws use such arithmetic, so a seed can run
slightly differently on a Mac and on a Linux CI machine.

That's why a seed is entropy, not a test case. The corpus
(`-dst.save`) stores each failing path with its trace, so after a change
it can tell you whether a replay is **exact** or has **drifted**. A
drifted failure is still a real failure of the current code. A drifted
pass tells you nothing about whether the bug is fixed.
