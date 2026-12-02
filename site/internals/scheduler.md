# The scheduler

Everything rests on one idea: **only one simulated goroutine runs at a
time, and the seed decides which.**

## The baton

Every simulated goroutine is a real Go goroutine. A scheduler loop holds
a baton, and at any moment exactly one goroutine has it. A goroutine runs
until it reaches a World operation (a channel operation, a lock, a sleep,
a file write, a `Select`), then hands the baton back. The scheduler picks
the next goroutine to run and passes the baton to it.

```text
 scheduler ──baton──▶ goroutine A runs ... reaches c.Send(v) ──baton──▶ scheduler
           picks B ──baton──▶ goroutine B runs ... reaches mu.Lock() ──▶ scheduler
           picks A ...
```

Because only the baton-holder runs, everything between two World
operations is atomic from the simulation's point of view. And because the
choice of who runs next comes from the seed, the whole interleaving is a
function of the seed.

Every World operation is a **scheduling point**, including `Lock` and
`RLock`, so races between separate critical sections are explored, and
every operation of dst's typed atomics (`dst.Int64`, `dst.Pointer[T]`,
...), so lock-free races between them are too. Plain memory accesses and
`sync/atomic` between World operations aren't interleaved: a loop that
spins on a `sync/atomic` needs `w.Yield()`, and data races between
simulated goroutines need the code's ordinary tests under `-race`
([Limits](/limits#atomics-and-data-races)).

## Choosing who runs next

Half the seeds choose **uniformly** among the runnable goroutines. The
other half use **PCT**, probabilistic concurrency testing:

- every goroutine gets a random priority, and the highest-priority
  runnable goroutine always runs;
- at 0 to 2 random steps, the running goroutine drops below all others.

Uniform choice almost never starves a goroutine for long, and PCT does it
on purpose. It reaches orderings where one goroutine sits idle while the
others run for a long stretch, which is where many ordering bugs live.
With PCT, a bug that needs *d* specific orderings is found with
probability at least about 1/(n·k^(d−1)) per run, for *n* goroutines and
*k* steps.

One guard applies under both: a goroutine picked 100 times in a row while
others wait is demoted, so a polling loop can't starve the goroutine it's
waiting for.

## Virtual time

There's one true timeline, and it doesn't move on its own. The clock
advances only when **no goroutine can run**, and then straight to the
next timer. A protocol that sleeps for ten seconds costs nothing while it
sleeps. How much faster than real time a run goes depends on how much
the code computes between waits: on one core, raft's everything-at-once
test runs about 43 times faster, the quickstart's store over 2,000 times
([Performance](/reference/performance)).

Each host reads its own clock: true time plus an offset, with a drift
in rate, drawn per seed (default up to 10ms and 100ppm) and kept across
restarts. A host's `Now`, sleeps, timers and deadlines all follow its
clock. Network latency and disk speed are in true time, and so are the
checks.

## Hosts and processes

A host groups processes with disks, named devices, a network address and
a clock. Each process is a group of goroutines with its own World; the
processes of one host share its clock, disks and address.

- **Power loss** stops every goroutine on the host at once, wherever each
  is. Their deferred functions don't run, as with a power cut. The
  goroutines stay parked forever, so nothing they would have done after
  that point happens. Timers never fire again, connections go silent,
  and the disk keeps only what was durable.
- **Kill** stops one process but not the host: the disk keeps everything
  in the page cache, synced or not, and the kernel closes its sockets, so
  peers see EOF and resets. **Termination** sends SIGTERM first and kills
  after a grace period.
- **Restart** runs the process's start function again on what the disk
  kept. Nothing in memory survives.
- **Pause** stops the goroutines without ending them, like a long GC
  pause or a frozen VM. The clock keeps going, so on resume timers fire
  late, all at once.
- **Lose** takes a host that never comes back, disk and all: a dead
  server, to be replaced through membership changes.

## What the scheduler catches

Because it sees every goroutine, the scheduler can name problems a real
runtime can't:

- **Deadlock:** every goroutine blocked. The report lists what each one
  waits for ("receive from chan#12 (empty)", "lock", "WaitGroup.Wait").
- **Leaks and lost liveness:** workload goroutines still running when the
  run ends.
- **Blocking outside the World:** a goroutine that holds the baton for 10
  seconds of wall time is stuck in something the simulation doesn't
  control (a raw channel, real I/O). The **watchdog** reports it with
  the goroutine's stack instead of hanging.
- **Misuse:** a World operation from a goroutine the World didn't start
  (a leftover `go` statement). It's checked on every operation where
  reading the goroutine's identity is cheap (amd64 and arm64).
- **Step and time limits:** a run that goes on too long fails, naming the
  busiest goroutines.

## The fingerprint

Every scheduling decision, timer firing and traced event is folded into a
running hash, the **fingerprint**. Two runs with equal fingerprints made
the same decisions. Every 1,000 steps the scheduler records a checkpoint
of it, which is how [determinism checks](/internals/determinism) locate
where two runs of a seed parted ways.
