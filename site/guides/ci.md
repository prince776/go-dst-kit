# Running in CI

You need this when you're putting simulation tests in CI: how many seeds
on each push, how many at night, and what to keep when one fails.

A simulation test is an ordinary Go test, so CI runs it like any other.
The questions are how many seeds, from where, and what to keep when one
fails. [Chapter 7 of the tutorial](/tutorial/7-ci-and-guided-exploration)
sets up both budgets for one test.

## Two budgets: every push, and every night

```sh
go test ./...                                         # every push: the fixed seeds 1 to 100
go test ./... -dst.seeds=20000 -dst.first=random      # nightly: a fresh range every night
```

**On every push**, a fixed range of seeds (`Options.Seeds`, default 100,
and 10 with `-short` when the test leaves it unset) is a regression
gate. It's the same histories every time,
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

## The flags CI uses

`-dst.seeds` and `-dst.first` size and place the sweep, `-dst.keepgoing`
lists every failing seed, `-dst.save` keeps them, and `-dst.json=FILE`
writes one JSON line per run, and a summary, for tools. Every flag is in [Flags and
options](/reference/flags).

## Things that make CI lie

- **Seeds replay only on the same code.** A seed is entropy, not an input:
  change the code (or regenerate with a newer `dstmigrate`) and it explores
  a different history.
- **Inputs that change per process.** Keys generated at test start,
  crypto that reads a variable number of random bytes: anything that
  differs between processes breaks replay across processes. Load fixed
  test keys from testdata. The runner reruns its first seeds in another
  process to catch this ([A seed that runs differently
  twice](/guides/debugging#_6-a-seed-that-runs-differently-twice)).
- **Dates.** Each seed draws when its clocks start: in half the seeds a
  random instant in 2030, in the other half just before a midnight, the
  first of a month or a new year, so the boundary falls inside the run.
  Host clocks are slightly apart on top of that. `Options.Start` pins it.
