# Faults and the swarm

`Options.Faults` says which kinds of fault a test allows. It doesn't say
how often. That's decided per seed, and the decision is half the reason a
simulation finds what it finds.

## Why every seed gets its own mix

Imagine fixing the crash rate at "every 500ms". Every seed would crash
constantly, and a bug that needs a quiet system with exactly one
crash, at the wrong moment, would never be reached. Fixing it at "rarely"
loses the bugs that need a crash during recovery from a crash.

**Swarm testing** (Groce et al., 2012) avoids choosing. Each seed draws
its own configuration: some crash every few hundred milliseconds, some
never, and some turn whole classes off. Across a sweep, every region of
the space gets visited: one fault class alone, two together, all at once,
none.

The draws are printed with every failure:

```text
faults: crash every ~672ms (down ~480ms), partition every ~2.7s (for ~2.9s, one-way false),
        disk{ordered false, torn 0.22, power-loss-in-io 0.0018, holes 0.21, unordered dirs true},
        net{latency 50µs+1.1ms, reset 0.0000}, sched{pct depth 3, horizon 3487}, ...
```

`h.Swarm()` gives a test the same values, for checks that depend on them.

## Independent streams

Each kind of draw comes from its own random stream, derived from the seed
and a label (`Rand("nemesis/crash")`, a point's name, a disk's mount).
Turning a class on, or adding a fault point, doesn't shift any other
class's draws. A seed keeps its crashes when you add disk errors, and a
new fault point doesn't move the existing ones. That's what makes it safe
to grow a test without losing the seeds that found bugs.

The same holds for your code: `w.Rand()` on each machine is seeded from
the run's seed, so random choices in your system replay too.

## The nemesis

Machine-level faults are injected by the **nemesis**, a goroutine on the
test machine that wakes during the fault phase. For each class that's on,
it keeps a schedule of next firings, drawn from exponential intervals
around the seed's rates:

| Class | What the nemesis does |
|---|---|
| `Crash` | power loss: the machine stops, its disk keeps only durable state, and it restarts after a drawn downtime |
| `Kill` | a process kill: the host and its page cache stay up (with `Crash` too, each crash is a kill or a power loss by a per-seed share) |
| `Pause` | stops a machine's goroutines for 10ms to 2s, then resumes them |
| `Partition` | cuts the network between two groups, symmetric or one way, and heals it later |
| `Loss` | crashes a machine for good, with its disk, so the system must replace it (the test says which machines may go, `h.OnLoss`) |
| `MassRestart` | takes most machines down at once, as a power event or a fast rolling deploy would |
| `Services` | takes a whole faked service down for a window |
| `Gray` | slow machines that keep stalling, and disks that stall |

Other faults are injected inline by the component that owns them. The
disk tears and loses writes at a crash, and returns errors as it runs.
The network adds latency, resets and losses. Fault points decide each
call.

Every fault the nemesis injects is also a coverage marker ("fault: a
machine crashed", "fault: the network partitioned"). They appear in the
coverage table, and guided exploration can fork just after one.

## Phases

Faults happen only in the **fault phase**. When it ends, the nemesis
restarts every machine still down (except lost ones), heals every
partition, and stops. Disk errors stop, a full disk's cap lifts as if an
operator added space, and fault points go quiet. Slow links and slow
disks stay slow: they're properties of the run, and a correct system's
timeouts must outlast them.

## Which classes to turn on

| Turn on | When |
|---|---|
| nothing | first: concurrency bugs, with exact checks |
| `Crash`, `Disk` | anything that persists |
| `DiskErrors` | anything that persists and must survive a full or failing disk |
| `Partition`, `Network`, `Pause` | anything distributed |
| `Points`, `Services` | anything calling services you fake |
| `Gray` | anything with timeouts |
| `Kill`, `MassRestart` | processes that restart under a supervisor; clusters that restart together |
| `Loss` | systems that replace dead servers through membership changes |
| `Corrupt` | systems that checksum their data |

`dsttest.AllFaults` is the set a typical system should survive: crashes,
disk faults and errors, partitions, network faults, pauses, fault points,
outages and gray failure. `Kill`, `MassRestart`, `Loss` and `Corrupt` are
opt-in. They need a system built for them, and they change what existing
seeds do.
