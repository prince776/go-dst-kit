# The scheduler

**Only one simulated goroutine runs at a time, and the seed decides
which.**

## The baton

Each simulated goroutine is a real goroutine, but only the one holding
the baton runs. At a World operation (a channel operation, a lock, a
sleep, a file write, a `Select`) it hands the baton back, and the
scheduler picks who runs next.

```text
 scheduler ──baton──▶ goroutine A runs ... reaches c.Send(v) ──baton──▶ scheduler
           picks B ──baton──▶ goroutine B runs ... reaches mu.Lock() ──▶ scheduler
           picks A ...
```

Code between World operations is therefore atomic, and the interleaving
is a function of the seed.

Every World operation is a **scheduling point**, including `Lock`,
`RLock` and dst's typed atomics (`dst.Int64`, `dst.Pointer[T]`, ...), so
races between critical sections and lock-free races are explored. Plain
memory accesses and `sync/atomic` are not: spinning on them needs
`w.Yield()`, and data races need ordinary tests under `-race`
([Limits](/limits#atomics-and-data-races)).

## Choosing who runs next

Half the seeds pick **uniformly** among runnable goroutines. The rest
use **PCT**, probabilistic concurrency testing:

- each goroutine gets a random priority, and the highest runnable one
  runs;
- at 0 to 2 random steps, the running goroutine drops below all others.

PCT starves goroutines on purpose, where many ordering bugs live. It
finds a bug needing *d* specific orderings with probability at least
about 1/(n·k^(d−1)) per run, for *n* goroutines and *k* steps.

Under both, a goroutine picked 100 times in a row while others wait is
demoted, so a polling loop can't starve what it waits for.

## Virtual time

The clock moves only when **no goroutine can run**, straight to the next
timer, so sleeping is free. On one core, raft's busiest test runs about
43× faster than real time and the quickstart's store over 2,000×
([Performance](/reference/performance)).

Each host's clock adds an offset and a rate drift to true time, drawn per
seed (default up to 10ms and 100ppm) and kept across restarts. `Now`,
sleeps, timers and deadlines follow it; network latency, disk speed and
checks use true time.

## Hosts and processes

A host has processes, disks, named devices, an address and a clock. A
process is a group of goroutines with its own World.

- **Power loss** freezes the host's goroutines for good; deferred
  functions don't run. Timers never fire, connections go silent, and the
  disk keeps only what was durable.
- **Kill** stops one process. The disk keeps the page cache, and the
  kernel closes its sockets, so peers see EOF and resets.
  **Termination** sends SIGTERM, then kills after a grace period.
- **Restart** reruns the start function on what the disk kept; memory
  is gone.
- **Pause** freezes the goroutines, like a long GC pause or a frozen VM.
  The clock runs on, so timers fire late, all at once.
- **Lose** removes a host for good, disk and all: a dead server, replaced
  through membership changes.

## What the scheduler catches

Seeing every goroutine, it names problems a real runtime can't:

- **Deadlock:** all goroutines blocked, each listed with what it waits
  for ("receive from chan#12 (empty)", "lock", "WaitGroup.Wait").
- **Leaks and lost liveness:** workload goroutines still running at the
  end.
- **Blocking outside the World:** holding the baton for 10 seconds of
  wall time (50 under `-race`) means a raw channel or real I/O, or a
  loop: the **watchdog** reports the stack instead of hanging. A
  goroutine computing fails only if the process used half that in CPU
  (or held it six times as long), so one starved on a loaded machine
  isn't blamed; a failure in go-dst-kit's own code says so.
- **Misuse:** a World operation from a goroutine the World didn't start,
  like a leftover `go` statement (checked on every operation on amd64
  and arm64, where reading goroutine identity is cheap).
- **Step and time limits:** an overlong run fails, naming its busiest
  goroutines.

## The fingerprint

Every scheduling decision, timer firing and traced event folds into a
running hash, the **fingerprint**: equal fingerprints, same decisions. A
checkpoint every 1,000 steps lets [determinism
checks](/internals/determinism) find where two runs diverged.
