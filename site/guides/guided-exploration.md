# Finding rare bugs

Most bugs show up in a sweep's first few hundred seeds. Some need a
state fresh seeds almost never reach, such as a configuration change in
flight *and* a stale snapshot *and* a crash at the next step. A sweep
can run for days without getting there twice.

**Guided exploration** notices when a run reaches something rare and
continues from there many times, each with fresh randomness.

```sh
go test -run TestCluster -dst.explore=2000
```

or `dsttest.Explore(opts, setup)` from code ([how it
works](/internals/explorer)).

## When it pays

| A bug a plain sweep finds... | Guided exploration |
|---|---|
| about once in 10 to 200 seeds | **ties or loses.** Half its runs are forks, so a fresh-seed bug arrives later. On memberlist's five common planted bugs: 1,197 runs to first finds, against plain's 906. |
| once in 1,000 seeds or less | **wins.** 1.8× to 17× faster on rosedb's rarest planted bugs, and found raft bugs no 1,000-seed sweep reached. |
| never | **sometimes finds it.** Raft's bugs 6.21 and 6.22, and memberlist's revival of a node already detected as lost, were found only by guided runs. |

Run the sweep first; once it goes quiet, explore with the same setup.

### What it can't reach

Guidance makes rare states common, not rare *steps*:

- **A state the workload caps.** A pebble bug needs 8,192 records
  waiting in one log file, but the workload's largest memtable fills
  first. Change the workload.
- **A trigger one event wide.** The same bug needs *exactly* 8,192
  entries and a sync before the next write. Progress can climb to the
  edge, but nothing steers the last step.
- **A marker drowned out.** A pebble near-miss marker was reached in 38
  runs and never forked from: about 100 markers and thousands of
  interleaving pairs shared its class. Make markers few and meaningful.

## What it steers by

A fork starts from a **feature** few runs reach. The best features come
from you.

**Markers** (`h.Sometimes`). The runner marks each injected fault
("fault: host.lose") and what each crash lost ("a crash lost an unsynced
truncate"). Add one per rare, tricky situation: a merge finished but not
installed, a membership change in flight. Aim for markers that fire in a
few percent of runs; one firing every run steers nothing.

**Your system's log messages, as markers.** Wrap the logger so each
template at Info and above becomes a `Sometimes`, with numbers and names
made generic. "failed to restore snapshot" anchored two of raft's finds.

**Abstract states** (`h.State(func() uint64)`): a hash of a coarse view,
such as roles, configurations and counts capped at a few. Too coarse
saturates: rosedb's first state had 100 values, every run reached them
all, and it steered nothing. A few hundred found its rarest bugs.

**Progress quantities** (`h.Progress(name, func() int64)`): a high-water
mark of dangerous ground, such as the largest commit lag or segments
written since the last merge. A fork starts at a new high. These
anchored most finds on raft and rosedb.

::: tip A quantity has to be able to climb
memberlist capped "concurrent sync handlers" at 128, so every run hit
the cap and guidance did no better than plain. "Most refusals at one
node" keeps climbing, and gave 33% more refusals per run than plain.
:::

## Strikes

Half of all forks **strike**: right after forking, the runner injects
one fault of a class the seed has on (a crash, a partition, a pause, a
lost server). Each hard bug measured was doomed by a well-timed fault,
such as a crash that lost compaction's truncates. Most guided finds on
raft and rosedb were strike forks; raft's 6.21 and memberlist's
guided-only find were not.

## Measuring whether it worked

- **Count runs to the first find, not failures.** Run plain and guided
  from several `FirstSeed`s with `KeepGoing` off. Exploration stops
  forking from a root once it fails, so it re-finds less than a sweep.
- **Replay every find without its bug.** It must pass with the plant
  off; otherwise it's a different failure.
- **Run a guided control** (every bug fixed or off) after any harness
  change. It finds harness mistakes sweeps miss: memberlist's found two
  checks promising more than the system, and one real mechanism.

## The knobs

Each default was kept after measuring alternatives on several systems:

They are `Options.Explore`, an `ExploreOptions`. `Runs` and `By` are
stable; the rest is the strategy's tuning, experimental: it may change
in any release.

| Field | Default | Meaning |
|---|---|---|
| `Runs` | `Seeds` | how many guided runs |
| `By` | all | which features steer: `markers`, `order`, `pairs`, `states`, `progress` |
| `Fresh` | 0.5 | share of runs that are fresh seeds |
| `Strike` | 0.5 | share of forks that inject a fault |
| `RootBudget` | 8 | barren forks of one root seed before it's dropped |
| `Budget` | max(8, Runs/10) | forks from one feature |
| `Batch` | 32 | runs per generation |

`By: []string{"markers", "states", "progress"}` skips interleaving pairs,
which cost a stack walk per scheduling step.

An interleaving pair names two of your program's lines (function and
line; go-dst-kit's own frames never count), so a guided exploration
replays exactly on the same code, but its results move when your code
moves: an edit that shifts a line where goroutines hand off changes which
runs it forks.

Next: [Running in CI](/guides/ci).
