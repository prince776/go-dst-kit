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

This is deterministic simulation testing. FoundationDB was built on it,
TigerBeetle made it central, and Antithesis sells it as a service.
go-dst-kit brings it to ordinary Go.

## The catch in Go

Goroutines, channels and `select` are part of the language, so a test
can't intercept them. Instead, your code takes a `*dst.World` and uses
it for anything that waits or is nondeterministic:

<<< @/snippets/why/why.go#subst

`dstmigrate` makes most of these substitutions for you. In production
the World is the real standard library behind one branch; in tests it's
the simulation.

## What you get

- **Bugs you'd never reach,** such as a crash during a merge followed by
  a second crash during recovery.
- **Failures you can debug.** Replay a seed with a log of every scheduling
  decision, message and fault. Adding prints or a debugger doesn't make
  the bug go away.
- **Speed.** Waiting is free: raft's busiest test runs about 43× faster
  than real time, pebble's about 170×
  ([Performance](/reference/performance)).
- **Checks you can trust.** Each check is shown to catch a bug planted
  for it, so a passing sweep means something.

## What it costs

- **A migration.** Your own code changes mechanically. Libraries that
  start their own goroutines or do their own I/O need a fake
  ([how hard it gets](/guides/migrating#how-hard-will-it-be)).
- **A harness.** You write the hosts, the workload and the checks. That's
  real work, and it's where the value comes from.
- **No escapes.** Anything that bypasses the World, such as a raw `go`
  statement or `time.Now`, is invisible to the simulation. A linter and a
  determinism check catch most of these.

## When not to use it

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
