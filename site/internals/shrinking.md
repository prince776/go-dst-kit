# Shrinking (experimental)

::: warning Experimental
Shrinking lives in `experimental/shrink`, outside the library's
compatibility promise. It works and is tested, but it rarely makes real
failures much smaller. It's here for those who want to experiment, and
as a record of what was tried.
:::

A failing run from a sweep has every fault class the seed drew. From
guided exploration it may also be several forks deep. Most of those faults
have nothing to do with the bug. Shrinking looks for a smaller run that
fails the same way, so you can see which faults the bug actually needs.

## How it works

`shrink.Run` takes a failing path and tries changes, keeping each one
under which the run still fails with the same normalized failure
signature:

1. **Coarse cuts:** switch fault classes off one at a time, and drop forks
   one at a time (the last first), until neither changes anything.
2. **Whole classes of events:** drop all of one class's fault events at
   once (`Path.Drop`). This is kept only if the run gets smaller: fewer
   fault events, or the same number in fewer steps.
3. **Single events:** delta debugging (ddmin) over the remaining events,
   in halves, then quarters, down to single events.
4. **The fault phase:** cut it to just after the last remaining event,
   then halve it while the run still fails.

### Dropping an event without moving the rest

The key mechanism is how an event is dropped. The nemesis numbers every
turn of every fault class in firing order. A dropped event **keeps its
turn and makes the same random draws**; only its effect is skipped. So
every other event fires at the same time, with the same number, and the
run is identical up to the first dropped event. A path that drops
nothing runs exactly as before, which a golden test pins.

Switching a class *off* doesn't have this property: an enabled class
takes scheduling steps even when there's nothing to hit, so removing it
shifts everything after. That's why step 2 exists.

## What it gives on real systems

| Run | Fault events | Steps |
|---|---|---|
| a toy needing one crash | 10 → 1 | 12,198 → 6,771 |
| raft bug 6.23 | 3 → 2 | unchanged |
| memberlist seed 292 | 249 → 113 | went *up* |
| rosedb finds | all needed | unchanged |

It reliably tells you **which few faults a failure needs**. It rarely
**shortens the run**, because a test's phases and final checks fix a run's
length, and because once a fault is gone the system responds differently
from then on.

## What's missing

Compared with the research ([DEMi](https://www.usenix.org/conference/nsdi16/technical-sessions/presentation/scott),
NSDI 2016, the closest work), this is only the first phase:

- **Staying close to the original run.** After a drop, DEMi replays the
  original schedule wherever it still applies, matching pending events to
  the original's. Here, the system's response diverges freely, and the
  failure often changes or vanishes.
- **Internal events.** Nothing drops individual message deliveries or
  scheduling steps.
- **The workload.** Client operations come from test code, not a recorded
  sequence, so they can't be shrunk the way Hypothesis shrinks inputs.

See [Related work](/related-work#shrinking-a-failing-run) for how others
approach this.
