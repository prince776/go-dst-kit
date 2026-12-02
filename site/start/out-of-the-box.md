# What you get out of the box

A test names the faults it wants, the checks that must hold, and a
workload. Everything below comes with the kit: the faults it injects,
the bugs it reports without being asked, and the tools for what happens
after a seed fails. Each row says what it catches and where to read on.

## Faults

A fault breaks something the program depends on, at a moment and rate
the seed picks. A test enables faults by name in `Options.Faults`;
`dsttest.DefaultFaults()` is a broad starting set, and the families
`faults.Disk()`, `faults.Network()` and `faults.Gray()` enable a group
at once. Each enabled fault is still off in some seeds and on at a
random rate in others, so a sweep covers quiet runs and stormy ones
([Faults and the swarm](/internals/faults)).

### Hosts and processes

| Fault | What happens | What it catches |
|---|---|---|
| `host.power-loss` | the host goes down and back up; its disks keep only what was synced | writes acknowledged before they were durable; recovery that assumes a clean shutdown |
| `process.kill` | one process dies (`kill -9`, an OOM kill); its host and disk stay up | state that must be rebuilt on restart; work a dead process left half done |
| `process.terminate` | SIGTERM, a grace period, then a kill | shutdown paths: draining, flushing, handing off |
| `host.crash` | a kill or a power loss, mixed per seed | what `process.kill` and `host.power-loss` catch, from one fault |
| `host.pause`, `process.pause` | everything stops for a while, then resumes (a VM stall, a long GC) | leases and timeouts that a paused holder outlives |
| `host.mass-restart` | many hosts restart together | recovery that needs a peer to be up |
| `host.lose` | a host is gone for good, with its disk (when the test's `OnLoss` allows) | replication that can't lose a member |
| `host.slow` | a host stalls in short spells | timeouts tuned to a fast machine |

### Disks

| Fault | What happens | What it catches |
|---|---|---|
| `disk.torn`, `disk.holes`, `disk.power-loss-in-io`, `disk.dirs-unordered` (`faults.Disk()`) | a power loss tears the last write, leaves zero-filled holes, lands inside an I/O call, keeps a file's data but loses its name | the classic storage bugs: missing fsyncs, missing directory fsyncs, appending after a torn record |
| `disk.errors.*` (`read`, `write`, `fsync`, `dir-fsync`, `meta`, `close`, `no-space`) | an I/O call fails with EIO or ENOSPC | error paths nobody exercised, and retrying an fsync whose data is already gone |
| `disk.full` | the disk holds no more until the faults stop | handling of a full disk, and recovery once it has space |
| `disk.slow`, `disk.stall` | fsyncs slow down; the disk stops answering for a spell | timeouts and health checks around storage |
| `disk.corrupt` | a file at rest changes silently, and the test is told | checksums that aren't checked |

### Network

| Fault | What happens | What it catches |
|---|---|---|
| `link.cut` | a partition: every link across a split cut, sometimes one way only | split brain, stale leaders, requests that hang without a timeout |
| `link.reset`, `link.heal-reset` | connections reset, mid-stream or as a partition heals | reconnect logic, and half-sent messages |
| `link.udp-loss`, `link.udp-dup`, `link.udp-block` | datagrams lost, duplicated, or all dropped while TCP flows | gossip and heartbeats that assume delivery |
| `link.slow`, `link.lossy`, `link.latency-spike` | latency added, segments lost, the network's latency times twenty | gray failure: a link slow enough to break assumptions but not down |

### Clocks, services and fault points

| Fault | What happens | What it catches |
|---|---|---|
| `clock.step`, `clock.boot-step` | a host's wall clock jumps (an NTP step), running or at boot | expiry computed from the wall clock instead of a monotonic one |
| `service.outage` | a service you don't run is down: every call to it fails | callers without retries, or retries that aren't idempotent |
| `points` (fault points) | calls through `dst.Call` and `dst.Inject` fail before or after acting, slow down, or stop partway at a `dst.Step` | the "did it happen?" ambiguity of every remote call |
| `points.latency` | fault points only slow down | crashes landing between a request's steps |

Every fault, its parameters and its exact semantics are in
[the fault model](/reference/fault-model). Your own faults plug into the
same machinery ([Your own faults](/guides/custom-faults)).

## Detectors

You write the checks: `Always`, `Final`, `Expect`, `Sometimes`, and the
`check` package's linearizability and prefix checkers for client
histories ([Checks that mean something](/guides/checks)). Everything else
is automatic: the detectors below fail a seed with the evidence, without
a check of yours.

| Detector | What it reports |
|---|---|
| Deadlock | every goroutine blocked with nothing left to wake them, with where each waits |
| Stuck and unfinished work | the workload didn't finish by the end of the recovery phase, with what each goroutine waits on |
| Nondeterminism | a seed that runs differently twice, rerun in another process, with the first step where the runs diverge |
| Escapes | code that waits outside the World (a real `time.Sleep`, a raw channel or lock, real I/O), found as it happens; `-dst.strict` fails the seed |
| Misuse | a World operation from a goroutine the World didn't start, a lock held by a dead process, a double unlock |
| Panics | a panic on any simulated goroutine, with its stack; `OnPanic` makes chosen panics kill the process instead |
| Data races | under `-race`, a race the race detector finds in a seed (a simulated goroutine against a raw one) fails that seed, with the detector's report; races between simulated goroutines it can't see ([Limits](/limits#atomics-and-data-races)) |
| Ended processes | a seed that calls `os.Exit` or hits a fatal runtime error ends its worker, and is reported as one failed seed with its output |

[Escapes](/guides/escapes) covers the escape detector and `dstlint`,
which finds escapes before a run.

## Tools

When a seed fails, the run prints its replay line and writes a bundle;
the rest of the kit helps you understand it, find rarer failures, and
keep the checks honest.

| Tool | What it does |
|---|---|
| Replay | `-dst.seed=N -dst.v` reruns one seed with a log of every step, the same on every machine with the same CPU architecture |
| Bundles and `dst explain` | a failing seed's events, stacks and timeline in one directory; `dst explain` says what failed, which goroutines were involved, and where to look first; `dst trace`, `dst diff` and `dst replay` read it too |
| `-dst.breakat` | stops a replay at step N under a debugger |
| Planted bugs | `dsttest.Plants` proves each check fails when its bug is in |
| Guided exploration | `Explore` forks runs at rare states to find bugs a plain sweep needs thousands of seeds for |
| `Host.Goroutines` | a host's live goroutines, so a test can check that a `Close` stopped what it started |
| Worker processes | seeds run in worker processes, recycled before they fill up; `h.Note` brings back what a run observed |
| Shrinking (experimental) | cuts a failing path down to the faults it needs |
| `dstmigrate` | rewrites a package onto the World |

Where each is covered: [When a seed fails](/guides/debugging), [Proving your checks
work](/guides/proving-checks), [Finding rare bugs](/guides/guided-exploration),
[Running in CI](/guides/ci) and [Tools](/reference/tools).
