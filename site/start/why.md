# Why simulate?

Distributed and storage systems fail between steps. A process crashes
after writing a record but before syncing it. A partition heals just as
a new leader is elected. A retry lands after its timeout, and both take
effect. Each of these happens somewhere every week, but rarely in any
one run, which is why ordinary tests miss them.

## The problem

In an ordinary test the operating system decides which goroutine runs
next, how long a packet takes, and when a crash lands. You can run it ten
thousand times without hitting the interleaving that loses data. When it
finally fails, you can't make it fail again.

## The idea

Make those choices yours. If everything nondeterministic goes through one
interface, a test can swap in a simulation:

- one goroutine runs at a time, and a seeded random generator picks which;
- time is virtual, so a ten-second timeout costs nothing;
- the disk and network are simulated, with faults from the same seed;
- hosts lose power, restart and pause; processes get killed.

A run is then a function of its seed. A thousand seeds explore a thousand
histories, and a failing seed fails the same way every time you rerun it.

This is deterministic simulation testing (DST). FoundationDB was built
on it ([Simulation and
Testing](https://apple.github.io/foundationdb/testing.html); Will
Wilson's talk [Testing Distributed Systems w/ Deterministic
Simulation](https://www.youtube.com/watch?v=4fFDFbi3toc)). TigerBeetle
runs its whole cluster in the [VOPR](https://docs.tigerbeetle.com/concepts/safety/)
simulator, and [Antithesis](https://antithesis.com) offers it as a
service, on a deterministic hypervisor. [Jepsen](https://jepsen.io) is
the contrast: it tests a real deployment from outside, which finds bugs
in the real stack, but a failure there doesn't replay. go-dst-kit brings
DST to ordinary Go; [Related work](/related-work) compares the
approaches.

## Why it's hard in Go

A simulator has to make every choice itself. In Go, the language makes
some of them:

- goroutines are scheduled by the runtime, which a test can't seed;
- `select` picks among ready cases at random, by the spec;
- map iteration order is randomized on purpose;
- `time.Now`, timers, files and sockets follow the real machine.

Goroutines, channels and `select` are part of the language, so a test
can't intercept them. Instead, your code takes a `*dst.World` and uses
it for anything that waits or is nondeterministic:

<<< @/snippets/why/why.go#subst

`dstmigrate` makes most of these substitutions for you. In production
the World is the real standard library behind one branch; in tests it's
the simulation. Map order stays Go's: the determinism check reports a
run that depends on it.

## What you get

- **Bugs you'd never reach,** such as a crash during a merge followed by
  a second crash during recovery.
- **Failures you can debug.** Replay a seed with a log of every scheduling
  decision, message and fault. Adding prints or a debugger doesn't make
  the bug go away.
- **Speed.** Waiting is free: a ten-second timeout costs nothing. A test
  runs tens to thousands of times faster than real time, depending on how
  much it waits ([Performance](/reference/performance)).

## Adoption cost

- **A migration. Your own code changes mechanically.** Libraries that
  start their own goroutines or do their own I/O need a World option, an
  adapter or a fake ([how hard it gets](/guides/migrating#how-hard-will-it-be)).
- **A test harness.** You write the hosts, the workload and the checks.
  A system that must survive crashes needs a good test harness anyway;
  here it runs under faults and schedules no ordinary test reaches.
- **No escapes.** Anything that bypasses the World, such as a raw `go`
  statement or `time.Now`, is invisible to the simulation. A linter and a
  determinism check catch most of these.

## Where DST is less valuable

- **No concurrency or failure.** A parser has nothing to interleave or
  crash; use unit tests and fuzzing.
- **Performance.** Simulated time says nothing about throughput or
  latency. Benchmark the real thing.
- **The real platform.** The simulated disk models what a disk may do, not
  what ext4 or your SSD does. Test those on real infrastructure.
- **Code the World can't reach,** such as a cgo library or a database
  driver. You fake it at its boundary ([Services you don't
  run](/guides/services)) and test your side.

If your system has goroutines, a disk, a network, or state that must
survive a crash, the [quickstart](/start/quickstart) shows in ten minutes
what a simulation finds.
