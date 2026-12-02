# Finding rare bugs

You need this when the nightly sweep has gone quiet and you suspect bugs
that need states fresh seeds rarely reach.

A sweep runs fresh seeds, and each starts its history from scratch. That's
the right default: most bugs show up in the first few hundred seeds.
Some bugs need a state that fresh seeds almost never reach, though: a
cluster with a configuration change in flight *and* a stale snapshot *and*
a crash at the next step. Starting over from zero each time, a sweep can
run for days without getting there twice.

**Guided exploration** spends some of its runs differently. It notices
when a run reached something rare, and continues from there, many times,
each with fresh randomness. A rare state becomes a starting point instead
of a lucky accident.

```sh
go test -run TestCluster -dst.explore=2000
```

or `dsttest.Explore(opts, setup)` from code. How it decides what's rare
and where to fork is in [How guided exploration
works](/internals/explorer). This page is about using it well.

## When it pays

| A bug a plain sweep finds... | Guided exploration |
|---|---|
| about once in 10 to 200 seeds | **ties or loses.** Half its runs are forks, so a bug a fresh seed would find arrives later. On memberlist's five common planted bugs, it took 1,197 runs to their first finds against plain's 906. |
| once in 1,000 seeds or less | **wins.** On rosedb's rarest planted bugs it was 1.8× to 17× faster, and found raft bugs no 1,000-seed sweep reached. |
| never | **sometimes finds it.** Raft's bugs 6.21 and 6.22, and memberlist's revival of a node already detected as lost, were found only by guided runs. |

So run the sweep first, with the same setup. When it has gone quiet,
spend the next budget on guided exploration.

### What it can't reach

Guidance makes rare states common. It can't make a rare *step* common.
Three limits showed up on real systems:

- **A state the workload caps.** On pebble, one bug needs 8,192 records
  waiting in one log file, and the workload's largest memtable fills
  first. No fork can climb past the workload's own limits; change the
  workload instead.
- **A trigger one event wide.** The same bug needs the queue at *exactly*
  8,192 entries and a sync before the very next write; one more write and
  it's gone. A progress quantity can climb to the edge, but nothing can
  steer the last step, and arranging it would be planting the bug, not
  finding it.
- **A marker drowned out.** On pebble, a near-miss marker was reached in
  38 runs and never forked from: about 100 markers and thousands of
  interleaving pairs shared the same class, and the explorer spent its
  forks elsewhere. Make markers few and meaningful.

## What it steers by

A fork starts from a **feature** a run reached that few runs have. The
library supplies some features on its own; the best ones come from you.

**Markers** (`h.Sometimes`). The runner already marks every fault it
injects ("fault: host.lose") and what each crash lost
("a crash lost an unsynced truncate"). Add a marker for each rare, tricky
situation in your system: a merge that finished but wasn't installed, a
membership change in flight, a retry. A marker that fires in every run
steers nothing; one that fires in a few percent of runs is ideal.

**Your system's log messages, as markers.** A system's own log templates
make good markers for free. Wrap its logger so each template at Info and
above becomes a `Sometimes`, with numbers and names made generic. Rare
templates like "failed to restore snapshot" anchored two of raft's
finds.

**Abstract states** (`h.State(func() uint64)`): a hash of a coarse view
of the system, such as roles, configurations, and counts capped at a few.
It has to be fine enough not to saturate: rosedb's first state had 100
values, every run reached all of them, and it steered nothing. A finer
one, with a few hundred values, found its rarest bugs.

**Progress quantities** (`h.Progress(name, func() int64)`): something
whose high-water mark measures how far into dangerous ground a run has
got, such as the largest commit lag, segments written since the last
merge, or the longest a stale state was held. A fork starts where a run
set a new high. Progress levels anchored most finds on raft and rosedb.

::: tip A quantity has to be able to climb
On memberlist, "concurrent sync handlers" was capped at 128 by the system
itself. Every run hit the cap, so guidance pushed no harder than plain
seeds. Replacing it with "most refusals at one node", which can keep
climbing, gave 33% more refusals per run than plain. A saturated quantity
steers no more than a saturated state.
:::

## Strikes

Half of all forks **strike**: just after the fork, the runner injects one
fault of a class the seed has on, such as a crash, a partition, a pause or
a lost server. For the hard bugs measured, the moment a run became doomed
was a fault at the right time: a crash that lost compaction's truncates,
a second server lost just after a first. A strike puts a fault exactly
where the interesting state is. Most guided finds on raft and rosedb were
strike forks. Not all, though: raft's 6.21 and memberlist's guided-only
find came from forks that injected nothing.

## Measuring whether it worked

- **Count runs to the first find, not failures.** Run plain and guided
  from several first seeds (`FirstSeed`) with `KeepGoing` off, and compare
  how many runs each took to find the bug. Counting failing runs misleads:
  exploration deliberately stops forking from a root once it has failed,
  so it re-finds less than a sweep of the same size.
- **Replay every find without its bug.** A planted bug's find must pass
  with the plant off. Otherwise it's a different failure.
- **Run a guided control** (every bug fixed or switched off) after any
  change to the harness. Guided runs reach states sweeps don't, so they
  find harness mistakes sweeps don't: memberlist's controls found two
  checks promising more than the system, and one real mechanism.

## The knobs

The defaults were each measured against alternatives on several systems
and kept:

| Option | Default | Meaning |
|---|---|---|
| `Explore` | `Seeds` | how many guided runs |
| `ExploreBy` | all | which features steer: `markers`, `order`, `pairs`, `states`, `progress` |
| `ExploreFresh` | 0.5 | share of runs that are fresh seeds |
| `ExploreStrike` | 0.5 | share of forks that inject a fault |
| `ExploreRootBudget` | 8 | barren forks of one root seed before it's dropped |
| `ExploreBudget` | max(8, Explore/10) | forks from one feature |
| `ExploreBatch` | 32 | runs per generation |

`ExploreBy: "markers,states,progress"` skips interleaving pairs, which
cost a stack walk per scheduling step.

Next: [Running in CI](/guides/ci).
