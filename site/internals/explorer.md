# How guided exploration works

A sweep forgets everything between seeds. Guided exploration remembers
*where* runs got to and continues, many times and with fresh randomness,
from points few runs reached. [Finding rare
bugs](/guides/guided-exploration) says when to use it.

It borrows from AFL, which keeps inputs that reach new coverage, and
Antithesis, which restarts from sometimes-assertions. Here the restart
is exact: the prefix replays step for step.

## Forks

A **fork** replays its parent up to a point, then reseeds every stream of
choices (scheduling, faults, your code's randomness) by label. The fork
is written into the run's path (`9014/@3783:6272193282253205629`), so
every explored run replays on its own. Forks keep their root seed's
fault mix and workload features.

## Features: what counts as rare

A run's **features** are what it reached; forks resume at each one's
anchor:

| Feature (`Explore.By`) | What it is | Forks resume |
|---|---|---|
| `markers` | a `Sometimes` marker reached | after its first hit (stable as code changes) |
| `order` | two markers first reached in order, a then b | after b's first hit |
| `states` | an abstract state the test reports (`h.State`) | after the step that first reached it |
| `progress` | a new high-water level of a progress quantity (`h.Progress`) | after the step that first set it |
| `pairs` | an interleaving pair: one goroutine hands off at one code site, the next resumes at another | after the step it first ran |

A feature's **carriers** are the runs that reached it earliest, never
replaced, so forks get the most run after the anchor.

A `pairs` site is the first frame outside go-dst-kit, as function and
line, so a pair names a handoff in your program, the same in every
process and run ([pairs-name-program-lines]). The kit's own frames (its
scheduler, `dsttest`'s harness, the fault injector, the built-in faults)
are never sites ([kit-frames-arent-sites]), so a kit release that moves
its own lines doesn't change a guided exploration. Your lines do: an
edit that shifts a line where goroutines hand off changes the pairs,
and so which runs the explorer forks. A guided exploration replays
exactly only on the same code.

## Generations

Runs go in **generations** of 32 (`Explore.Batch`), each chosen only from
earlier generations' results, so the same first seed and budget give the
same runs on any machine and parallelism.

## Choosing each run

1. With probability `Explore.Fresh` (0.5), a **fresh seed**, which finds
   bugs needing no rare state and supplies new roots.
2. Otherwise a fork. Draw a feature **class** by weight, among classes
   with an open feature: progress 4, states 2, markers, order and pairs 1.
3. Within it, draw a **feature** with weight 1/(runs that had it), so
   rarer is likelier (AFLFast's power schedule). A feature forked
   `Explore.Budget` times is closed.
4. Fork one of its earliest carriers, from distinct root seeds, except
   for progress levels, where one lineage climbing level by level is the
   point.

## Strikes

Half the forks (`Explore.Strike`, 0.5) **strike**: they inject one fault,
of a class the seed has on, within 10ms of the fork point. The nemesis
wakes when the fork applies, so the parent's prefix stays exact.

In the hard bugs studied, a run was usually doomed by a fault at one
moment, such as a crash just after compaction wrote its truncates. The
root's schedule lands there by luck; a strike, on purpose.

## Budgets: not digging forever

Budgets stop forks sinking into one promising root:

- A root is forked at most `Explore.RootBudget` (8) times **without
  result**. A fork that reaches something new refunds its use; climbing
  a progress level, which may take several barren forks, renews it all.
- A run that **fails like an earlier one** (same normalized failure
  signature) closes its root, so forks look for the next bug.

## What it costs, and what it finds

A fork costs a full run: the prefix is re-executed, not restored. With
half the runs forks, bugs fresh seeds find often arrive about twice as
late, so on common bugs it ties or loses.

It buys reach. On raft it found two bugs no sweep did; on rosedb, the
rarest planted bugs 1.8× to 17× sooner. On memberlist it found a lost
node's revival that two 1,000-seed sweeps never reached, by forking twice
from a rare cluster state.

## Choosing the defaults

Each default beat measured alternatives:

- **Fresh share 0.75** (raft, rosedb) helped bugs fresh seeds find and
  cost the ones only forks found.
- **Strike share 0.9** lost on both raft and rosedb, starving forks that
  need *no* fault.
- **Root budgets of 12 and 16** lost to 8 across five toy systems.
