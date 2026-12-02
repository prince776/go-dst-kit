# Faults and the swarm

`Options.Faults` says which faults a test allows, by name
(`fault.Enable("host.power-loss", "link.cut")`). It doesn't say how
often. That's decided per seed, and the decision is half the reason a
simulation finds what it finds.

## Why every seed gets its own mix

Imagine fixing the crash rate at "every 500ms". Every seed would crash
constantly, and a bug that needs a quiet system with exactly one
crash, at the wrong moment, would never be reached. Fixing it at "rarely"
loses the bugs that need a crash during recovery from a crash.

**Swarm testing** (Groce et al., 2012) avoids choosing. Each seed draws
its own configuration: some lose power every few hundred milliseconds,
some never. Each enabled fault is off in a third of the runs by default
(`fault.OffShare`). Across a sweep, every region of
the space gets visited: one fault class alone, two together, all at once,
none.

The draws are printed with every failure:

```text
faults: disk.dirs-unordered (100% of targets); disk.holes (rate 98%); disk.power-loss-in-io (rate 0.149%);
        disk.torn (rate 72.5%); host.power-loss (every ~1.57s, for ~416ms, any host); 1 off
settings: sched uniform, start 2030-06-20T23:59:59.016723994Z, GOMAXPROCS 8, NumCPU 16,
          net latency 50µs+765µs, disk{ordered false, fsync 4µs}
```

`h.Settings()`, `h.FaultSettings(name)`, `h.On(name)` and `h.Rate(name)`
give a test the same values, for checks that depend on them.

## Independent streams

Each kind of draw comes from its own random stream, derived from the seed
and a label (`fault/host.power-loss`, a point's name, a disk's name).
Enabling a fault, or adding a fault point, doesn't shift any other
fault's draws. A seed keeps its power losses when you add disk errors, and a
new fault point doesn't move the existing ones. That's what makes it safe
to grow a test without losing the seeds that found bugs.

The same holds for your code: `w.Rand()` on each host is seeded from
the run's seed, so random choices in your system replay too.

## Three kinds of fault

Every built-in fault is declared with package `fault`'s public API, the
same one a test uses for its own ([Your own faults](/guides/custom-faults)):

| Kind | Who injects it | Examples |
|---|---|---|
| **Scheduled** | the runner, at times drawn per run, on a target it picks | `host.power-loss`, `process.kill`, `link.cut`, `host.pause`, `service.outage`, `clock.step` |
| **Per call** | a device, inside its own call, when `env.Happens(f)` says so | `disk.errors.fsync`, `disk.power-loss-in-io`, `link.udp-loss`, `points` |
| **Property** | fixed for the whole run, per target | `link.slow`, `disk.slow`, `host.slow` |

Scheduled faults compose: `Together` (parts at once), `Then` (a part, a
delay, another on the same targets) and `Either` (each turn one of two,
by a per-run share, as `host.crash` mixes kills and power losses). Each
injection heals on its own timer.

Every injection is also a coverage marker ("fault: host.power-loss").
They appear in the coverage table, and guided exploration can fork just
after one.

## Phases

Faults happen only in the **fault phase**. When it ends, the runner
undoes every injection still pending: hosts still down restart (except
lost ones), cuts heal, pauses end. Disk errors stop, a full disk's cap lifts as if an
operator added space, and fault points go quiet. Slow links and slow
disks stay slow: they're properties of the run, and a correct system's
timeouts must outlast them.

## Which faults to turn on

| Enable | When |
|---|---|
| nothing | first: concurrency bugs, with exact checks |
| `host.power-loss`, `faults.Disk()` | anything that persists |
| `disk.errors`, `disk.full` | anything that persists and must survive a full or failing disk |
| `link.cut`, `link.cut-one-way`, `faults.Network()`, `host.pause` | anything distributed |
| `points`, `service.outage` | anything calling services you fake |
| `faults.Gray()` | anything with timeouts |
| `process.kill`, `process.terminate`, `host.crash`, `host.mass-restart` | processes that restart under a supervisor; graceful shutdown; clusters that restart together |
| `host.lose` | systems that replace dead servers through membership changes |
| `disk.corrupt` | systems that checksum their data |
| `clock.step`, `clock.boot-step` | anything that reads the wall clock for decisions |

`dsttest.DefaultFaults()` is a broad mix a typical system should survive:
power loss, disk faults and errors, cuts, network faults, pauses, fault
points, outages and gray failure. `process.kill`, `process.terminate`,
`process.pause`, `host.crash`, `host.mass-restart`, `host.lose`,
`disk.corrupt`, `clock.step`, `clock.boot-step`, `link.cut-one-way` and
`points.latency` are opt-in ([the full table](/reference/flags#faults)). They need a system built
for them, and they change what existing seeds do.
