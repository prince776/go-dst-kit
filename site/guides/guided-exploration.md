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
| about once in 10 to 200 seeds | **ties or loses.** Half its runs are forks, so a bug any fresh seed can hit arrives later. |
| once in 1,000 seeds or less | **wins**, often several times faster. |
| never, in the sweeps you can afford | **sometimes finds it**, by forking again from a rare state a fork reached. |

Run the sweep first; once it goes quiet, explore with the same setup.
The measurements behind this table are in the [case
studies](/case-studies/#measurements).

## What it steers by

A fork starts from a **feature**, something few runs reached. The best
features come from you.

**Markers** (`h.Mark`, and `h.Sometimes`'s markers). The runner marks each injected fault
("fault: host.lose") and what each crash lost ("a crash lost an unsynced
truncate"). Add one per rare, tricky situation: a merge finished but not
installed, a membership change in flight. Aim for markers that fire in a
few percent of runs; one firing every run steers nothing.

**Your system's log messages, as markers.** Wrap the logger so each
template at Info and above becomes an `h.Mark`, with numbers and names
made generic. An error path such as "failed to restore snapshot" is a
good place to fork from.

**Abstract states** (`h.State(func() uint64)`): a hash of a coarse view,
such as roles, configurations and counts capped at a few. Aim for a few
hundred distinct states: if every run reaches every state, none is rare
and the states steer nothing.

**Progress quantities** (`h.Progress(name, func() int64)`): a high-water
mark of dangerous ground, such as the largest commit lag or segments
written since the last merge. A fork starts at each new high, so a
lineage of forks can climb it.

::: tip A quantity has to be able to climb
A quantity with a cap every run reaches ("concurrent handlers", capped
at 128) is a marker that always fires. Pick one with no ceiling in
practice ("most refusals at one node").
:::

## Strikes: a fault right after the fork

A **strike** is a fork that injects one fault right after it starts:
within 10ms of simulated time, it fires one of the scheduled faults the
seed already has on (a crash, a partition, a pause). Half of all forks
strike (`Strike`, 0.5); a fork taken after the fault phase doesn't.

Many hard bugs need a fault at one exact moment, such as a crash just
after a compaction wrote its truncates. A plain run lands a fault there
by luck. A strike puts one there on purpose, right at the rare state
the fork resumed from. The other half of forks inject nothing, for bugs
that need a rare state and no fault.

In a report, `a fork struck` counts the runs that struck.

## What it can't reach

Guidance makes rare states common, not rare *steps*:

- **A state the workload caps.** If a bug needs 8,192 records waiting
  in one log file and the workload's buffer flushes at 4,096, no fork
  gets there. Change the workload.
- **A trigger one event wide.** A bug that needs *exactly* 8,192
  entries and a sync before the next write: progress can climb to the
  edge, but nothing steers the last step.
- **A marker drowned out.** Forks are shared out among features, so one
  marker among hundreds is rarely forked from. Make markers few and
  meaningful.

## Measuring whether it worked

- **Count runs to the first find, not failures.** Run plain and guided
  from several `FirstSeed`s with `KeepGoing` off. Exploration stops
  forking from a root once it fails, so it re-finds less than a sweep.
- **Replay every find without its bug.** It must pass with the plant
  off; otherwise it's a different failure.
- **Run a guided control** (every bug fixed or off) after any harness
  change. Forks reach states sweeps don't, so a control finds checks
  that promise more than the system does.

## The knobs

They are `Options.Explore`, an `ExploreOptions`. Each default was kept
after measuring alternatives on several systems. `Runs` and `By` are
stable; the rest is the strategy's tuning, experimental: it may change
in any release.

| Field | Default | Meaning |
|---|---|---|
| `Runs` | `Seeds` | how many guided runs |
| `By` | all | which features steer: `markers`, `order`, `pairs`, `states`, `progress` |
| `Fresh` | 0.5 | share of runs that are fresh seeds |
| `Strike` | 0.5 | share of forks that strike; negative for none |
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
