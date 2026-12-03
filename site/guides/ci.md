# Running in CI

A simulation test is an ordinary Go test. The CI questions are how many
seeds on each push, how many at night, and what to keep when one fails
([chapter 7](/tutorial/7-ci-and-guided-exploration) sets up both
budgets).

## Two budgets: every push, and every night

```sh
go test ./...                                        # every push: the fixed seeds 1 to 100
go test ./store -run '^TestStore$' -dst.seeds=5000 \
    -dst.first=random -dst.keepgoing                 # nightly: one line per sweep test
```

**On every push**, a fixed seed range (`Options.Seeds`, default 100, or
10 with `-short` if unset) is a regression gate: a failure means the
code changed.

**Nightly**, a long sweep from a random first seed explores new
histories; most case-study bugs came from it. `-dst.first=random`
prints the range it chose; each failure prints its replay command.

The flags reach `dsttest.Run` alone, so `go test ./... -dst.seeds=N`
stretches every correctness sweep and leaves planted bugs and
measurements as written. Still, name each test with its own seed count:
seeds cost from milliseconds to seconds, so one N leaves a cheap test
short or a dear one far past its budget. Size each count to a few
minutes; the kit's own nightly is
[`scripts/nightly.sh`](https://github.com/prince776/go-dst-kit/blob/main/scripts/nightly.sh).

## Keeping what failed: the corpus

```sh
go test -run TestStore -dst.save
```

saves failing paths to `testdata/dst/<Test>/`. Commit them.
`dsttest.Run` replays the corpus before every sweep, as `go test` runs
`testdata/fuzz`. Each replay is:

- **exact:** the same run as when saved (the entry stores its trace);
- **drifted:** the code changed, so it's a different run with the same
  faults and features. A drifted failure is still real; a drifted pass
  says nothing about the fix. `-dst.save` refreshes the trace.

So a saved path is a head start, not a regression test: also write a
plain test for each bug.

## Proving the checks in CI

Run the [planted-bug proofs](/guides/proving-checks) as their own job,
so a check that stops catching its bug fails the build:

```sh
go test -tags dstbugs -run TestChecksCatchTheirBugs ./...
```

## The flags CI uses

`-dst.seeds` and `-dst.first` size and place `Run`'s sweep, `-dst.keepgoing`
lists every failing seed, `-dst.json=FILE` writes a JSON line per run
and a summary. All flags: [Flags and options](/reference/flags).

## Things that make CI lie

- **Seeds replay only on the same code.** A seed is entropy, not an
  input: change the code (or regenerate with a newer `dstmigrate`) and it
  explores a different history.
- **Per-process inputs,** such as keys generated at test start or crypto
  reading a variable number of random bytes, break replay. Load fixed
  test keys from testdata. The runner [reruns its first seeds in another
  process](/guides/debugging#_6-a-seed-that-runs-differently-twice) to
  catch this.
- **Dates.** Half the seeds start their clocks at a random instant in
  2030, the rest just before a midnight, a month's first or a new year.
  Host clocks also differ slightly. `Options.Start` pins it.
