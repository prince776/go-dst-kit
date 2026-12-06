# Finding rare bugs

Most bugs show up in a sweep's first few hundred seeds. Some need a
state that fresh seeds almost never reach, such as a configuration
change in flight *and* a stale snapshot *and* a crash at the next step.
A sweep can run for days without getting there twice.

**Guided exploration** notices when a run reaches something rare, and
continues from that point many times, each time with fresh randomness.
Continuing a run from a point is called a **fork**. Start it from the
command line:

```sh
go test -run TestCluster -dst.explore=2000
```

or from code, with `dsttest.Explore(t, opts, setup)` ([how it
works](/internals/explorer)).

Exploration is a core part of testing a system, and you can use it from
day one, next to your sweeps. It needs nothing from you to start: the
runner marks each injected fault and what each crash lost, and forks
from those. It gets better with your own markers, states and progress
quantities, described below.

## When it pays

| A bug a plain sweep finds... | Guided exploration |
|---|---|
| about once in 10 to 200 seeds | **ties or loses.** Half its runs are forks, so a bug any fresh seed can hit arrives later. |
| once in 1,000 seeds or less | **wins**, often several times faster. |
| never, in the sweeps you can afford | **sometimes finds it**, by forking again from a rare state a fork reached. |

That is why you run both: sweeps for the common bugs, exploration for
the rare ones, with the same setup. The measurements behind this table
are in the [case studies](/case-studies/#measurements).

## What it steers by

A fork starts from a **feature**, something that few runs reached. The
best features come from you.

**Markers** (`h.Mark`, and `h.Sometimes`'s markers). The runner marks
each injected fault ("fault: host.lose") and what each crash lost ("a crash lost an unsynced
truncate"). Add a marker for each rare, tricky situation in your
system, such as a merge that finished but was not installed, or a
membership change in flight. Aim for markers that fire in a few percent
of runs. A marker that fires in every run, such as "a write was
acknowledged", steers nothing. If one does, narrow it to the rare case.

**Your system's log messages, as markers.** Wrap the logger so that each
message template at Info level and above becomes a marker, with numbers
and names made generic. An error path such as "failed to restore
snapshot" is a good place to fork from.

**Abstract states** (`h.State(func() uint64)`). This is a hash of the
risky situations that hold at once, such as "a snapshot is in flight,
a membership change is in flight and a node is recovering". Build it
from **concurrent risky situations**, not from capped totals, such as
the roles and a count capped at 3: every run walks through all of
those, so none of their states is rare. Aim for a long tail of a few
hundred distinct states, most of them reached by few runs.

**Progress quantities** (`h.Progress(name, func() int64)`). This is the
highest value reached of something where a new high means **closer to a
bug**, such as the largest commit lag, or the number of segments
written since the last merge. A fork starts at each new high, so a
chain of forks can keep climbing. Throughput, such as "items
committed", also climbs, but a high value means a healthy run, so
forks from it go nowhere.

::: tip A quantity has to be able to climb
A quantity with a cap that every run reaches, such as "concurrent
handlers" capped at 128, behaves like a marker that always fires. Pick
one with no ceiling in practice, such as "most refusals at one node".
:::

**Measure before you run long.** Run a plain sweep of a few hundred
seeds and read its report. The coverage table shows the share of seeds
that reached each marker: raise or narrow any marker that is far from a
few percent. The report also gives the number of distinct states and the
highest value of each progress quantity. If the states number a handful,
or nearly as many as the runs, change the state. If a quantity's high
is the same in every run, or it only measures throughput, pick another.
To see how often each state or value occurs, count them in a map in a
short test and print it at the end.

## Strikes: a fault right after the fork

A **strike** is a fork that injects one fault right after it starts.
Within 10ms of simulated time, it fires one of the scheduled faults
that the seed already has on, such as a crash, a partition or a pause.
By default, half of all forks strike (`Strike`, 0.5). A fork taken after
the fault phase never strikes.

Many hard bugs need a fault at one exact moment, such as a crash just
after a compaction wrote its truncates. A plain run lands a fault there
by luck. A strike puts one there on purpose, right at the rare state
the fork resumed from. The other half of forks inject nothing, for bugs
that need a rare state and no fault.

In a report, `a fork struck` counts the runs that struck.

## What it can't reach

Guided exploration makes rare states common, but not rare *steps*:

- **A state the workload caps.** If a bug needs 8,192 records waiting
  in one log file and the workload's buffer flushes at 4,096, no fork
  gets there. Change the workload.
- **A trigger one event wide.** Take a bug that needs *exactly* 8,192
  entries and a sync before the next write. Progress can climb to the
  edge, but nothing steers the last step.
- **A marker drowned out.** Forks are shared out among features, so one
  marker among hundreds is rarely forked from. Make markers few and
  meaningful.

## Measuring whether it worked

- **Count runs to the first find, not failures.** Run plain and guided
  from several `FirstSeed`s with `KeepGoing` off. Exploration stops
  forking from a root once it fails the way an earlier run did, so it
  re-finds less than a sweep.
- **Replay every find without its bug.** It must pass with the planted
  bug off. Otherwise it is a different failure.
- **Run a guided control** (every bug fixed or off) after any harness
  change. Forks reach states sweeps don't, so a control finds checks
  that promise more than the system does.

## The knobs

The settings are in `Options.Explore`, an `ExploreOptions`. Each
default was chosen by measuring alternatives on several systems. `Runs`
and `By` are stable. The other fields tune the strategy and are
experimental, so they may change in any release.

| Field | Default | Meaning |
|---|---|---|
| `Runs` | `Seeds` | how many guided runs |
| `By` | all | which features steer: `markers`, `order`, `pairs`, `states`, `progress` |
| `Fresh` | 0.5 | share of runs that are fresh seeds |
| `Strike` | 0.5 | share of forks that strike; negative for none |
| `RootBudget` | 8 | barren forks of one root seed before it's dropped |
| `Budget` | max(8, Runs/10) | forks from one feature |
| `Batch` | 32 | runs per generation |

`By: []string{"markers", "states", "progress"}` skips interleaving
pairs, which cost a stack walk per scheduling step.

An interleaving pair names two lines of your program (function and
line, never go-dst-kit's own frames). A guided exploration therefore
replays exactly on the same code, but its results change when your code
changes. An edit that moves a line where goroutines hand off changes
which runs it forks.

Next: [Running in CI](/guides/ci).
