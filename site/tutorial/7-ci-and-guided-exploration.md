# 7. CI and guided exploration

The store's test is finished: the store, its replica and a faked index,
every fault the earlier chapters turned on, and three checks. What's left is how it
runs. This chapter sets up two budgets, a fast one on every push and a
wide one every night, and then a third for when the nightly sweep has
gone quiet: guided exploration. The code is in
[`examples/tutorial/ch7`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch7).

## Every push

Until now each test set `Seeds: 100`. Leave it unset instead:

<<< @/../examples/tutorial/ch7/kv_test.go#opts

The default is 100 seeds, and 10 under `go test -short`, so a developer's
quick run stays quick and CI can choose:

```text
$ go test -short -run TestStore -v
    10 seeds from 1: 3m20s simulated in 877ms (228x), 550799 steps
--- PASS: TestStore (0.88s)
```

The seeds on a push are fixed: always 1 to 100. The same code runs the
same histories, so a failure there means the change broke something,
and its replay line reproduces it on any machine.

The planted-bug tests from the earlier chapters run with the rest. Each
asserts that a check still catches the bug it was written for, so a
change that blinds a check fails CI instead of quietly passing every
seed. [Proving your checks work](/guides/proving-checks) covers putting
plants behind a build tag, so they never reach production code.

## Every night

Fixed seeds only ever explore the same histories. The nightly job runs a
fresh range instead:

```text
$ go test -run TestStore -v -dst.seeds=200 -dst.first=random
    200 seeds from 4370870558018778: 1h6m40s simulated in 8.799s (455x), 8374315 steps
--- PASS: TestStore (8.80s)
```

`-dst.first=random` picks the first seed and prints it, and a failing
seed's replay line names it, so a nightly failure reproduces like any
other. Set `-dst.seeds` to what the night can afford: most bugs in the
[field notes](/case-studies/) were found by volume.
`-dst.save` keeps failing paths in `testdata/dst/`, where every later
run replays them first ([Running in CI](/guides/ci)).

## Guided exploration

Every seed starts its history from scratch. That's why a sweep finds
common bugs fast, and also why it rarely reaches a state that needs
several unlikely things in a row. Guided exploration notices when a run
reaches something few runs have, and continues from there, many times,
each with fresh randomness.

It steers by what the runs report. The runner already marks every
fault it injects and what each crash lost ("a crash lost an unsynced
write"). The rest comes from you: markers for rare situations
(`h.Sometimes`), a coarse hash of the system's state (`h.State`), and
progress quantities, numbers whose high-water mark measures how far a
run has got into dangerous ground. For this store a good one is how
many writes are waiting on the index. It climbs while the index is down,
and the store exports it anyway, as a gauge:

<<< @/../examples/tutorial/ch7/kv.go#gauge

<<< @/../examples/tutorial/ch7/kv_test.go#progress

`-dst.explore=N` runs N guided runs in place of the sweep:

```text
$ go test -run TestStore -v -dst.explore=300
    300 seeds from 1: 1h40m0s simulated in 55.188s (109x), 21004571 steps
          a fork struck                                       74 seeds ( 24.7%)       92 times
    progress (highest reached): writes waiting on the index 249
--- PASS: TestStore (55.19s)
```

Some runs forked from others, and a fork that **struck** injected a
fault right after the fork, where the interesting state was. Still, a
plain sweep of 300 seeds reached the same 249, in 22 seconds instead of
55. That's the honest result for a store like this one: every bug the
tutorial planted shows up within a few seeds, and a sweep finds such
bugs faster than guidance does. Guidance pays on bugs a sweep finds once
in 1,000 seeds or less: on rosedb's rarest planted bugs it was 1.8× to
17× faster, and it found raft bugs no 1,000-seed sweep reached ([the
measurements](/guides/guided-exploration#when-it-pays)). So run the sweep first,
and give exploration the budget once the sweep has gone quiet.
[Finding rare bugs](/guides/guided-exploration) covers when it pays,
choosing what it steers by, and measuring whether it worked.

## Where next

That's the tutorial: a store tested across hosts, a network, disks,
crashes, a faked service, a failing seed and CI. The guides go deeper,
one job each:

- adopting the kit on existing code: [Migrating your code](/guides/migrating);
- writing tests that find bugs: [Designing the workload](/guides/workload)
  and [Checks that mean something](/guides/checks);
- understanding a failure: [When a seed fails](/guides/debugging).

[What you get out of the box](/start/out-of-the-box) lists every fault,
detector and tool, with links.
