# Why simulate?

Distributed and storage systems fail in the gaps between steps. A process
crashes after writing a record but before syncing it. A partition heals
just as a new leader is elected. A retry lands after the timeout that
triggered it, and both take effect. None of these is exotic: each happens
in production every week, somewhere. They're rare per run, though, and that's
why ordinary tests miss them.

## The problem with ordinary tests

A unit test checks the paths you thought of. An integration test runs the
real thing, but the operating system decides which goroutine runs when,
how long a packet takes, and whether a crash ever lands at an interesting
moment. You can run it ten thousand times and never see the interleaving
that loses data. And on the day it does fail, the failure is a flake: you
can't make it happen again, so you can't debug it.

## The idea

Take away the operating system's choices and make them yours.

If every source of nondeterminism in a program goes through one
interface, a test can replace that interface with a simulation:

- **Scheduling.** Only one goroutine runs at a time, and a seeded random
  number generator picks which.
- **Time.** It's virtual: when every goroutine is waiting, the clock jumps
  straight to the next timer, so ten seconds of protocol time cost
  milliseconds.
- **Disk and network.** They're simulated too, with faults drawn from the
  same seed: torn writes, lost fsyncs, partitions, resets, slow links.
- **Crashes.** Whole hosts can lose power, restart, pause or be lost for good, and single processes can be killed.

Now a run is a pure function of its seed. Run a thousand seeds and you've
explored a thousand histories. When one fails, run it again: it fails the
same way, at the same step, every time.

This is deterministic simulation testing. FoundationDB built it in from
the start, TigerBeetle made it central, and Antithesis sells it as a
service for any software running in a container. go-dst-kit brings it to
ordinary Go.

## What makes Go hard

Go's concurrency is part of the language. `go`, channels and `select`
aren't library calls a test can intercept, and the runtime's scheduler,
timers and network poller are global. A simulation can't simply wrap
them.

So go-dst-kit asks the code to meet it halfway. Code takes a `*dst.World`
and uses it for everything that waits or is nondeterministic:

<<< @/snippets/why/why.go#subst

The shape of the code doesn't change, and a tool, `dstmigrate`, makes the
substitutions it can recognise (the `go` statements, channels, `select`,
locks, timers and `os` calls in your own packages). What it can't
recognise, such as a library that starts its own goroutines, is left for
you, and the [migration guide](/guides/migrating) says how much that
usually is. In production the World is real, and each
call is the plain standard library one behind a single branch. In tests
the World is simulated.

## What you get

- **Bugs you'd never reach.** The case studies are full of bugs that
  needed two faults at the right moment: a crash during a merge, then a
  second crash during recovery from the first.
- **Failures you can debug.** Replay a failing seed with an event log of
  every scheduling decision, message, crash and fault. A debugger or
  extra logging doesn't make the bug disappear.
- **Speed.** Simulated time skips every wait. On one core, raft's
  everything-at-once test runs about 43 times faster than real time and
  pebble's about 170 times; the quickstart's store, which mostly waits,
  over 2,000 times. Seeds run in parallel across cores
  ([Performance](/reference/performance)).
- **Confidence that means something.** Every check is shown to fail on a
  bug planted for it, so a passing sweep is evidence, not silence. It's
  still evidence from the histories the sweep sampled, not a proof.

## What it costs

- **A migration.** The substitutions in your own code are mechanical, and
  a tool makes them. Code that depends on libraries which start their own
  goroutines or do their own I/O needs an adapter or a fake, and that part
  isn't. How much of it there is depends on the code's shape, from a
  self-contained package to a storage engine with its own I/O layer
  ([difficulty levels](/guides/migrating#how-hard-will-it-be)).
- **A harness.** You write the test: hosts, a workload, and checks
  that state what the system promises. That's real work, and it's where
  most of the value comes from.
- **Discipline about escapes.** Anything that bypasses the World (a raw
  `go` statement, `time.Now`, map iteration order deciding behaviour) is
  invisible to the simulation. A linter and a determinism check catch
  most of these.

## When not to use it

A simulation tests the logic of a concurrent, failure-prone program. It
is the wrong tool for the rest:

- **Code without concurrency or failure.** A parser or a pure function
  has no interleavings and nothing to crash: unit tests and Go's fuzzing
  cover it better.
- **Speed.** Simulated time costs nothing, so a simulation says nothing
  about throughput, latency budgets or GC pauses. Benchmark and load-test
  the real thing.
- **The real platform.** The simulated disk and network model what a
  real one may do, not what ext4, a particular SSD or the kernel's TCP
  stack does. A bug in those, or in how your code configures them, needs
  tests on real infrastructure, such as Jepsen-style fault injection.
- **Code the World can't reach.** A dependency that starts its own
  goroutines or does its own I/O (a cgo library, a database driver) runs
  outside the simulation. You fake it at its boundary
  ([Services you don't run](/guides/services)), and the simulation tests
  your side of that boundary, not the dependency.

If your system has goroutines, a disk, a network, or anything that must
survive a crash, the [quickstart](/start/quickstart) shows in ten minutes
what a simulation finds that a test doesn't.
