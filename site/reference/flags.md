# Flags and options

A test that calls `dsttest.Run` takes `-dst` flags after the package
(`go test ./store -run TestStore -dst.seed=7 -dst.v`). Most of them
override an `Options` field for one invocation, and the rest are for
debugging. `go test -args -help` lists them, and a test fails if this page and the
registered flags disagree.

## Which seeds

| Flag | Default | Does |
|---|---|---|
| `-dst.seeds=N` | `Options.Seeds` (100; 10 with `-short`) | how many seeds to sweep |
| `-dst.first=N` or `random` | `Options.FirstSeed` (1) | the sweep's first seed; `random` picks a fresh one and prints it |
| `-dst.seed=N` | | run only this seed; if it fails, write its bundle as a sweep does |
| `-dst.path=P` | | run only this path: a seed with forks, drops (`~3,c2`) or swaps (`@4821="db/apply#12"`), as a failure or `dst why` prints it; in a shell, in single quotes |
| `-dst.run=K` | 0 (every call) | in a test that calls `Run`, `Sweep`, `Explore` or `Plants` more than once, play only the K-th call (counted from 1); the others return at once with a log line. A failing seed's replay line carries it when the failing call isn't the test's first |
| `-dst.explore=N` | 0 | N guided runs instead of a sweep (`Options.Explore.Runs`) |
| `-dst.exploreby=K` | all | what guided runs steer by: a comma-separated set of `markers`, `order`, `pairs`, `states`, `progress` (`Options.Explore.By`) |

`-dst.seeds`, `-dst.first` and `-dst.keepgoing` change only the sweep
that `dsttest.Run` starts. `Sweep`, `Explore` and `Plants` run the
`Options` they were given, because a planted-bug test or a measurement
means the numbers it set. When one of these flags is set, each of them
says once in `-v` output that it kept its own. `-dst.seed` and
`-dst.path` replay only through `Run`. To replay a path that a `Sweep`
reported, use `dsttest.RunPath`. `-dst.explore` and
`-dst.exploreby` reach `Run`, `Explore` and `Plants`.

## What a run reports

| Flag | Default | Does |
|---|---|---|
| `-dst.v` | off | print the event log, with `-dst.seed` or `-dst.path` |
| `-dst.keepgoing` | off | `Run` sweeps every seed and lists every failure, not the first three (`Options.KeepGoing`) |
| `-dst.shard=MODE` | `auto` | how `Run` splits its seeds across Bazel test shards (`TEST_TOTAL_SHARDS`, `TEST_SHARD_INDEX`): `auto` splits unless the test runner already sharded by test function (`TEST_SHARD_STATUS_FILE` exists), `seeds` always splits, `off` never ([Using Bazel](/guides/bazel)) |
| `-dst.strict` | off | fail a run whose goroutine blocks outside the World (`Options.StrictEscapes`) |
| `-dst.leaks` | off | fail a seed that dropped handles (files, advisory locks, connections, listeners, UDP sockets) while they were still open (`Options.Leaks`, experimental; [Leak detection](/guides/leaks)) |
| `-dst.leaksatexit` | off | also fail a seed for handles still open when a process exited cleanly; implies `-dst.leaks` (`Options.LeaksAtExit`; [Open at a clean exit](/guides/leaks#open-at-a-clean-exit)) |
| `-dst.useafterclose` | off | report use after close and double `Close`, never failing a seed; counts and sites in the sweep summary and `-dst.json` (`Options.UseAfterClose`, experimental; [Use after close](/guides/leaks#use-after-close)) |
| `-dst.lockdep` | off | fail a seed whose goroutines took locks in a cycle of orders, a deadlock another schedule could reach; the run is unchanged (`Options.Lockdep`, experimental; [Lock-order detection](/guides/lockdep)) |
| `-dst.lockdepmax=N` | `0` | the per-run cap on recorded lock orders; `0` is the default, 32768 (`Options.LockdepMaxOrders`, experimental; [the knobs](/guides/lockdep#the-knobs)) |
| `-dst.race` | off | under `go test -race`, fail a seed whose program made a data race, as Go's race detector reports it on the real program; the simulation's own races aren't reported, and the run is unchanged. Each seed runs twice in a worker; without `-race`, or with seeds in the test's process, it is off and the test logs why; a replay line asks for `-race` (`Options.Race`, experimental; [Race detection](/guides/race)) |
| `-dst.bundle=DIR` | `$TEST_UNDECLARED_OUTPUTS_DIR/dst-bundles/` under Bazel, else the temp dir's `dst-bundles/` | where a failing seed's bundle goes; `off` writes none |
| `-dst.json=FILE` or `-` | | write one JSON line per seed run and a summary line per `Run`, `Sweep`, `Explore` or `Plants` call, appending to FILE, or to stdout with `-` ([the records](#json-records)) |

## The corpus

| Flag | Default | Does |
|---|---|---|
| `-dst.save` | off | save failing paths to the corpus (`testdata/dst/`), refreshing drifted entries |
| `-dst.corpus` | on | replay the corpus before sweeping |

## Workers and debugging

| Flag | Default | Does |
|---|---|---|
| `-dst.parallel=N` | GOMAXPROCS, but no more than a quarter of physical memory holds at 512 MiB each (at least 1) | worker processes running seeds at once (`Options.Parallel`). A sweep that memory capped says so in its summary line; 16 GB runs up to 8, 8 GB up to 4, 4 GB up to 2 |
| `-dst.budget=B` | `runs:1000,parked:4000`, heap a quarter of physical memory over the workers, 128 MiB to 1 GiB | when a worker process is replaced: after so many runs, parked goroutines or heap (`k`, `m`, `g`); a part you give replaces only that part. `heap` is also the most a single seed's memory may grow while it runs: past it the seed fails as a `[limit]` `heap:` error (`heap:0` turns the limit and the replacement off) |
| `-dst.freshpools` | off | empty the process-wide pools (`sync.Pool`s in libraries) before every seed in a worker: two GCs per seed (about a millisecond), so a seed's schedule doesn't depend on the seeds its worker ran before. Turn it on when the determinism checks report seeds whose fresh-process rerun differs, or with `-dst.leaks` ([why](/internals/leaks#why-the-run-is-unchanged)) (`Options.FreshPools`) |
| `-dst.breakat=N` | | with `-dst.seed` or `-dst.path`: stop in a debugger at the start of step N, or (experimental) at a moment such as `fault 4` or `prev kv/main#2`, with `-dst.momentsfrom`. `dst debug BUNDLE MOMENT` starts Delve with it |
| `-dst.momentsfrom=DIR` | | with `-dst.breakat=MOMENT`: the failure bundle the moment is resolved in, by the resolver `dst explain` uses; a moment that names nothing stops at `-dst.from` with the error in `dsttest.debugWhere` |
| `-dst.from=STEP` | | with `-dst.breakat=MOMENT`: the step that `prev G`, `waker`, `wake-step` and `+3` count from (default: the failing step) |
| `-dst.at=N` | | with `-dst.seed` or `-dst.path` and `-dst.json=FILE` (experimental): stop at the start of step N, on the scheduler between steps, and write the cluster there (each goroutine's wait, waker and stack, the faults active, the components' descriptions) as one JSON line to the file. The run isn't failed. `dst explain BUNDLE MOMENT` runs it on a cached test binary |
| `-dst.athash=H:S` | | with `-dst.at`: the bundle's decision and stream hashes at that step, in hex; when the run's differ, the capture carries its step log, so `dst explain` can name the first step that differs |
| `-dst.why=FILE` | | (experimental, internal-facing) the request `dst why BUNDLE` writes: fork the failing path's run at chosen steps through the test's worker processes, find when the failure became certain, what it needs and what single change avoids it, and write the answer to the file the request names |
| `-dst.inprocess` | off | debugging only: run a sweep's seeds in the test's process, for a debugger; no isolation, no rerun in another process |

### JSON records

Each line `-dst.json` writes is one JSON object. A `Run`, `Sweep`,
`Explore` or `Plants` call (each plant's sweep is one) writes a
`"kind":"seed"` record for every run, in run order, then one
`"kind":"summary"`. Every record carries `"schema"`, which changes only
when a field changes meaning or goes away. A reader should ignore fields
it doesn't know. With `-`, pick out the lines that start with
`{"kind":` from among go test's own.

| Seed record field | Is |
|---|---|
| `test`, `call`, `index` | the test, which call in it (0 first), and the run's position in the sweep |
| `seed`, `path` | the seed, and the path (`-dst.path`'s value; the seed itself, unless an exploration forked it) |
| `outcome` | `pass` or `fail` |
| `failure` | with `fail`: `kind` (`always`, `final`, `stuck`, `unfinished`, `deadlock`, `escape`, `panic`, `race`, `leak`, `ended`, `misuse`, `limit`, `lockorder` or `fail`), `check` for a check's failure, and `message`, the whole error as the report prints it |
| `replay` | the command that reruns this seed with its event log |
| `bundle` | the bundle's directory, for the seed the report wrote one for (`dst explain DIR`) |
| `fingerprint`, `steps`, `sim_ns`, `wall_ns` | the run's fingerprint, scheduling steps, and simulated and real time |
| `coverage`, `features`, `nil_worlds` | its marker counts (`Sometimes`, `Mark`, the runner's), feature settings and `dst.Or` sites |
| `use_after_close` | with `-dst.useafterclose` and at least one event: the seed's groups, each with `kind`, `op`, `handle_kind`, `name`, `host`, `incarnation`, `close_site`, `use_site` and `count`, in a fixed order. Reporting only: the outcome is unchanged ([guide](/guides/leaks)) |

The summary has `test`, `call`, `first_seed`, `runs`, `failures`, `ok`
(nothing was wrong), `nondeterministic` (`seed`, `step`, and each run's
outcome as `a` and `b`), `never_happened` (behaviours `Sometimes`
declared that no run reached), `steps`, `sim_ns` and `wall_ns`. The Go
types are [`dsttest.SeedRecord`](https://pkg.go.dev/github.com/prince776/go-dst-kit/dsttest#SeedRecord)
and `dsttest.SummaryRecord`. The `use_after_close` field and the `leak` failure
kind are additions, so the schema stays 2.

## Options

<<< @/snippets/reference/reference_test.go#options

Guided exploration's [options](/guides/guided-exploration#the-knobs)
and [algorithm](/internals/explorer) have their own pages.

## Faults

`Options.Faults` is a `fault.Mix`, made with `fault.Enable(names...)`.
A name enables its whole family: `disk.errors` enables every
`disk.errors.*` fault. `dsttest.DefaultFaults()` is a broad mix to start
from. [Out of the box](/start/out-of-the-box) lists each built-in fault
and what it catches, and [the fault model](/reference/fault-model) says
what each one does and which ones `DefaultFaults()` leaves out.
