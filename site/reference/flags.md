# Flags and options

A test that calls `dsttest.Run` takes `-dst` flags after the package
(`go test ./store -run TestStore -dst.seed=7 -dst.v`). Most override an
`Options` field for one invocation; the rest are for debugging.
`go test -args -help` lists them, and a test fails if this page and the
registered flags disagree.

## Which seeds

| Flag | Default | Does |
|---|---|---|
| `-dst.seeds=N` | `Options.Seeds` (100; 10 with `-short`) | how many seeds to sweep |
| `-dst.first=N` or `random` | `Options.FirstSeed` (1) | the sweep's first seed; `random` picks a fresh one and prints it |
| `-dst.seed=N` | | run only this seed |
| `-dst.path=P` | | run only this path: a seed with forks, as a guided failure prints it |
| `-dst.explore=N` | 0 | N guided runs instead of a sweep (`Options.Explore`) |
| `-dst.explore.by=K` | all | what guided runs steer by: a comma-separated set of `markers`, `order`, `pairs`, `states`, `progress` (`Options.ExploreBy`) |

## What a run reports

| Flag | Default | Does |
|---|---|---|
| `-dst.v` | off | print the event log, with `-dst.seed` or `-dst.path` |
| `-dst.keepgoing` | off | sweep every seed and list every failure, not the first three (`Options.KeepGoing`) |
| `-dst.strict` | off | fail a run whose goroutine blocks outside the World (`Options.StrictEscapes`) |
| `-dst.bundle=DIR` | the temp dir's `dst-bundles/` | where a failing seed's bundle goes; `off` writes none |
| `-dst.json=FILE` | | append one JSON line per run, for tools such as dstbench |

## The corpus

| Flag | Default | Does |
|---|---|---|
| `-dst.save` | off | save failing paths to the corpus (`testdata/dst/`), refreshing drifted entries |
| `-dst.corpus` | on | replay the corpus before sweeping |

## Workers and debugging

| Flag | Default | Does |
|---|---|---|
| `-dst.parallel=N` | GOMAXPROCS | worker processes running seeds at once (`Options.Parallel`) |
| `-dst.budget=B` | `runs:1000,parked:4000,heap:1g` | when a worker process is replaced: after so many runs, parked goroutines or heap |
| `-dst.breakat=N` | | with `-dst.seed` or `-dst.path`: stop in a debugger at the start of step N |
| `-dst.inprocess` | off | debugging only: run a sweep's seeds in the test's process, for a debugger; no isolation, no rerun in another process |

Flags removed or renamed since v0.2.0 are in the [changelog](/reference/changelog).

## Options

<<< @/snippets/reference/reference_test.go#options

Guided exploration's [options](/guides/guided-exploration#the-knobs)
and [algorithm](/internals/explorer) have their own pages.

## Faults

`Options.Faults` is a `fault.Mix`: `fault.Enable(names...)`, where a name
enables its family (`disk.errors` is every `disk.errors.*`).
`dsttest.DefaultFaults()` is a broad mix to start from. [Out of the
box](/start/out-of-the-box) lists each built-in fault and what it
catches; [the fault model](/reference/fault-model) says what each does
and which `DefaultFaults()` leaves out.
