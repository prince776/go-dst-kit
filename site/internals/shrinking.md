# Shrinking (experimental)

::: warning Experimental
Shrinking lives in `dsttest/shrink`, outside the library's
compatibility promise. It works and is tested, but it rarely makes real
failures much smaller. It's here for those who want to experiment, and
as a record of what was tried.
:::

A failing run carries every fault class its seed drew, and may be
several forks deep. Shrinking finds a smaller run that fails the same
way, to show which faults the bug needs.

## How it works

`shrink.Run` takes a failing path and keeps each change under which the
run still fails with the same normalized failure signature:

1. **Coarse cuts:** switch fault classes off and drop forks (last
   first), one at a time, until neither changes anything.
2. **Whole classes of events:** drop all of one class's fault events at
   once (`Path.Drop`), kept only if the run shrinks: fewer fault events,
   or as many in fewer steps.
3. **Single events:** delta debugging (ddmin) over the remaining events,
   in halves, then quarters, down to single ones.
4. **The fault phase:** cut it to just after the last remaining event,
   then halve it while the run still fails.

### Dropping an event without moving the rest

The fault injector numbers every turn of every fault class in firing order. A
dropped event **keeps its turn and makes the same random draws**; only
its effect is skipped. Every other event keeps its time and number, and
the run is identical up to the first drop. A golden test pins that a
path dropping nothing runs exactly as before.

Switching a class *off* shifts everything after, since an enabled class
takes scheduling steps even with nothing to hit. Hence step 2.

## What it gives

On a toy that needs one crash, it cuts 10 fault events to 1 and the run
from 12,198 steps to 6,771. On real systems it reliably shows **which
few faults a failure needs**, and rarely **shortens the run**: phases
and final checks fix a run's length, and once a fault is gone the system
responds differently. The measurements are in the [case
studies](/case-studies/#measurements).

## What's missing

Next to the closest research, [DEMi](https://www.usenix.org/conference/nsdi16/technical-sessions/presentation/scott)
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
