# How guided exploration works

A sweep forgets everything between seeds. Guided exploration remembers
*where* runs got to, and continues many times, with fresh randomness,
from points that few runs reached. [Finding rare
bugs](/guides/guided-exploration) says when to use it.

It borrows from AFL, which keeps inputs that reach new coverage, and
from Antithesis, which restarts from sometimes-assertions. Here the
restart is exact, because the part of the run before the fork replays
step for step.

## Forks

A **fork** replays its parent run up to a point, then reseeds every
stream of choices (scheduling, faults and your code's randomness) by its
label. The fork is written into the run's path
(`9014/@3783:6272193282253205629`), so every explored run replays on its
own. Forks keep their root seed's fault mix and workload features.

## Features: what counts as rare

A run's **features** are the things it reached. Forks resume at each
feature's anchor, the point where the run first reached it:

| Feature (`Explore.By`) | What it is | Forks resume |
|---|---|---|
| `markers` | a marker reached (`Sometimes`, `Mark`, the runner's) | after its first hit (stable as code changes) |
| `order` | two markers first reached in order, a then b | after b's first hit |
| `states` | an abstract state the test reports (`h.State`) | after the step that first reached it |
| `progress` | a new high-water level of a progress quantity (`h.Progress`) | after the step that first set it |
| `pairs` | an interleaving pair: one goroutine hands off at one code site, the next resumes at another | after the step it first ran |

A feature's **carriers** are the runs that reached it earliest. They are
never replaced, so forks get as much of the run after the anchor as
possible.

A `pairs` site is the first stack frame outside go-dst-kit, as a
function and line. A pair therefore names a handoff in your program,
and it is the same in every process and run ([pairs-name-program-lines]).
The kit's own frames (its scheduler, `dsttest`'s harness, the fault
injector and the built-in faults) are never sites
([kit-frames-arent-sites]), so a kit release that moves its own lines
doesn't change a guided exploration. Your own lines do. An edit that
shifts a line where goroutines hand off changes the pairs, and so which
runs the explorer forks. A guided exploration replays exactly only on
the same code.

## Generations

Runs go in **generations** of 32 (`Explore.Batch`). Each generation is
chosen only from earlier generations' results, so the same first seed
and budget give the same runs on any machine, with any parallelism.

## Choosing each run

1. With probability `Explore.Fresh` (0.5), the run is a **fresh
   seed**. Fresh seeds find bugs that need no rare state, and supply new
   roots to fork from.
2. Otherwise the run is a fork. The explorer draws a feature **class**
   by weight, among the classes that have an open feature: progress 4,
   states 2, and markers, order and pairs 1 each.
3. Within that class, it draws a **feature** with weight 1/(number of
   runs that had it), so rarer features are likelier (AFLFast's power
   schedule). A feature forked `Explore.Budget` times is closed.
4. It forks one of the feature's earliest carriers, from distinct root
   seeds. Progress levels are the exception: there, one line of runs
   climbing level by level is the point.

## Strikes

A **strike** is a fork that injects one fault right after the fork
point. Half the forks strike (`Explore.Strike`, 0.5). Within 10ms of
simulated time after the fork, the fault injector fires one scheduled
fault of a kind the seed has turned on. The injector is woken only when
the fork applies, so the part of the fork before that point is exactly
its parent's run ([fork-strike-prefix]). A fork after the fault phase
doesn't strike.

Hard bugs often need a fault at one particular moment, such as a crash
just after compaction wrote its truncates. The root seed's schedule
lands there only by luck, and a strike lands there on purpose.

## Budgets: not digging forever

Budgets stop the explorer from sinking every fork into one promising
root:

- A root is forked at most `Explore.RootBudget` (8) times **without
  result**. A fork that reaches something new gives its use back.
  Climbing a progress level, which may take several fruitless forks,
  renews the whole budget.
- A run that **fails like an earlier one** (with the same normalized
  failure signature) closes its root, so forks look for the next bug.

## What it costs, and what it finds

A fork costs a full run, because the part before the fork point is
executed again, not restored. With half the runs being forks, bugs that
fresh seeds find often arrive about twice as late, so on common bugs
guided exploration ties with a sweep or loses. What it buys is reach:
bugs that need a rare state, and then a fault or an interleaving in
that state.

## Choosing the defaults

Each default beat the alternatives that were measured on several real
systems and five small ones:

- **A fresh share of 0.75** helped with bugs that fresh seeds find, but
  cost the ones only forks found.
- **A strike share of 0.9** starved forks that need *no* fault.
- **Root budgets of 12 and 16** did worse than 8.

The measurements are in the [case studies](/case-studies/#measurements).
