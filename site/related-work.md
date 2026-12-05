# Related work

Each project's claims below were checked against its own documentation
in December 2026.

## What DST is

Deterministic simulation testing runs a whole distributed system (its
nodes, network, disks and clock) on one thread, with one seed deciding
every scheduling choice, delay, fault and random number. A failure
replays exactly from the seed and the commit. Simulated time skips to
the next event, so a test runs hundreds to thousands of times faster
than wall-clock time.

## Three ways to get there

**Restructure the code** into a core without I/O ("sans-IO"), with every
effect behind an interface that the test swaps for a simulator.
FoundationDB, TigerBeetle and S2 do this, but most existing Go code
won't be rearchitected.

**Substitute the concurrency API.** The code takes goroutines, channels,
time, randomness and I/O from a replaceable object. Temporal's workflow
SDK does this for workflow code, and `dst.World` does it for whole
services.

**Control the runtime**, so that unchanged code is deterministic. The
options are source translation (gosim), single-threaded WebAssembly with
a patched Go runtime (Polar Signals), or a deterministic hypervisor
(Antithesis).

| Approach | Determinism | Code changes | Status for Go (Dec 2026) |
|---|---|---|---|
| **World substitution** (this library): real goroutines run one at a time on a seeded scheduler, behind `dst` APIs | complete for code that uses the World; map order excepted (detected) | mechanical substitution, package by package | relies on the runtime's internals only for goroutine identity (the g pointer on amd64 and arm64, `runtime.Stack` elsewhere) |
| **Sans-IO state machines** (TigerBeetle, FoundationDB) | complete | restructure the core | stable, but a rewrite |
| [gosim](https://github.com/jellevandenhooff/gosim): translates your code *and the standard library* to run on a deterministic scheduler, simulating at the system-call level: machines, network and filesystem | complete (seeded scheduler, deterministic maps, fake time) | none; its README runs and partitions a 3-node etcd cluster | experimental by its own README (the API will change); its go.mod targets Go 1.23, last commit December 2024 |
| [Polar Signals](https://www.polarsignals.com/blog/posts/2024/05/28/mostly-dst-in-go): `GOOS=wasip1` (one OS thread, no async preemption), `-tags=faketime`, a ~10-line runtime patch to seed the runtime's RNG | "mostly": occasional divergence they had not yet investigated | must build for wasip1; a forked toolchain | found 3 data-loss and 2 duplication bugs in FrostDB |
| [Antithesis](https://antithesis.com): a deterministic hypervisor runs your containers on one core, with feedback-guided exploration | complete, at the VM level | none to the code (it runs as containers; optional SDK assertions) | commercial; [WarpStream](https://www.warpstream.com/blog/deterministic-simulation-testing-for-our-entire-saas) found a data race present since the project's first month in 233 s, and a rare data-loss bug |
| [`testing/synctest`](https://pkg.go.dev/testing/synctest) (Go 1.25; [blog](https://go.dev/blog/testing-time)) | fake time inside a bubble; goroutine scheduling isn't seeded or controlled | none for time; its docs say to use a fake network such as `net.Pipe` | flake-free tests of timeouts and concurrency, built in; not DST on its own |
| [proposal #82785 `runtime/bubble`](https://github.com/golang/go/issues/82785): host-stepped goroutines, select and timers on synctest's machinery | scheduling, select, timers and `math/rand` (mutex and cond deferred); map order and addresses excluded | none | open proposal; its 2019 predecessor (#33702) was closed as not actionable |

**Why go-dst-kit substitutes the API.** Migrating is a substitution
that a linter can check, not a redesign. It is deterministic today for
code on the World (apart from map order, which the determinism check
reports), and needs nothing from the runtime except goroutine identity.
The examples simulate 1,500 to 14,000 times faster than real time, and
checks running in the same process see every replica on every step, not
just the client's view.

The costs:

- Only code that uses the World is simulated. Dependencies that start
  goroutines or do I/O escape. The watchdog and the determinism check
  catch that, and `dstlint` catches escapes in your own code.
- The real World adds a slight overhead to each operation.

For code you can't change, use gosim or Antithesis. For timeout tests,
use `synctest`.

## What makes Go hard to simulate

- **The scheduler.** Goroutine order varies even with `GOMAXPROCS=1`.
  Threads blocked in system calls don't count toward it, and async
  preemption and the runtime's random generator, which the OS seeds and
  nothing can override, add more variation.
- **`select`** picks uniformly at random among ready cases, as the spec
  requires.
- **Map iteration** is deliberately randomized.
- **Time.** `time.Now`, timers and the netpoller follow the wall clock.
- **Global randomness.** `math/rand` seeds itself (since Go 1.20), and
  `rand.Seed` does nothing (since 1.24). etcd's raft uses `crypto/rand`
  for election timeouts, so any simulator that doesn't control the
  runtime must patch it.
- **Encodings.** gob writes maps in iteration order, and protobuf-go's
  text and JSON formats add random whitespace on purpose (`detrand`).
  Binary protobuf with `Deterministic: true`, and `encoding/json` on
  structs, are stable.
- **Memory addresses** (in pointer-keyed maps, or printed with `%p`)
  vary between runs. That makes determinism at the runtime level hard
  within one address space, as the Go team noted on #82785.

## Who does what

**FoundationDB (C++).** Flow (first an actor extension compiled to C++
callbacks, now C++ coroutines) runs in production and in deterministic
simulation, where a whole cluster runs in one single-threaded process
with simulated network, disks and time. `BUGGIFY` turns on rare code
paths only in simulation.
([testing docs](https://apple.github.io/foundationdb/testing.html),
[Will Wilson's talk](https://alex-ii.github.io/notes/2018/04/29/distributed_systems_with_deterministic_simulation.html))

**TigerBeetle (Zig)**, as read from its source. `vsr.ReplicaType(StateMachine,
MessageBus, Storage, AOF)` is generic over its I/O at compile time, so
the simulator runs the same replica on simulated storage, message bus
and time at no runtime or production cost. Everything is
single-threaded and statically allocated.

For each seed, `options_swarm` in `src/vopr.zig` randomizes the replica
and client counts, latency, packet loss (0–30%), replay (0–50%), path
clogging, partition mode and symmetry, and the read, write and misdirect
fault rates. A fault atlas limits which zones may fail on which
replicas, which rules out impossible correlated failures. A liveness
phase then requires a core of replicas that are up and connected to
converge.

Assertions are dense (two or more per function in TigerStyle) and stay
on in production. A protocol-aware checker hooks every replica's
commits. The VOPR runs nonstop on 1024 cores.
([safety](https://docs.tigerbeetle.com/concepts/safety/),
[protocol-aware DST](https://tigerbeetle.com/blog/2026-08-20-protocol-aware-dst),
[TIGER_STYLE](https://github.com/tigerbeetle/tigerbeetle/blob/main/docs/TIGER_STYLE.md))

**Zig in general.** `std.Io` is passed in like an `Allocator`, making a
deterministic test `Io` an ecosystem convention.
[Marionette](https://sb2bg.github.io/marionette/) is an early DST
backend for it. `dst.World` is go-dst-kit's equivalent.

**Rust.** [madsim](https://github.com/madsim-rs/madsim) (RisingWave)
replaces tokio deterministically and overrides libc `getrandom` and
`clock_gettime`, so dependencies behave.
[turmoil](https://github.com/tokio-rs/turmoil) simulates hosts and a
network and a filesystem on a single thread, injecting latency, drops,
partitions, crashes and torn writes. [S2](https://s2.dev/blog/dst) uses
turmoil plus madsim-style libc overrides (its `mad-turmoil` crate), and
a meta-test that reruns each seed and compares TRACE logs byte for
byte. It reports 17 notable bugs found. [loom](https://github.com/tokio-rs/loom)
(exhaustive model checking) and [shuttle](https://github.com/awslabs/shuttle)
(randomized concurrency testing) explore thread interleavings, not
whole-system faults.

**Go.** [Temporal's Go SDK](https://github.com/temporalio/sdk-go) is
the World approach for workflow code, with a static analyzer
(`workflowcheck`), and the motivation for #82785. Small, early DST
libraries in this style:
[faultline](https://github.com/hmdsefi/faultline), dstsim,
[EquinoxWN/deterministic-sim-testing](https://github.com/EquinoxWN/deterministic-sim-testing),
[gosimnet](https://github.com/glycerine/gosimnet).

**Hypervisor level.** Antithesis injects faults into a deterministic
fleet of containers, branching from earlier points in a run toward rare
behaviour. WarpStream ran its whole SaaS product under it: about 280
hours of application time in 6 hours of wall-clock time.

## Ideas borrowed

| Idea | From | In go-dst-kit |
|---|---|---|
| replace the concurrency API, keep the code's shape | Temporal workflow SDK | `dst.World` |
| injected I/O, passed like an allocator | FoundationDB, TigerBeetle, Zig `std.Io` | `w.FS()`, `w.Net()` |
| one seed for everything, derived per subsystem | TigerBeetle | `Rand(label)` streams |
| simulated machines, network and disk | gosim, turmoil | `dsttest` hosts and processes, `simnet`, `simdisk` |
| swarm testing of fault rates | TigerBeetle, Groce et al. 2012 | per-seed fault draws (`fault.OffShare`) |
| fault phase, then a liveness phase | TigerBeetle | `dsttest` phases |
| adversarial but legal disk | FoundationDB, TigerBeetle | `device/simdisk` |
| crashes inside I/O calls | ALICE, CrashMonkey, gosim's syscall layer | power loss inside I/O |
| determinism self-check | S2, gosim | runs seeds twice, compares fingerprints |
| always/sometimes assertions | Antithesis | `h.Always`, `h.Sometimes`, `h.Expect` |
| linearizability of client histories | Jepsen/Knossos, porcupine | `check.Linearizable` |
| static check for escapes | Temporal's `workflowcheck` | `dstlint` |
| sometimes-assertions as checkpoints to fork from | Antithesis | `dsttest.Explore` |
| ddmin over fault events | Zeller's delta debugging; DEMi's first phase | `shrink.Run` (`dsttest/shrink`) |

## Shrinking a failing run


| Approach | What it minimizes | How |
|---|---|---|
| Delta debugging (Zeller and Hildebrandt, "Simplifying and Isolating Failure-Inducing Input", 2002) | any list of inputs | ddmin: try halves, then finer subsets, keeping any that still fail |
| DEMi ([Scott et al., NSDI 2016](https://www.usenix.org/conference/nsdi16/technical-sessions/presentation/scott)) | a distributed execution: external events (starts, crash-restarts, client messages), then internal events (message deliveries), then message contents | ddmin over external events, replaying each candidate on a schedule close to the original (pending messages matched to the original's by fingerprint, then type; DPOR explores nearby schedules on a fixed budget); then drops internal deliveries. Up to 97% shorter executions on Raft (akka-raft) and Spark |
| Hypothesis ([MacIver and Donaldson, ECOOP 2020](https://drops.dagstuhl.de/entities/document/10.4230/LIPIcs.ECOOP.2020.13)) | the sequence of every random choice the generator made | shortlex reduction of the choice sequence; a case is reduced by regenerating it, so every reduced case is one the generator could have produced |
| Antithesis ([causality analysis](https://antithesis.com/blog/2026/causality_analysis/)) | nothing; it localizes | rewinds a failing timeline to earlier points, reruns each with fresh fault patterns, and plots the bug's probability over time: the jumps are the deciding moments. [Temporal shrinking](https://alperenkeles.com/posts/temporal-shrinking/) argues this is the shrinking that fits DST, where editing a seed's structure changes every later decision |
| TigerBeetle VOPR, FoundationDB | no automatic minimizer found in their docs | seed (and commit) replay, then reading the trace |

`dsttest/shrink` is DEMi's first phase, applied to the fault injector's
events. It switches fault classes off, drops forks, runs ddmin over the
fault events (each dropped event keeps its turn and draws, so the later
schedule stays put), and cuts the fault phase short. On real systems it
finds the few events a failure needs, but rarely shortens the run.

What it lacks:

- **DEMi's "stay close to the original" replay.** After a drop, the
  draws stay the same but the system's responses shift, which often
  changes or loses the failure. DEMi replays the original's scheduling
  decisions where they still apply. go-dst-kit could match runnable
  goroutines by name and code site, both of which are in the step log.
- **Internal events.** Nothing drops a message delivery or a scheduling
  step, as DEMi does.
- **Shrinking the workload.** Client operations come from test code, not
  from a recorded sequence, so Hypothesis-style reduction and dropping
  operations don't apply.
- **Localization.** Antithesis's analysis needs only forks along a
  failing path, with a failure rate at each. `Explore` has both, but
  finding the point of no return is still done by hand.
