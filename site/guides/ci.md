# Running in CI

A simulation test is an ordinary Go test, so it runs in your CI like any
other. The questions are how many seeds to run on each push, what longer
runs to add, how to use guided exploration, and what to keep when a seed
fails. [Chapter 7](/tutorial/7-ci-and-guided-exploration) of the
tutorial sets up the sweep budgets and exploration.

## Where sweeps and exploration fit

Sweeps and [guided exploration](/guides/guided-exploration) find
different bugs, so a system's CI uses both:

```sh
go test ./...                                        # push gate: the fixed seeds 1 to 100
go test ./store -run '^TestStore$' -dst.seeds=5000 \
    -dst.first=random -dst.keepgoing                 # a longer sweep, from a fresh first seed
go test ./store -run '^TestStore$' -dst.explore=2000 \
    -dst.first=random -dst.keepgoing                 # an exploration run
```

**The push gate** runs a fixed range of seeds. That is `Options.Seeds`,
or when it is unset, 100 seeds (10 with `-short`). The fixed range makes
it a regression gate: a failure means the code changed.

**A longer sweep** from a random first seed explores new histories, and
finds the common bugs fast. `-dst.first=random` prints the range it
chose, and each failure prints its replay command. Run it as often as
you have time for, on a schedule or on demand.

**An exploration run** continues from rare states, and finds the bugs a
sweep reaches too rarely. `-dst.explore=N` makes N guided runs in place
of the sweep, and it combines with `-dst.keepgoing`, to list every
failure, and with `-dst.first=random`, which starts it from a fresh
base seed (printed). It ignores `-dst.seeds`: N sets the count. It can
also run on the push gate with a small N, on its own schedule, or by
hand when you add a marker.

The `-dst.seeds`, `-dst.first` and `-dst.keepgoing` flags change only
sweeps started by `dsttest.Run`. So `go test ./... -dst.seeds=N`
stretches every correctness sweep, and leaves planted-bug tests and
measurements as they are written. Even so, give each long-running test
its own seed count, as in the commands above. A seed can cost anything
from milliseconds to seconds, so a single N runs a cheap test too
briefly and an expensive one far past its budget. Size each count to a
few minutes.

Under Bazel, see [Using Bazel](/guides/bazel) for shards, the test
timeout and where bundles go.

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
