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

## Atomics and spin-waits

dst's typed atomics are `sync/atomic`'s, method for method. In the real
World each is `sync/atomic`'s call, inlined, behind the one branch every
dst primitive has, with no allocation. In a simulation:

- **Each operation is a scheduling point**
  ([atomic-is-a-scheduling-point]): another goroutine may run before it
  takes effect, so a lost update across a `Load` and a `Store` is found.
- **Alone, it takes no step** ([atomic-skip-when-alone]): with no other
  goroutine runnable, nothing could run in between, and the seed's
  schedule doesn't grow.
- **A spin-wait parks** ([atomic-spin-progresses]): a goroutine that
  reads one atomic 4 times with nothing else happening waits until
  another goroutine takes a step or a timer fires, so spinning on a
  sleeping goroutine lets time advance to its wake-up. If nothing else
  can ever happen it keeps spinning rather than being called a deadlock,
  and after 1,000 rounds of nothing but spinning the run fails as a
  **livelock**.
- **Off a simulated goroutine** (an `Always` check, a timer callback, a
  crash hook, a finalizer) it is `sync/atomic`'s alone: no scheduling
  point, no report ([atomic-plain-off-task]).
- Code that uses no dst atomics schedules exactly as it did before they
  existed ([atomic-unchanged-elsewhere]).

For loops without an atomic, two calls. Both are `runtime.Gosched` in
the real World; they differ in a simulation because time is virtual. A
goroutine that only offers a turn stays runnable, and the clock never
advances while one can run: a spin waiting for a sleeping goroutine
needs `Yield`, which waits for progress; a loop doing its own work needs
`Gosched`, which doesn't.

| Loop | Call | In a simulation |
|---|---|---|
| waits for another goroutine (a spin) | `w.Yield()` | returns once another goroutine has taken a step or time has advanced; a spin nothing can end is a deadlock ([yield-waits-for-progress]) |
| makes its own progress and offers others a turn | `w.Gosched()` | a plain scheduling point; never waits for time ([gosched-stays-runnable]) |

The wrong one shows: `Yield` in a self-progressing loop with nothing
else runnable jumps time to the next timer each turn; `Gosched` in a
spin never lets time pass.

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
timer, so sleeping is free. How much faster than real time a test runs
depends on how much it waits: the quickstart's store runs over 2,000×
faster on one core, a busy five-node consensus test tens of times
([Performance](/reference/performance)).

Each host's clock adds an offset and a rate drift to true time, drawn per
seed (default up to 10ms and 100ppm) and kept across restarts. `Now`,
sleeps, timers and deadlines follow it; network latency, disk speed and
checks use true time.

## Hosts and processes

A host has processes, disks, named devices, an address and a clock. A
process is a group of goroutines with its own World.

- **Power off** (`Host.PowerOff`, the `host.power-loss` fault) halts the
  host's goroutines for good at their next World operation; deferred
  functions don't run. Timers never fire, connections go silent, and the
  disk keeps only what was durable. **Power on** (`Host.PowerOn`) boots
  it again.
- **Kill** stops one process. The disk keeps the page cache, and the
  kernel closes its sockets, so peers see EOF and resets.
  **Termination** sends SIGTERM, then kills after a grace period.
- **Restart** reruns the start function on what the disk kept; memory
  is gone.
- **Pause** (`Pause`, `Resume`) freezes the goroutines, like a long GC
  pause or a frozen VM. The clock runs on, so timers fire late, all at
  once.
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
  like a leftover `go` statement, checked on every operation (below).
- **Step and time limits:** an overlong run fails, naming its busiest
  goroutines.

## Knowing which goroutine

Every check above needs to know which goroutine is calling. Go has no
public goroutine identity, so this is the kit's one dependency on the
runtime's internals, in one package (`internal/goid`):

- **On amd64 and arm64**, the address of the runtime's `g` for the
  goroutine, read with two instructions of assembly: a few nanoseconds.
  The collector never moves a `g`, and one is reused only after its
  goroutine exits, so two live goroutines never share one.
- **Elsewhere** (386, the `purego` build tag), the number parsed from
  `runtime.Stack`'s first line: about 2µs, under the runtime's
  process-wide print lock, so simulations run slower there.

Every World operation compares the caller with the goroutine holding the
baton, on every platform. A Go release that changes either way breaks
`internal/goid`'s tests in CI before the kit claims support for it
([Compatibility](/reference/compatibility)).

## How escapes are found

One registry maps goroutine identities to the run's goroutines. Three
detectors read it:

- **The misuse check** (above): a World operation from a goroutine that
  isn't the baton holder fails the run. A goroutine of no run (a raw
  `go`, a finalizer, a C thread's callback) has its operation made a
  no-op and goes on; ending it could end the process.
- **The stall watcher**: when a goroutine keeps the baton for
  `StallWarn` (250ms of wall time) without a World operation, it finds
  that goroutine in a goroutine profile (every goroutine of a run
  carries the run's profiler label) and tells **blocked** (in
  `time.Sleep`, a real channel or timer, a raw lock, I/O, a C call: an
  escape, a warning naming where) from **busy** (computing: a "busy"
  warning after `BusyAfter`, 2s, never a failure, since it depends on
  the machine). `-dst.strict` fails blocked warnings. A shorter real wait
  slips under it; `dstlint` is the net for those.
- **Foreign goroutines**: one started outside the World that waits on a
  simulated context fails the run.

A goroutine that relabels itself with `pprof.Do` hides from the stall
watcher ([Escapes](/guides/escapes)).

## A nil World

Library code often takes a World from a config field that callers may
leave unset. `dst.Or(w)` is `w`, or for nil the calling goroutine's
World: its process's in a simulation, the real one elsewhere. Inside a
simulation a nil World is almost always a mistake (a field never set, or
wiped by a struct assignment), so the run records the first frame
outside go-dst-kit, and the sweep warns once per site
([or-falls-back]). The fallback gives the right World, so the run stays
correct; the warning points at the field that was probably meant to be
set. The fallback to avoid is `realworld.Default()`, which in a simulation
runs the real World without a word.

## The fingerprint

Every scheduling decision, timer firing and traced event folds into a
running hash, the **fingerprint**: equal fingerprints, same decisions. A
checkpoint every 1,000 steps lets [determinism
checks](/internals/determinism) find where two runs diverged.
