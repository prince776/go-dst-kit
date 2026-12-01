# Running in CI

A simulation test is an ordinary Go test, so CI runs it like any other.
The question is how many seeds, from where, and what to keep when one
fails.

## Two budgets: every push, and every night

```sh
go test ./...                                         # every push: a few hundred fixed seeds
go test ./... -dst.seeds=20000 -dst.first=random      # nightly: a fresh range every night
```

**On every push**, a fixed range of seeds (`Options.Seeds`, default 100,
10 with `-short`) is a regression gate. It's the same histories every time,
so a failure means the code changed.

**Nightly**, a long sweep from a random first seed explores histories no
one has run yet. `-dst.first=random` prints the seed range it chose, and
any failure prints its exact replay command. Most bugs in the case
studies were found by volume, so this budget is where they come from.

## Keeping what failed: the corpus

```sh
go test -run TestStore -dst.save
```

saves the sweep's failing paths to `testdata/dst/<Test>/`. Commit them.
`dsttest.Run` replays the corpus before every sweep, the way `go test`
runs `testdata/fuzz`.

Each entry stores the run's trace, so a replay is one of:

- **exact:** the same run as when it was saved, so a failure is the same
  failure;
- **drifted:** the code changed, so the same path is now a different run
  (with the same faults and features). A drifted failure is still a real
  failure of the current code. A drifted entry that passes says nothing
  about whether its bug is fixed. `-dst.save` refreshes its trace.

So a saved path is a head start, not a regression test. When a sweep
finds a bug, also write a plain test that targets it.

## Proving the checks in CI

Run the [planted-bug proofs](/guides/proving-checks) as their own job,
with the build tag:

```sh
go test -tags dstbugs -run TestChecksCatchTheirBugs ./...
```

A check that stops catching its bug fails the build, so the sweep can't
quietly lose its teeth.

## Useful flags

| Flag | Does |
|---|---|
| `-dst.seeds=N` | sweep N seeds |
| `-dst.first=N` or `random` | first seed of the sweep |
| `-dst.seed=N` | run one seed |
| `-dst.path=P` | replay one path (a seed with forks) |
| `-dst.v` | print the event log (with `-dst.seed` or `-dst.path`) |
| `-dst.keepgoing` | list every failing seed, not just the first few |
| `-dst.parallel=N` | seeds run at once (default GOMAXPROCS) |
| `-dst.explore=N` | guided exploration with N runs instead of a sweep |
| `-dst.save` | save failing paths to the corpus |
| `-dst.corpus=false` | skip replaying the corpus |
| `-dst.json=FILE` | one JSON line per run, for tools like dstbench |

All of them are in [Flags and options](/reference/flags).

## Things that make CI lie

- **Seeds replay only on the same code.** A seed is entropy, not an input:
  change the code (or regenerate with a newer `dstmigrate`) and it explores
  a different history.
- **Inputs that change per process.** Keys generated at test start,
  crypto that reads a variable number of random bytes: anything that
  differs between processes breaks replay across processes. Load fixed
  test keys from testdata. The runner re-runs a seed in a fresh process
  to catch this (`-dst.xprocess`, on by default).
- **Dates.** Each seed draws when its clocks start: in half the seeds a
  random instant in 2030, in the other half just before a midnight, the
  first of a month or a new year, so the boundary falls inside the run.
  Host clocks are slightly apart on top of that. `Options.Start` pins it.
