# Detectors

Some bugs rarely show as a failure. A handle that is never closed does
nothing wrong until a process runs out of descriptors. Two locks taken in
opposite orders deadlock only when timing lines up.

A **detector** watches a run for one such class of bug. It is off until
you ask for it, and it doesn't change the run: the same seed takes the
same steps with a detector on or off.

```sh
go test -dst.leaks -dst.lockdep ./...
```

Race detection is the one that differs. It needs a `-race` build, and it
runs each seed twice: once to find races, once to run the checks
([the two passes](/guides/race#how-it-s-controlled)).

## The detectors

| Detector | Finds | Flag / Option | On a finding | Extra cost | Page |
|---|---|---|---|---|---|
| Leaks | a handle dropped while still open (a World handle, or a fake's resource registered with `dst.Opened`) | `-dst.leaks`, `Leaks` | fails the seed | about 3 ms a seed in a restart-heavy example | [Leak detection](/guides/leaks) |
| Open at exit | a handle still open when a process exits cleanly | `-dst.leaksatexit`, `LeaksAtExit` | fails the seed | same as leaks | [Leak detection](/guides/leaks#how-it-s-controlled) |
| Use after close | a call on a handle another goroutine closed, a double `Close` | `-dst.useafterclose`, `UseAfterClose` | reports only | within noise | [Leak detection](/guides/leaks#how-it-s-controlled) |
| Lock order | two locks taken in a cycle of orders | `-dst.lockdep`, `Lockdep` | fails the seed | about 20% in a loop that only takes locks | [Lock-order detection](/guides/lockdep) |
| Races | the program's data races, as Go's race detector reports them on the real program | `-dst.race`, `Race` (under `go test -race`) | fails the seed | two runs a seed under `-race`: 1.6x to 9x a `-race` run without it | [Race detection](/guides/race) |

## What they share

| | |
|---|---|
| **Turning on** | A flag turns a detector on for a sweep you run by hand. The `Options` field turns it on for everyone who runs the test, CI included. Use the field for CI. |
| **A finding** | The seed fails at its end. The error's kind is the detector's: `leak`, `lockorder` or `race`. |
| **A seed that failed on its own** | Its failure stays first, with its kind and signature. The findings follow it. `errors.As` finds each finding's type either way. |
| **Several detectors in one seed** | One error holds all their findings. |
| **Replay** | A replay line carries the detector flags you gave on the command line, so a replay finds the same things. An `Options` field needs no flag. |
| **Sweep summary** | A detector that is on prints one summary line at the end of a sweep. |
| **Status** | Experimental. The options and flags may change in any release. |

The summary lines look like this:

```text
leaks: 100 seeds: 2 handles leaked, 0 open at a clean exit, in 2 seeds
lockdep: 100 seeds: max 5575 locks, 6014 orders in a seed; 0 findings, 0 excused
race detection: 20 seeds, 5309 race reports in their race passes, 0 kept (0 seeds failed by them); dropped: 4988 device code on both sides, 7 on the scheduler's goroutines, 298 in the kit's code, 16 between test files
```

How findings are joined to a failure is in [How leak detection
works](/internals/leaks#failing-a-seed).

Next: [Leak detection](/guides/leaks).
