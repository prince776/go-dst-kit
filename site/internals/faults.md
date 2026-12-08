# Faults and the swarm

`Options.Faults` names the faults a test allows, as in
`fault.Enable("host.power-loss", "link.cut")`. It doesn't say how often
they happen. Each seed decides that, and this is a large part of why a
simulation finds the bugs it finds.

## Why every seed gets its own mix

If the test crashes a host every 500ms, it misses bugs that need one
crash in a quiet system. If it crashes rarely, it misses a crash during
recovery from a crash.

**Swarm testing** (Groce et al., 2012) avoids choosing. Each seed draws
its own configuration, and each enabled fault is off in a third of the
runs by default (`fault.OffShare`). A sweep therefore visits one kind of
fault alone, two together, all at once, and none. Every failure prints
what its seed drew:

```text
faults: disk.holes (rate 98%); disk.power-loss-in-io (rate 0.149%); disk.torn (rate 72.5%);
        host.power-loss (every ~1.57s, for ~416ms, any host); 1 off
settings: sched uniform, start 2030-06-20T23:59:59.016723994Z, GOMAXPROCS 8, NumCPU 16,
          net latency 50µs+765µs, disk{ordered false, fsync 4µs}
```

`h.Settings()`, `h.FaultSettings(name)`, `h.FaultOn(name)` and
`h.FaultSummary(name)` give checks the same values.

## Independent streams

Each kind of draw has its own random stream, derived from the seed and a
label such as `fault/host.power-loss`, a fault point's name or a disk's
name. Enabling a fault or adding a fault point doesn't shift any other
draws, so a test can grow without losing the seeds that found bugs.

`w.Rand()`, the World's replacement for `math/rand`, is seeded from the
run's seed on each host too, so your system's random choices replay.

## Kinds of fault

Every built-in fault is declared with package `fault`'s public API,
which is the same API tests use to declare their own faults ([Your own
faults](/guides/custom-faults)):

| Kind | Who injects it | Examples |
|---|---|---|
| **Scheduled** | the runner, at drawn times, on a target it picks | `host.power-loss`, `process.kill`, `link.cut`, `host.pause`, `service.outage`, `clock.step` |
| **Per call** | a device, inside a call, when `env.Happens(f)` says so | `disk.errors.fsync`, `disk.power-loss-in-io`, `link.udp-loss`, `points` |
| **Property** | fixed per target for the run | `link.slow`, `disk.slow`, `host.slow` |
| **Episode** | the runner, in drawn windows: degrade a target for a while, heal it, recur | `link.slow-episode`, `disk.slow-episode`, `host.slow-episode` ([the episodes](/reference/fault-model#the-episodes)) |

Scheduled faults compose:

- `Together` injects its parts at the same time.
- `Then` injects one part, waits, and injects another on the same
  targets.
- `Either` injects one of two parts on each turn, by a share drawn per
  run. `host.crash` mixes kills and power losses this way.

Each injection heals on its own timer.

Every injection is also a coverage marker, such as "fault:
host.power-loss", in the coverage table. Guided exploration can fork a
run just after one.

## Phases

Faults happen only in the **fault phase**. At its end, the runner undoes
every pending injection. Hosts that are down restart (except lost ones),
cuts heal and pauses end. Disk errors stop, a full disk's limit lifts as
if an operator had added space, and fault points go quiet. Slow links
and slow disks stay slow, because they are properties of the run, and a
correct system's timeouts must outlast them. Episodes are the exception
in the other direction: every episode ends by the phase's end, so
nothing an episode touched is degraded in recovery.

## Which faults to turn on

| Enable | When |
|---|---|
| nothing | first, to find concurrency bugs with exact checks |
| `host.power-loss`, `faults.PowerLossEffects()` | anything that persists |
| `faults.StrictPOSIX()` | persistence that must be portable beyond ext4, XFS and Btrfs. A missing directory fsync, or a record torn in the middle of a line, is found only with it |
| `disk.errors`, `disk.full` | persistence that must survive a full or failing disk |
| `link.cut`, `link.cut-one-way`, `faults.Network()`, `host.pause` | anything distributed |
| `points`, `service.outage` | anything calling services you fake |
| `faults.Gray()` | anything with timeouts |
| `faults.Episodes()` | failure detectors, hysteresis, retry storms and leader steps — anything that reacts to a target being slow or lossy for a while: degradation with windows that heals, the quiet → degraded → quiet cycle |
| `process.kill`, `process.terminate`, `host.crash`, `host.mass-restart` | processes that restart under a supervisor, graceful shutdown, and clusters that restart together |
| `host.lose` | systems that replace dead servers via membership changes |
| `disk.corrupt` | systems that checksum their data |
| `clock.step`, `clock.boot-step` | anything that reads the wall clock for decisions |

`dsttest.DefaultFaults()` is a broad mix that a typical system should
survive: power loss, disk faults and errors, cuts, network faults,
pauses, fault points, outages and gray failure. These faults are opt-in
([the full table](/reference/flags#faults)): `process.kill`,
`process.terminate`, `process.pause`, `host.crash`, `host.mass-restart`,
`host.lose`, `disk.corrupt`, `clock.step`, `clock.boot-step`,
`link.cut-one-way`, `points.latency` and the episodes
(`faults.Episodes()`). They need a system built for
them, and turning them on changes what existing seeds do.
