# Shrinking (experimental)

::: warning Experimental
Shrinking lives in `dsttest/shrink`, outside the library's
compatibility promise. It works and is tested, but it rarely makes real
failures much smaller. It is available for those who want to
experiment with it.
:::

A failing run carries every kind of fault its seed drew, and it may be
several forks deep. Shrinking looks for a smaller run that fails the
same way, to show which faults the bug needs.

## How it works

`shrink.Run` takes a failing path and tries a series of changes. It
keeps each change under which the run still fails with the same
normalized failure signature:

1. **Coarse cuts:** it switches fault classes off and drops forks (the
   last first), one at a time, until neither changes anything.
2. **Whole classes of events:** it drops all of one class's fault events
   at once (`Path.Drop`). The change is kept only if the run shrinks,
   meaning fewer fault events, or as many in fewer steps.
3. **Single events:** it runs delta debugging (ddmin) over the remaining
   events, in halves, then quarters, down to single events.
4. **The fault phase:** it cuts the phase to just after the last
   remaining event, then halves it while the run still fails.

### Dropping an event without moving the rest

The fault injector numbers every turn of every fault class in firing
order. A dropped event **keeps its turn and makes the same random
draws**, and only its effect is skipped. Every other event keeps its
time and number, and the run is identical up to the first drop. A golden
test pins that a path dropping nothing runs exactly as before.

Switching a class *off*, by contrast, shifts everything after it,
because an enabled class takes scheduling steps even when it has nothing
to hit. That is why step 2 drops events instead.

## What it gives

On a small example that needs one crash, it cuts 10 fault events to 1,
and the run from 12,198 steps to 6,771. On real systems it reliably
shows **which few faults a failure needs**, but rarely **shortens the
run**. Phases and final checks fix a run's length, and once a fault is
gone the system responds differently. The measurements are in the [case
studies](/case-studies/#measurements).

## What's missing

Compared with the closest research,
[DEMi](https://www.usenix.org/conference/nsdi16/technical-sessions/presentation/scott)
(NSDI 2016), this is only the first phase:

- **Staying close to the original run.** After a drop, DEMi replays the
  original schedule where it still applies, matching pending events to
  the original's. Here the system diverges freely, and the failure often
  changes or vanishes.
- **Internal events.** Nothing drops individual message deliveries or
  scheduling steps.
- **The workload.** Client operations come from test code, not a recorded
  sequence, so they can't be shrunk like Hypothesis inputs.

See also [Related work](/related-work#shrinking-a-failing-run).
