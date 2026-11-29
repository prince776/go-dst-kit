# How guided exploration works

A sweep throws away everything it learns: each seed starts from scratch.
Guided exploration keeps one thing: *where* runs got to. When a run reaches
something few runs have reached, the explorer continues from that point,
many times, each time with fresh randomness. This page describes the
algorithm. For when to use it, see [Finding rare
bugs](/guides/guided-exploration).

The idea comes from coverage-guided fuzzing (AFL keeps inputs that reach
new coverage) and from Antithesis, which treats sometimes-assertions as
checkpoints to restart from. What's particular to a deterministic
simulation is that "continue from that point" is exact: a run's prefix
replays step for step, so a fork really does start from the state the
parent reached.

## Forks

A **fork** continues a run from a point with a new seed. Up to the fork,
the run replays its parent exactly. At the fork, every stream of
choices (scheduling, faults, your code's randomness) is reseeded, each by
its label, and the run goes somewhere new. A fork is written into the
run's path (`9014/@3783:6272193282253205629`), so every run the explorer
makes is a path that replays on its own.

Forks keep their root seed's fault mix and workload features. A fork is a
different future for the same configuration.

## Features: what counts as rare

A run's **features** are the things it reached. Each kind has its own
anchor, the point a fork resumes from:

| Feature (`ExploreBy`) | What it is | Forks resume |
|---|---|---|
| `markers` | a `Sometimes` marker reached | just after the marker's first hit (stable as code changes) |
| `order` | two markers first reached in a given order, a then b | just after b's first hit |
| `states` | an abstract state the test reports (`h.State`) | just after the step that first reached it |
| `progress` | a new level of a progress quantity's high-water mark (`h.Progress`) | just after the step that first set the level |
| `pairs` | an interleaving pair: one goroutine handing off at one code site and the next resuming at another | just after the step it first ran |

A feature's **carriers** are the runs that reached it earliest. Later runs
never replace them, so forks get as much of the run as possible after the
anchor.

## Generations

Runs go in **generations** of 32 (`ExploreBatch`). Every run in a
generation is chosen using only the results of earlier generations. So an
exploration is a pure function of its options: the same first seed and
budget give the same runs, on any machine, at any parallelism.

## Choosing each run

For each run in a generation:

1. With probability `ExploreFresh` (0.5) it's a **fresh seed**. Fresh seeds
   keep finding the bugs that need no rare state, and they supply new
   roots.
2. Otherwise it's a fork. The explorer draws a **class** of feature by
   weight, among classes with an open feature: progress first (weight 4),
   then states (2), then markers, order and pairs (1). That's progress
   over state novelty over coverage.
3. Within the class, it draws a **feature** with weight 1/(runs that had
   it): the rarer, the likelier (AFLFast's power schedule). Features that
   have already been forked from `ExploreBudget` times are closed.
4. It forks one of the feature's earliest carriers, from distinct root
   seeds, except for progress levels, where one lineage climbing level by
   level is the point.

## Strikes

A share of forks (`ExploreStrike`, 0.5) **strike**: the fork injects one
fault, of a class the seed has on, within 10ms after the fork point. The
nemesis is woken when the fork applies, so the parent's run up to the fork
stays exact.

The reasoning came from measurement. For the hard bugs studied, the
moment a run became doomed was usually a fault at a specific moment: a
crash just after compaction wrote its truncates, a second server lost
just after a first. Waiting for the root's own fault schedule to land
there is waiting for luck, whereas a strike lands there on purpose.
Raising the share to 0.9 did worse, though: forks that need *no* fault
were starved.

## Budgets: not digging forever

Without limits, the explorer would sink every fork into one promising
root. So:

- A root is forked at most `ExploreRootBudget` (8) times **without
  result**. A fork that reached something no earlier run had refunds its
  use. A fork that climbed a progress level renews the root's whole
  budget, since a climb may cost several barren forks per level.
- A run that **fails the way an earlier run did** (same normalized failure
  signature) closes its root. Its forks would keep re-finding the same bug,
  and the point is to find the next one.

## What it costs, and what it finds

A fork costs as much as a fresh run: the prefix is re-executed, not
restored from a snapshot. Half the runs being forks means a bug that fresh
seeds find often arrives about twice as late. That's the price, and on
common bugs guided exploration ties or loses.

What it buys is reach. On raft it found two bugs no sweep did, and on
rosedb it found the rarest planted bugs 1.8× to 17× sooner. On memberlist
it found a revival of a lost node that two 1,000-seed sweeps never
reached, by forking twice from a rare cluster state.

## Choosing the defaults

Each default was measured against alternatives:

- **Fresh share 0.75** (on raft and rosedb) helped the bugs fresh seeds
  find, and cost the ones only forks found.
- **Strike share 0.9** lost on both raft and rosedb.
- **Root budgets of 12 and 16** lost to 8 across five toy systems.
