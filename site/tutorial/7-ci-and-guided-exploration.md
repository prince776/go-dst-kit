# 7. CI and guided exploration

The test is finished. This chapter decides how it runs in your CI: a
small number of seeds on every push, many more on a longer run, and
guided exploration, which belongs in your testing from the start. The
code is in [`examples/tutorial/ch7`](https://github.com/prince776/go-dst-kit/tree/main/examples/tutorial/ch7).

## Every push

Leave `Seeds` unset in the test's options:

<<< @/../examples/tutorial/ch7/kv_test.go#opts

The default is then 100 seeds, or 10 under `go test -short`:

<!-- recorded: examples/tutorial/ch7 -->
```text
$ go test -short -run TestStore -v
    10 seeds from 1: 3m20s simulated in 1.121s (178x), 462921 steps
--- PASS: TestStore (0.88s)
```

Every push runs the same seeds (1 to 100, or 1 to 10 with `-short`). A
failure therefore means the
change broke something, and its replay line reproduces it on any
machine.

The planted-bug tests from chapter 1 run on every push too, so a change
that stops a check from catching its bug fails the build. They always
run their own seeds, because `-dst.seeds` and `-dst.first` change only
sweeps started by `dsttest.Run`. [Proving your checks
work](/guides/proving-checks) shows how to keep the planted bugs out of
production builds with a build tag.

## Every night

Every night, run a larger range of fresh seeds:

```text
$ go test -run TestStore -v -dst.seeds=200 -dst.first=random
    200 seeds from 4370870558018778: 1h6m40s simulated in 8.799s (455x), 8374315 steps
--- PASS: TestStore (8.80s)
```

`-dst.first=random` picks a random first seed and prints it, and each
failure names its own seed, so every failure reproduces. Set
`-dst.seeds` to as many as the night has time for, because many bugs are
found only by volume. `-dst.save` keeps the paths of failing runs in
`testdata/dst/`, and later runs replay those first ([Running in
CI](/guides/ci)).

## Guided exploration

A sweep finds common bugs fast, but it rarely reaches a state that needs
several unlikely things to happen in a row. Guided exploration notices
when a run reaches something rare, and continues from that point many
times. You can use it from day one, next to your sweeps.

It works without any help from you: the runner marks each injected
fault and what each crash lost, and forks from those. It steers better
with your own features: mark rare situations with `h.Mark`, give a
hash of the risky situations that hold at once with `h.State`, and
report progress quantities with `h.Progress`, where a new high means
closer to a bug. Here, the number of writes waiting on the index climbs while the index is down, and the store
already exports that number as a gauge:

<<< @/../examples/tutorial/ch7/kv.go#gauge

The test reports the gauge to the runner as a progress quantity:

<<< @/../examples/tutorial/ch7/kv_test.go#progress

`-dst.explore=N` makes N guided runs instead of a sweep:

<!-- recorded: examples/tutorial/ch7 -->
```text
$ go test -run TestStore -v -dst.explore=300
    300 seeds from 1: 1h40m0.002s simulated in 56.283s (107x), 20924663 steps
          a fork struck                                       67 seeds ( 22.3%)       71 times
    progress (highest reached): writes waiting on the index 249
--- PASS: TestStore (13.74s)
```

A fork that **struck** injected a fault right after forking. On this
test, a plain 300-seed sweep reached the same 249, in fewer steps. The
bugs here show up within a few seeds, and sweeps find bugs like that
faster. Guided exploration pays off on bugs rarer than about one in
1,000 seeds ([when it pays](/guides/guided-exploration#when-it-pays)).
That is why you run both. See [Finding rare
bugs](/guides/guided-exploration).

## Where next

That's the tutorial. The guides go deeper:

- To adopt the kit in existing code, read [Migrating your
  code](/guides/migrating).
- To write tests that find bugs, read [Designing the
  workload](/guides/workload) and [Checks that mean
  something](/guides/checks).
- To understand a failure, read [When a seed fails](/guides/debugging).
- To reuse your existing test helpers and `require`/`assert` inside a
  simulation, read [Assertions and your test helpers](/guides/assertions).
- To run the sweeps under Bazel, read [Using Bazel](/guides/bazel).

[What you get out of the box](/start/out-of-the-box) lists every fault,
detector and tool.
