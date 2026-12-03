# Guided exploration

A sweep runs fresh seeds. Guided exploration (`dsttest.Explore`, or
`-dst.explore=N` on any `dsttest.Run` test) spends some of its runs
continuing a run from where it first did something rare, with fresh
randomness from there: a *fork*. This page says when that pays, what to
give it to steer by, and how to tell whether it worked. Everything here
was measured on hashicorp/raft, rosedb and hashicorp/memberlist (the
numbers are at the end).

## When it pays

Guidance pays for bugs that fresh seeds almost never reach, and only
there.

- A bug a plain sweep finds about once in 200 seeds: guided exploration
  ties with the sweep. Half of its runs are forks, so a bug a fresh seed
  would find arrives about twice as late; forks find such bugs about as
  often per run as fresh seeds do. memberlist confirms it: on five plants
  at 1 in 10 to 1 in 100, forks diluted the fresh seeds and guided runs
  took about 1.3 times as many runs to the first finds (1.6 times on the
  worst cell).
- A bug a sweep finds once in 1000 seeds or less: guided exploration finds
  it where the sweep doesn't, or many times sooner (17 times sooner in one
  rosedb cell; raft bugs a 1000-seed sweep never found, at runs 44 to 742).
  Two raft bugs were found by guided runs only.

So run the sweep first: it finds the common bugs fastest. Run guided
exploration when the sweep has gone quiet, with the same setup, for the
bugs that are left.

## What it steers by

A fork starts from a *feature* a run reached that few runs have: a
marker, an abstract state, a level of a progress quantity. The test
supplies them; the better they mark the moments a bug needs, the better
guidance works.

- **Markers** (`h.Sometimes`). The runner already marks every fault it
  injects ("fault: a machine was lost for good", ...) and what each crash
  lost ("a crash lost an unsynced truncate", ...). Add one for each rare,
  tricky situation in your system: a merge that finished but wasn't
  installed, a configuration change in flight, a retry. A marker that
  fires in every run steers nothing; one that fires in a few percent of
  runs is what you want.
- **Your log messages as markers.** A system's own log templates make
  good markers for free: wrap its logger so each template at Info and
  above is a `Sometimes` (raft's harness does this behind `DST_LOGMARKS`).
  Rare templates ("failed to restore snapshot", "installing snapshot on")
  anchored two of raft's finds.
- **Abstract states** (`h.State(func() uint64)`): a hash of a coarse view
  of the system, such as roles, configurations, counts capped at a few.
  Make it fine enough not to saturate: rosedb's first state had 100
  values, every guided run reached all of them, and it steered nothing; a
  finer one (188 to 681 values) found its rarest plants.
- **Progress quantities** (`h.Progress(name, func() int64)`): something
  whose high-water mark measures how far into dangerous ground a run has
  got: the largest commit lag, the spread of terms, segments written since
  the last merge. A fork starts where a run set a new level. Progress
  levels anchored most of the finds on both systems.
- **Near misses.** A quantity or marker built from a bug's precondition
  (Raft's Figure 8 window held open; a membership change asked of a
  leader that hasn't committed its term) is the most targeted signal.
  On raft it found nothing the generic signals didn't, so weigh it
  against its cost: it needs knowing the bug.

Steer by `Explore.By: []string{"markers", "states", "progress"}` (the default adds
"order" and "pairs", which cost a stack walk per scheduling point).

An interleaving pair names two of your program's lines (function and
line; go-dst-kit's own frames never count), so a guided exploration
replays exactly on the same code, but its results move when your code
moves: an edit that shifts a line where goroutines hand off changes which
runs it forks.

## Strikes

Half of all forks (`Explore.Strike`, default 0.5) *strike*: just after the
fork, the runner injects one fault of a class the seed has on (a crash, a
partition, a pause, a server lost for good). For the hard bugs measured,
the moment a run became doomed was a fault at the right time: a crash
that lost compaction's truncates, a second server lost soon after a first.
A strike puts a fault where the run is, and most guided finds on raft and
rosedb were strike forks. Not all: raft's 6.21 and memberlist's only
guided-only find came from unstruck forks via an abstract state. Don't
raise the share: at 0.9, raft and rosedb both did worse, because forks
that need no fault were starved.

## How to tell whether it worked

- **Measure runs to the first find,** from several first seeds
  (`FirstSeed`), with `KeepGoing: false` so each exploration stops at its
  first failure, against a sweep from the same first seeds. Counting
  failing runs misleads: exploration closes a root that re-finds a known
  failure, on purpose, so it re-finds less than a sweep of the same size
  would.
- **Replay every find with and without its bug** (`-dst.path=` with the
  path a failure prints: `9014/@3783:6272193282253205629!` is seed 9014,
  forked at step 3783 with that seed, and `!` marks a strike). A planted
  bug's find must pass with the plant off; a real bug's must pass with its
  candidate fix on.
- **Always run a no-bug control,** guided, after any change to the
  explorer or the harness: every bug fixed or switched off, the same
  budget. It should find nothing, and whatever it finds is a lead to
  classify, not proof of a harness bug. The control caught three false
  positives of our own: a strike that ended the recovery phase early, a
  goroutine a crash killed counted as unfinished work, and a durability
  model that claimed writes the system never synced. Each failed guided
  runs at a rate close to the planted bugs' own. memberlist's controls
  found two more checks that promised more than the system does (a
  detection premise below the lost process's own incarnation; a moved
  node's old links), and one real mechanism (#312's, below).
- **Validate a candidate fix with a large hunt** (1000 seeds, every fix
  on), not 300: one raft fix was right for its bug and broke liveness
  elsewhere, once in about 1000 seeds.
- **Keep a fix switch's off path the code as it is** (see the `dstbugs`
  package): a lock or a clock read added to its condition is a scheduling
  point, and the fix-off run stops reproducing the bug.

## Defaults

`Explore.Fresh` 0.5 (the share of runs that are fresh seeds), `Explore.Strike`
0.5, `Explore.RootBudget` 8 (forks of one root seed that find nothing new
before it's dropped) and `Explore.Batch` 32 were each re-measured against
alternatives on raft and rosedb and kept: 0.75 fresh helped the bugs fresh
seeds find and cost the ones only forks found; root budgets 12 and 16 lost
to 8 across five toys.

## What it found

| | plain | guided |
|---|---|---|
| raft, 3 bugs at 1 in 170-700, 12 cells (runs to the first finds) | 2601 | 2675 |
| raft, 6 hard bugs, 1000 runs from 4 first seeds | 0 found | 4 fork finds (6.1, 6.17 twice, 6.14) |
| raft, bugs found only by guided runs | | 6.21 (a removed voter holds the only copy of a change), 6.22 (a transient read error forgets a snapshot) |
| rosedb, 3 rarest plants, 12 cells | 6 found in 4000 seeds | 8 found in 2000 runs; wins 1.8x, 17x, >2.5x, 3.6x, all strike forks |
| memberlist, 5 plants at 1 in 10-100, 5 cells from 4 first seeds (runs to the first finds) | 906 | 1197; 3 of 20 finds were forks, none sooner than plain |
| memberlist, #312's mechanism (a revival after a detected loss) | not reached by two 1000-seed hunts | found in the no-bug control, by an unstruck fork two deep via an abstract state |

The details are in the adopters' write-ups: raft's DST.md, section 10c,
rosedb's GUIDED.md (branch `guided` of the forks), and memberlist's
DST.md, section 21.
