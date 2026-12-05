# Faults and the swarm

`Options.Faults` names the faults a test allows
(`fault.Enable("host.power-loss", "link.cut")`), not how often. Each seed
decides that, which is half of why a simulation finds what it finds.

## Why every seed gets its own mix

Crash every 500ms and you miss bugs that need one crash in a quiet
system. Crash rarely and you miss a crash during recovery from a crash.

**Swarm testing** (Groce et al., 2012) doesn't choose: each seed draws
its own configuration, and each enabled fault is off in a third of runs
by default (`fault.OffShare`). A sweep visits one fault class alone, two
together, all at once, and none. Every failure prints its draws:

```text
faults: disk.holes (rate 98%); disk.power-loss-in-io (rate 0.149%); disk.torn (rate 72.5%);
        host.power-loss (every ~1.57s, for ~416ms, any host); 1 off
settings: sched uniform, start 2030-06-20T23:59:59.016723994Z, GOMAXPROCS 8, NumCPU 16,
          net latency 50µs+765µs, disk{ordered false, fsync 4µs}
```

`h.Settings()`, `h.FaultSettings(name)`, `h.FaultOn(name)` and `h.FaultSummary(name)`
give checks the same values.

## Independent streams

Each kind of draw has its own random stream, derived from the seed and a
label (`fault/host.power-loss`, a point's name, a disk's name). Enabling
a fault or adding a fault point shifts no other draws, so a test can grow
without losing the seeds that found bugs.

`w.Rand()` on each host is seeded from the run's seed too, so your
system's random choices replay.

## Three kinds of fault

Every built-in fault is declared with package `fault`'s public API, the
one tests use for their own ([Your own faults](/guides/custom-faults)):

| Kind | Who injects it | Examples |
|---|---|---|
| **Scheduled** | the runner, at drawn times, on a target it picks | `host.power-loss`, `process.kill`, `link.cut`, `host.pause`, `service.outage`, `clock.step` |
| **Per call** | a device, inside a call, when `env.Happens(f)` says so | `disk.errors.fsync`, `disk.power-loss-in-io`, `link.udp-loss`, `points` |
| **Property** | fixed per target for the run | `link.slow`, `disk.slow`, `host.slow` |

Scheduled faults compose: `Together` (parts at once), `Then` (a part, a
delay, another on the same targets) and `Either` (each turn one of two,
by a per-run share, as `host.crash` mixes kills and power losses). Each
injection heals on its own timer.

Every injection is also a coverage marker ("fault: host.power-loss") in
the coverage table, which guided exploration can fork just after.

## Phases

Faults happen only in the **fault phase**. At its end the runner undoes
every pending injection: down hosts restart (except lost ones), cuts
heal, pauses end. Disk errors stop, a full disk's cap lifts as if an
operator added space, and fault points go quiet. Slow links and disks
stay slow: they're properties of the run, and a correct system's
timeouts must outlast them.

## Which faults to turn on

| Enable | When |
|---|---|
| nothing | first: concurrency bugs, with exact checks |
| `host.power-loss`, `faults.PowerLossEffects()` | anything that persists |
| `faults.StrictPOSIX()` | persistence that must be portable beyond ext4, XFS and Btrfs: a missing directory fsync and a record torn mid-line are found only with it |
| `disk.errors`, `disk.full` | persistence that must survive a full or failing disk |
| `link.cut`, `link.cut-one-way`, `faults.Network()`, `host.pause` | anything distributed |
| `points`, `service.outage` | anything calling services you fake |
| `faults.Gray()` | anything with timeouts |
| `process.kill`, `process.terminate`, `host.crash`, `host.mass-restart` | processes that restart under a supervisor; graceful shutdown; clusters that restart together |
| `host.lose` | systems that replace dead servers via membership changes |
| `disk.corrupt` | systems that checksum their data |
| `clock.step`, `clock.boot-step` | anything that reads the wall clock for decisions |

`dsttest.DefaultFaults()` is a broad mix a typical system should survive:
power loss, disk faults and errors, cuts, network faults, pauses, fault
points, outages and gray failure. `process.kill`, `process.terminate`,
`process.pause`, `host.crash`, `host.mass-restart`, `host.lose`,
`disk.corrupt`, `clock.step`, `clock.boot-step`, `link.cut-one-way` and
`points.latency` are opt-in ([the full table](/reference/flags#faults)):
they need a system built for them, and they change what existing seeds
do.
