# Adopting DST in an existing Go codebase

You don't convert a codebase in one go. Each step below pays for itself,
and you can stop after any of them.

## 1. Inject the platform

Replace direct uses of the outside world with `platform` interfaces passed
in through constructors:

| Find | Replace with |
|---|---|
| `time.Now()` | `platform.Clock` |
| `math/rand`, `crypto/rand` (where it decides behaviour) | `platform.Rand` |
| `os.Create`, `os.OpenFile`, `os.Rename`, `f.Sync()` | `platform.FS` |
| sockets, HTTP clients between your own nodes | `platform.Transport` |

This is mechanical, and agents do it well. Even before anything else
changes, tests get more reproducible, and the FS contract
(`platform/platformtest`) tells you whether your code relied on behaviour
POSIX doesn't promise.

## 2. Bridge with synctest where goroutines remain

For packages that still start goroutines, Go 1.25's `testing/synctest`
with fake network and files gives fake time and flake-free timeouts. It is
not deterministic scheduling, but it is a useful step.

## 3. Convert the core, one component at a time

Pick the component where a bug costs most (it persists state, replicates,
elects, schedules, retries) and turn it into a state machine
(`goroutines-to-state-machines.md`). Keep the goroutines in a small
production driver around it. Leave the rest of the codebase as it is.

## 4. Write the harness

A `dstkit.RunFunc` that builds the simulated world from a seed, runs it
and checks it (`writing-a-harness.md`). Start with few oracles, plant a
known bug, and make sure a sweep finds it before trusting a green sweep.

## 5. Keep it from sliding back

- Run `dstkit.CheckDeterminism` on a band of seeds in CI. Any goroutine,
  clock read or map-order leak that creeps back shows up as a divergence.
- Ban `go` statements, `time.Now`, `os`, `net` and global randomness in the
  converted packages by review or a lint.
- Run a long sweep nightly; a failing seed is a reproducible bug report.

## What stays outside

A dependency that starts goroutines or does its own I/O can't be
simulated by this approach. Wrap it behind an interface with a fake whose
contract tests also run against the real thing, or simulate around it
with gosim or Antithesis (see `research.md`).
