# Running in CI

A simulation test is an ordinary Go test, so it runs in your CI like any
other. The questions are how many seeds to run on each push, how many
to run at night, and what to keep when a seed fails. [Chapter
7](/tutorial/7-ci-and-guided-exploration) of the tutorial sets up both
budgets.

## Two budgets: every push, and every night

These two commands are the whole setup. The first runs on every push,
and the second runs nightly:

```sh
go test ./...                                        # every push: the fixed seeds 1 to 100
go test ./store -run '^TestStore$' -dst.seeds=5000 \
    -dst.first=random -dst.keepgoing                 # nightly: one line per sweep test
```

**On every push**, the tests run a fixed range of seeds. That is
`Options.Seeds`, or when it is unset, 100 seeds (10 with `-short`). The
fixed range makes it a regression gate: a failure means the code
changed.

**Every night**, a long sweep from a random first seed explores new
histories. This is where most bugs are found. `-dst.first=random`
prints the range it chose, and each failure prints its replay command.

The `-dst.*` flags change only sweeps started by `dsttest.Run`. So
`go test ./... -dst.seeds=N` stretches every correctness sweep, and
leaves planted-bug tests and measurements as they are written. Even so,
give each nightly test its own seed count, as in the command above. A
seed can cost anything from milliseconds to seconds, so a single N runs
a cheap test too briefly and an expensive one far past its budget. Size
each count to a few minutes.

## Keeping what failed: the corpus

```sh
go test -run TestStore -dst.save
```

This command saves the paths of failing runs to `testdata/dst/<Test>/`.
Commit them. `dsttest.Run` replays this corpus before every sweep, the
same way `go test` runs `testdata/fuzz`. Each replay is one of two
kinds:

- **Exact:** the same run as when it was saved. The entry stores the
  run's trace to check this.
- **Drifted:** the code has changed, so it is a different run with the
  same faults and features. A drifted failure is still a real failure,
  but a drifted pass says nothing about whether the bug is fixed.
  `-dst.save` refreshes the trace.

So a saved path is a head start, not a regression test. Also write a
plain test for each bug.

## Proving the checks in CI

Run the [planted-bug proofs](/guides/proving-checks) as a job of their
own, so that a check which stops catching its bug fails the build:

```sh
go test -tags dstbugs -run TestChecksCatchTheirBugs ./...
```

## The flags CI uses

- `-dst.seeds` and `-dst.first` set how many seeds `Run`'s sweep runs,
  and where it starts.
- `-dst.keepgoing` lists every failing seed.
- `-dst.json=FILE` writes a JSON line per run, and a summary.

All flags are in [Flags and options](/reference/flags).

## Things that make results misleading

- **Seeds replay only on the same code.** A seed is a source of
  randomness, not an input. If you change the code, or regenerate it
  with a newer `dstmigrate`, the same seed explores a different
  history.
- **Inputs made per process** break replay, such as keys generated when
  the test starts, or crypto code that reads a variable number of
  random bytes. Load fixed test keys from `testdata` instead. The runner
  [reruns its first seeds in another
  process](/guides/debugging#_6-a-seed-that-runs-differently-twice) to
  catch this.
- **Dates.** Half the seeds start their clocks at a random instant in
  2030. The others start just before a midnight, the first of a month,
  or a new year. Host clocks also differ slightly from each other. Set
  `Options.Start` to pin the start time.
