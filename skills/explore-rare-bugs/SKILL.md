---
name: explore-rare-bugs
description: Run go-dst-kit guided exploration (-dst.explore) next to the sweeps to reach rare bugs - design markers, abstract states and progress quantities, measure their rates before long runs, compare against a plain sweep of the same budget, and triage what it finds.
---

# Explore for rare bugs

Sweeps find the common bugs fast. A bug that needs several unlikely
things in a row, such as a membership change in flight and a stale
snapshot and a crash, can escape a sweep for days. Guided exploration
continues runs from rare states, with fresh randomness each time. Use it
from the start, next to the sweeps: it works with no features of your
own (the runner marks each injected fault and what each crash lost), and
steers better with yours. Pages named below are under `$KIT/site/`,
where `KIT=$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)`.

1. **Run it beside the sweeps.** Same test, same setup:
   `go test -run TestX -dst.explore=2000 -dst.first=random -dst.keepgoing`.
   It ties or loses on bugs a sweep finds in 10 to 200 seeds (half its
   runs are forks), and wins on bugs rarer than about 1 in 1,000. That
   is why you run both, not a reason to wait. `-dst.explore` ignores
   `-dst.seeds`: N is the count.

2. **Markers for rare situations.** `h.Mark(name)` at a tricky situation
   of the system. Aim for a few percent of runs. Bad: a marker at "write
   acknowledged", which fires in every run and steers nothing. Good: a
   marker where a merge finished but was not installed, or a membership
   change began while a snapshot was in flight. A log message's template
   at Info and above can be a marker too.

3. **Abstract states from concurrent risky situations.** `h.State(fn)`
   returns a hash of which risky situations hold at once. Bad: the role
   and a count capped at 3, which every run walks through, so no state is
   rare. Good: "snapshot in flight, membership change in flight, a node
   recovering" as the combination. Aim for a long tail of a few hundred
   distinct states, most reached by few runs.

4. **Progress where a new high means closer to a bug.**
   `h.Progress(name, fn)` is a high-water mark; forks start at each new
   high. Bad: items committed, which climbs in every healthy run. Good:
   the largest commit lag, or the writes waiting on a service while it is
   down. A quantity with a cap every run reaches behaves like a marker
   that always fires.

5. **Measure before a long run.** Run a plain sweep of a few hundred
   seeds and read the report. Marker rates are in the coverage table
   (the share of seeds reaching each); the report also gives the number
   of distinct states and each quantity's highest value. A marker far
   from a few percent, states that number a handful or nearly as many as
   the runs, a quantity that is the same in every run: change the
   feature first. To see a state's or value's distribution, tally it in
   a map in a short test and print it at the end.

6. **Compare with a plain sweep of the same budget.** Run
   `-dst.seeds=N` and `-dst.explore=N` from the same `-dst.first=K`, on
   several `K`. Count runs to the first find, not failures: exploration
   stops forking a root once it fails the way an earlier run did. If neither finds anything, that is
   no evidence of absence: the features may be the problem (step 5).

7. **Triage what it finds.** A find prints a path (a seed with its
   forks), not just a seed: replay it with `-dst.path=...` and
   `-dst.v`. Replay it with its bug off: it must pass, or it is another
   failure. Then skill `triage-seed`. After any change to the harness,
   run a control with every bug fixed: forks reach states that sweeps
   don't, so a control finds checks that promise more than the system
   does.

What it can't reach: a state the workload caps, a trigger one event wide,
and a marker drowned out among hundreds. Change the workload, or make
markers few and meaningful.

## Read when

- What exploration steers by, strikes, the knobs: `$KIT/site/guides/guided-exploration.md` (/guides/guided-exploration)
- Where sweeps and exploration fit in CI, flags that combine: `$KIT/site/guides/ci.md` (/guides/ci)
- The same on one example: `$KIT/site/tutorial/7-ci-and-guided-exploration.md` (/tutorial/7-ci-and-guided-exploration)
- How the explorer chooses its forks: `$KIT/site/internals/explorer.md` (/internals/explorer)
