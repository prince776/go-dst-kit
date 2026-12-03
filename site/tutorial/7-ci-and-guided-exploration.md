# 7. CI and guided exploration

The test is finished. This chapter sets how it runs: a fast budget on
every push, a wide one nightly, and guided exploration once the nightly
sweep goes quiet. The code is in
[`examples/tutorial/ch7`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch7).

## Every push

Leave `Seeds` unset:

<<< @/../examples/tutorial/ch7/kv_test.go#opts

The default is 100 seeds, or 10 under `go test -short`:

<!-- recorded: examples/tutorial/ch7 -->
```text
$ go test -short -run TestStore -v
    10 seeds from 1: 3m20s simulated in 877ms (228x), 550799 steps
--- PASS: TestStore (0.88s)
```

A push always runs seeds 1 to 100, so a failure means the change broke
something, and its replay line reproduces it anywhere.

The planted-bug tests run too, so a change that blinds a check fails CI.
They keep their own seeds: `-dst.seeds` and `-dst.first` reach `Run`
alone.
[Proving your checks work](/guides/proving-checks) keeps plants out of
production with a build tag.

## Every night

Nightly, run a fresh range:

```text
$ go test -run TestStore -v -dst.seeds=200 -dst.first=random
    200 seeds from 4370870558018778: 1h6m40s simulated in 8.799s (455x), 8374315 steps
--- PASS: TestStore (8.80s)
```

`-dst.first=random` prints the first seed, and failures name theirs, so
they reproduce. Set `-dst.seeds` to what the night affords: most bugs in
the [field notes](/case-studies/) were found by volume. `-dst.save`
keeps failing paths in `testdata/dst/` for later runs to replay first
([Running in CI](/guides/ci)).

## Guided exploration

A sweep finds common bugs fast but rarely reaches a state that needs
several unlikely things in a row. Guided exploration notices when a run
reaches something rare, and continues from there many times.

It steers by the runner's fault markers and yours: rare situations
(`h.Sometimes`), a coarse state hash (`h.State`), and progress
quantities whose high-water mark shows how deep a run got. Here, writes
waiting on the index climb while it's down, and the store already
exports that gauge:

<<< @/../examples/tutorial/ch7/kv.go#gauge

<<< @/../examples/tutorial/ch7/kv_test.go#progress

`-dst.explore=N` runs N guided runs in place of the sweep:

<!-- recorded: examples/tutorial/ch7 -->
```text
$ go test -run TestStore -v -dst.explore=300
    300 seeds from 1: 1h40m0s simulated in 1m16.536s (78x), 21215602 steps
          a fork struck                                       68 seeds ( 22.7%)       76 times
    progress (highest reached): writes waiting on the index 249
--- PASS: TestStore (13.74s)
```

A fork that **struck** injected a fault right after forking. Still, a
plain 300-seed sweep reached the same 249, in fewer steps: these bugs
show up within a few seeds, and sweeps find those faster. Guidance
pays on bugs rarer than one in 1,000 seeds: 1.8× to 17× faster on
rosedb's rarest planted bugs, and raft bugs no 1,000-seed sweep reached
([the measurements](/guides/guided-exploration#when-it-pays)). Sweep
first; explore once the sweep goes quiet. See [Finding rare
bugs](/guides/guided-exploration).

## Where next

That's the tutorial. The guides go deeper:

- adopting the kit on existing code: [Migrating your code](/guides/migrating);
- writing tests that find bugs: [Designing the workload](/guides/workload)
  and [Checks that mean something](/guides/checks);
- understanding a failure: [When a seed fails](/guides/debugging).

[What you get out of the box](/start/out-of-the-box) lists every fault,
detector and tool.
