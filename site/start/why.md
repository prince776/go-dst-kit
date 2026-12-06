# Why simulate?

Distributed and storage systems usually fail in the gap between two steps:

- A process crashes after writing a record but before syncing it.
- A partition heals just as a new leader is elected.
- A retry lands after its request timed out, and both the request and the
  retry take effect.

Across a fleet, each of these happens somewhere every week. In any one
test run they are rare, which is why ordinary tests miss them.

## The problem

In an ordinary test, the operating system decides which goroutine runs
next, how long a packet takes, and when a crash lands. You can run a test
ten thousand times without hitting the interleaving that loses data. When
it finally fails, you can't make it fail again.

## The idea

Make those choices in the test instead. If everything nondeterministic
goes through one interface, a test can swap in a simulation where:

- one goroutine runs at a time, and a seeded random generator picks which;
- time is virtual, so a ten-second timeout costs nothing;
- the disk and the network are simulated, and their faults come from the
  same seed;
- hosts lose power, restart and pause, and processes get killed.

A run is then a function of its seed. A thousand seeds explore a thousand
different histories, and a failing seed fails the same way every time you
rerun it.

This is deterministic simulation testing (DST). Some well-known uses:

- **FoundationDB** was built on it. See [Simulation and
  Testing](https://apple.github.io/foundationdb/testing.html) and Will
  Wilson's talk [Testing Distributed Systems w/ Deterministic
  Simulation](https://www.youtube.com/watch?v=4fFDFbi3toc).
- **TigerBeetle** runs its whole cluster in the
  [VOPR](https://docs.tigerbeetle.com/concepts/safety/) simulator.
- **[Antithesis](https://antithesis.com)** offers it as a service, running
  your containers on a deterministic hypervisor.

[Jepsen](https://jepsen.io) is a useful contrast. It tests a real
deployment from the outside, so it finds bugs in the real stack, but a
failure it finds doesn't replay. go-dst-kit brings DST to ordinary Go
code. [Related work](/related-work) compares the approaches.

## Why it's hard in Go

A simulator has to make every nondeterministic choice itself. In Go, the
language runtime makes some of these choices:

- The runtime schedules goroutines, and a test can't seed it.
- `select` picks among ready cases at random, as the spec requires.
- Map iteration order is randomized on purpose.
- `time.Now`, timers, files and sockets follow the real machine.

Goroutines, channels and `select` are part of the language, so a test
can't intercept them. Instead, your code takes a `*dst.World` and uses it
for anything that waits or is nondeterministic. Each line below shows the
World call next to the standard Go it replaces:

<<< @/snippets/why/why.go#subst

This is production code, not test code. In production the World is the
real standard library, so `w.Sleep` is `time.Sleep`. In a test the World
is the simulation, so `w.Sleep` advances virtual time. `dstmigrate` makes
most of these substitutions for you. Map iteration order stays Go's own,
and the determinism check reports a run whose result depends on it.

The World is the only change to production code, with two deliberate,
opt-in exceptions: `dst.Buggify` and `dstbugs`' planted-bug switches —
each a named point that is a no-op in production (constant `false`, or
compiled out without the `dstbugs` build tag) and a branch the test can
turn on.

## What you get

- **Bugs you would never reach otherwise,** such as a crash during a
  merge followed by a second crash during recovery.
- **Failures you can debug.** You can replay a failing seed with a log of
  every scheduling decision, message and fault. Adding prints or a
  debugger doesn't make the bug go away.
- **Speed.** Waiting is free, so a ten-second timeout costs nothing. A
  test runs tens to thousands of times faster than real time, depending
  on how much it waits ([Performance](/reference/performance)).

## Adoption cost

- **A migration.** Your own code changes mechanically. Libraries that
  start their own goroutines or do their own I/O need a World option, an
  adapter or a fake ([how hard it gets](/guides/migrating#how-hard-will-it-be)).
- **A test harness.** You write the hosts, the workload and the checks. A
  system that must survive crashes needs a good test harness anyway, and
  here it runs under faults and schedules that no ordinary test reaches.
- **No escapes.** Anything that bypasses the World, such as a raw `go`
  statement or a call to `time.Now`, is invisible to the simulation. A
  linter and a determinism check catch most of these.

## Where DST is less valuable

- **Code with no concurrency and no failures.** For example, a parser has
  nothing to interleave or crash. Use unit tests and fuzzing for it.
- **Performance.** Simulated time says nothing about throughput or
  latency. Benchmark the real system.
- **Your exact platform.** The simulated disk does what real file systems
  have been observed to do after a crash, but it is not a model of ext4 or
  of your SSD. Test the platform itself on real infrastructure.
- **Code the World can't reach,** such as a cgo library or a database
  driver. You fake it at its boundary ([Services you don't
  run](/guides/services)) and test your side.

The simulated devices and your fakes need to be realistic, because a
simulation is only as good as what it lets happen. A fault that no real
system produces sends you chasing bugs that can't happen. A fault that
real systems produce but the simulation lacks hides bugs that can. This is
why each built-in fault cites the real-system evidence for it in the
[fault specification](/reference/fault-spec).

If your system has goroutines, a disk, a network, or state that must
survive a crash, the [quickstart](/start/quickstart) shows in ten minutes
what a simulation finds.
