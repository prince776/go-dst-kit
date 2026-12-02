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

Today it also needs **the same CPU architecture**. On arm64 the Go
compiler may fuse a floating-point `x*y + z` into one instruction that
rounds once, where amd64 rounds twice; the spec allows both. A few random
draws use such arithmetic, so a seed can run slightly differently on a
Mac and on Linux CI.

So a seed is entropy, not a test case. The corpus (`-dst.save`) stores
each failing path with its trace and, after a change, tells you whether
a replay is **exact** or **drifted**. A drifted failure is still a real
failure of the current code; a drifted pass says nothing about the fix.
