# What you get out of the box

A test names its faults, its checks and its workload. The kit provides
the rest: the faults it injects, the bugs it reports without being
asked, and tools for when a seed fails.

## Faults

A fault breaks something the program depends on, at a moment and a
rate that the seed picks. You enable faults by name in
`Options.Faults`:

- `dsttest.DefaultFaults()` is a broad set to start with.
- `faults.PowerLossEffects()`, `faults.Network()` and `faults.Gray()`
  each enable a group.

Even when enabled, each fault is off in some seeds and runs at a random
rate in others, so a sweep covers both quiet runs and stormy ones
([Faults and the swarm](/internals/faults)).

### Hosts and processes

| Fault | What happens | What it catches |
|---|---|---|
| `host.power-loss` | the host goes down and back up; disks keep only what was synced | writes acknowledged before they were durable; recovery that assumes a clean shutdown |
| `process.kill` | one process dies (`kill -9`, OOM); host and disk stay up | state that must be rebuilt on restart; half-done work |
| `process.terminate` | SIGTERM, a grace period, then a kill | shutdown paths: draining, flushing, handing off |
| `host.crash` | a kill or a power loss, mixed per seed | both of the above, from one fault |
| `host.pause`, `process.pause` | everything stops for a while (a VM stall, a long GC) | leases and timeouts a paused holder outlives |
| `host.mass-restart` | many hosts restart together | recovery that needs a peer up |
| `host.lose` | a host is gone for good, with its disk (if `OnLoss` allows) | replication that can't lose a member |
| `host.slow` | a host stalls in short spells | timeouts tuned to a fast machine |

### Disks

| Fault | What happens | What it catches |
|---|---|---|
| `disk.torn`, `disk.holes`, `disk.power-loss-in-io` (`faults.PowerLossEffects()`) | a power loss as ext4, XFS and Btrfs take it: a multi-page overwrite left new up to a page boundary, a file's pages written back out of order (a later overwrite without an earlier one), power lost inside an I/O call | missing fsyncs, a recycled log showing old records, recovery that assumes an overwrite is all or nothing |
| `disk.fsync-strict`, `disk.dirs-unordered`, `disk.torn-bytes` (`faults.StrictPOSIX()`, opt-in) | what POSIX also allows: an fsync that keeps a file's data and loses its name, directory changes that survive out of order, a write torn at any byte | missing directory fsyncs, appending after a record torn mid-line: portability bugs that a default Linux file system hides |
| `disk.errors.*` (`read`, `write`, `fsync`, `dir-fsync`, `meta`, `close`, `no-space`) | an I/O call fails with EIO or ENOSPC | untested error paths; retrying an fsync whose data is gone |
| `disk.full` | the disk accepts nothing more until faults stop | full-disk handling and recovery |
| `disk.slow`, `disk.stall` | fsyncs slow down; the disk stops answering for a spell | timeouts and health checks around storage |
| `disk.corrupt` | a file at rest changes silently, and the test is told | checksums nobody checks |

### Network

| Fault | What happens | What it catches |
|---|---|---|
| `link.cut` | a partition, sometimes one way | split brain, stale leaders, requests that hang without a timeout |
| `link.reset`, `link.heal-reset` | connections reset, mid-stream or as a partition heals | reconnect logic, half-sent messages |
| `link.udp-loss`, `link.udp-dup`, `link.udp-block` | datagrams lost, duplicated, or all dropped while TCP flows | gossip and heartbeats that assume delivery |
| `link.slow`, `link.lossy`, `link.latency-spike` | added latency, lost segments, latency times twenty | gray failure: slow enough to break assumptions, not down |

### Clocks, services and fault points

| Fault | What happens | What it catches |
|---|---|---|
| `clock.step`, `clock.boot-step` | a host's wall clock jumps (an NTP step), running or at boot | expiry computed from the wall clock, not a monotonic one |
| `service.outage` | every call to a service fails | callers without retries; retries that aren't idempotent |
| `points` (fault points) | calls through a test's `dst.Call` wrappers and `dst.Inject` fail before or after acting, slow down, or stop partway at a `dst.Step` | the "did it happen?" ambiguity of every remote call |
| `points.latency` | fault points only slow down | crashes landing between a request's steps |

[The fault model](/reference/fault-model) gives every fault's parameters
and exact semantics. Your own faults plug into the same machinery
([Your own faults](/guides/custom-faults)).

## Detectors

You write the checks yourself, with `Always`, `Final`, `Failf` and
`Sometimes`, and the `check` package's history checkers
([Checks that mean something](/guides/checks)). The detectors below
need no code from you. Each one reports the evidence, and fails the seed
on its own, but for use after close, which is only reported.

| Detector | What it reports |
|---|---|
| Deadlock | every goroutine blocked with nothing to wake it, and where each waits |
| Stuck work | the workload didn't finish by the end of recovery, and what each goroutine waits on |
| Nondeterminism | a seed that runs differently when rerun in another process, and the first diverging step |
| Escapes | waiting outside the World (a real `time.Sleep`, a raw channel or lock, real I/O), as it happens; `-dst.strict` fails the seed |
| Misuse | a World operation from a goroutine the World didn't start, a lock held by a dead process, a double unlock |
| Panics | a panic on any simulated goroutine, with its stack; `OnPanic` can make chosen panics kill the process instead |
| [Data races](/guides/race) (`-dst.race`, experimental) | under `go test -race`, two simulated goroutines that access the same memory with nothing ordering them. Without the flag, only a race with a raw goroutine is seen |
| [Lock order](/guides/lockdep) (`-dst.lockdep`, experimental) | two locks taken in opposite orders: a deadlock another schedule could reach |
| [Leaks](/guides/leaks) (`-dst.leaks`, experimental) | a file, connection or listener dropped while still open |
| [Use after close](/guides/leaks#use-after-close) (`-dst.useafterclose`, experimental) | a call on a handle another goroutine has closed, and a double `Close` |
| Ended processes | a seed that calls `os.Exit` or hits a fatal runtime error is reported as one failed seed, with its output |

The four marked experimental are off until you turn them on
([Detectors](/guides/detectors)).

An *escape* is code that bypasses the World, such as a real
`time.Sleep`. [Escapes](/guides/escapes) also covers `dstlint`, which
finds escapes before a run.

## Tools

A failing seed prints its replay command and writes a *bundle*, a
directory with the run's events, stacks and fault timeline. These tools
help you understand a failure, find rarer ones, and make sure your
checks still catch their bugs.

| Tool | What it does |
|---|---|
| Replay | `-dst.seed=N -dst.v` reruns one seed with a log of every step, identically on any machine of the same CPU architecture |
| Bundles and `dst explain` | a failing seed's events, stacks and timeline in one directory; `dst explain` says what failed and where to look first; `dst trace`, `dst diff` and `dst replay` read it too |
| [Time travel](/guides/time-travel) (experimental) | `dst explain DIR MOMENT` prints the cluster at any moment of a failing run, `dst debug` stops there in Delve, `dst timeline -serve` steps through it in a browser, and `dst why` says when the failure became certain and which faults it needs |
| `-dst.breakat` | stops a replay at step N under a debugger |
| [`dst.Work`](/guides/work) | marks work that takes time in production, such as a merge, so that other things happen during it |
| Planted bugs | `dsttest.Plants` proves each check fails when its bug is in |
| Guided exploration | `-dst.explore=N` forks runs at rare states, finding bugs a plain sweep needs thousands of seeds for; used from day one, with no setup, and better with your own markers, states and progress quantities |
| `Host.Goroutines` | a host's live goroutines, to check that `Close` stopped what it started |
| Worker processes | seeds run in recycled worker processes; `h.Note` brings back what a run observed |
| Shrinking (experimental) | cuts a failing path down to the faults it needs |
| `dstmigrate` | rewrites a package onto the World |

More in [When a seed fails](/guides/debugging), [Proving your checks
work](/guides/proving-checks), [Finding rare bugs](/guides/guided-exploration),
[Running in CI](/guides/ci) and [Tools](/reference/tools).
