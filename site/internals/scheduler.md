# The scheduler

**Only one simulated goroutine runs at a time, and the seed decides
which.**

## The baton

Each simulated goroutine is a real goroutine, but only the one holding
the baton runs. At each World operation, such as a channel operation, a
lock, a sleep, a file write or a `Select`, it hands the baton back, and
the scheduler picks which goroutine runs next. One goroutine's run from
receiving the baton to handing it back is a **step**.

```text
 scheduler ──baton──▶ goroutine A runs ... reaches c.Send(v) ──baton──▶ scheduler
           picks B ──baton──▶ goroutine B runs ... reaches mu.Lock() ──▶ scheduler
           picks A ...
```

Code between World operations is therefore atomic, and the interleaving
is a function of the seed.

Every World operation is a **scheduling point**. That includes `Lock`,
`RLock` and dst's typed atomics (`dst.Int64`, `dst.Pointer[T]`, ...), so
both races between critical sections and lock-free races are explored.
Operations that only let others go on (`Unlock`, `RUnlock`, `Done`,
`Signal`, `Broadcast`) are not, nor are the `Do` of a finished `Once` and a
`Wait` whose count is already zero: the code around them runs as one
piece. In two cases another goroutine could tell, and there the operation
itself has two outcomes, which the seed chooses between
([try-may-find-it-held], [unlocked-signal-may-miss]):

- `TryLock` and `TryRLock` can fail on a free lock that was held at some
  moment since the goroutine came to the call.
- `Signal` and `Broadcast` without the lock can miss a goroutine that has
  just begun to wait: in Go it may still be between its check of the
  condition and its `Wait`.

Plain memory accesses and `sync/atomic` are not scheduling points. A
loop that spins on them needs `w.Yield()`, and data races need [race
detection](/guides/race) or ordinary tests under `-race`
([Limits](/limits#atomics-and-data-races)).

## Atomics and spin-waits

dst's typed atomics are the World's replacements for `sync/atomic`'s
types, method for method. In the real World, each method is the
`sync/atomic` call, inlined, behind the one branch every dst primitive
has, with no allocation. In a simulation:

- **Each operation is a scheduling point**
  ([atomic-is-a-scheduling-point]). Another goroutine may run before it
  takes effect, so a lost update between a `Load` and a `Store` is found.
- **Alone, it takes no step** ([atomic-skip-when-alone]). When no other
  goroutine is runnable and no timer is due, nothing could run in between, so the seed's
  schedule doesn't grow.
- **A spin-wait parks** ([atomic-spin-progresses]). A goroutine that
  reads atomics 64 times with nothing else happening waits until
  another goroutine takes a step or a timer fires, and meanwhile time
  creeps on ([Virtual time](#virtual-time)). Spinning on a sleeping
  goroutine therefore lets time advance to its wake-up. If nothing else
  can ever happen, the goroutine keeps spinning rather than being called
  a deadlock, and after 30,000 rounds of nothing but spinning the run
  fails as a **livelock**.
- **Off a simulated goroutine**, for example in an `Always` check, a
  timer callback, a crash hook or a finalizer, it is only the
  `sync/atomic` call. It is not a scheduling point and reports nothing
  ([atomic-plain-off-task]).
- Code that uses no dst atomics schedules exactly as it did before they
  existed ([atomic-unchanged-elsewhere]).

Loops without an atomic have two calls to choose from. Both are
`runtime.Gosched` in the real World, but they differ in a simulation,
because time is virtual. A goroutine that only offers a turn stays
runnable, and the clock hardly moves while a goroutine can run. So a
spin that waits for a sleeping goroutine needs `Yield`, which waits for
progress, and a loop doing its own work needs `Gosched`, which doesn't.

| Loop | Call | In a simulation |
|---|---|---|
| waits for another goroutine (a spin) | `w.Yield()` | returns once another goroutine has taken a step or time has advanced. A spin that nothing can end is a deadlock ([yield-waits-for-progress]) |
| makes its own progress and offers others a turn | `w.Gosched()` | a plain scheduling point that never waits for time ([gosched-stays-runnable]) |

Using the wrong one shows up in the run. `Yield` in a loop that makes
its own progress, with nothing else runnable, takes simulated time on
each turn, more and more of it. `Gosched` in a spin lets time pass only
after 100,000 steps, and then slowly.

## Choosing who runs next

Half the seeds pick **uniformly** among runnable goroutines. The rest
use **PCT**, probabilistic concurrency testing:

- Each goroutine gets a random priority, and the highest runnable one
  runs.
- At 0 to 2 random steps, the running goroutine drops below all others.

PCT starves goroutines on purpose, because many ordering bugs live
there. It finds a bug needing *d* specific orderings with probability at
least about 1/(n·k^(d−1)) per run, for *n* goroutines and *k* steps.

With either method, a goroutine picked 100 times in a row while others
wait is demoted, so a polling loop can't starve what it waits for.

## Virtual time

There is one true timeline. It never goes back, and never passes a
pending event (a timer, a message's arrival, the end of an fsync). It
moves in four ways:

- **Idle.** When no goroutine can run, it jumps straight to the next
  event, so sleeping is free. A paused host's goroutines can't run.
- **Working** ([work-takes-time]). In half the seeds, during the fault
  phase, it also moves a little while goroutines can run, as if one had
  been preempted. So a lease can run out between a check and the act it
  guards, and a second request can arrive in the middle of the first.
  Each seed draws a chance per step (0.1% to 30%) and how much one busy
  stretch may take (10µs to 100ms). The report's `settings:` line shows
  both, and `Options.ExactTime` turns it off, for a test that asserts
  exact times. Faults strike at their drawn times all the same
  ([faults-on-time]). Work that takes longer in production can be marked
  with [`dst.Work`](/guides/work): its goroutine then sleeps for a drawn
  time, which a pause of its host prolongs.
- **Polling** ([atomic-spin-progresses], [yield-waits-for-progress]). A
  loop that only reads atomics or calls `w.Yield()` is waiting. Time
  creeps on, a microsecond a round and more the longer the loop goes on.
  So a loop that waits an hour ends soon, and one that checks a flag once
  an item takes little.
- **Busy for long** ([busy-loop-takes-time], [clock-poll-progresses]). A
  loop that takes other steps until a deadline, such as `w.Gosched()` or a
  lock, would never see it pass. Once goroutines could run for 100,000 steps
  on end, each further step takes 100ns, and a microsecond after a
  million. In the same way, once one step has read the clock 100,000
  times, each further read takes 100ns. A clock read is still no
  scheduling point, but for one case: a loop that has read it hundreds of
  thousands of times in one step, and that only a due timer or fault can
  end, lets that happen.

**What is due together fires in any order** ([same-instant-any-order]).
Two timers set for the same moment fire in an order the seed picks, and
the goroutine the first one wakes may be well under way when the second
fires, or hardly begun. As in Go, code can't count on either. A device's
own events (`sim.Env.After`) keep their order, which a network relies on.

How much faster than real time a test runs depends on how much it waits. A small note store
runs over 2,000 times faster on one core, and a busy
five-node consensus test runs tens of times faster
([Performance](/reference/performance)).

Each host's clock adds an offset and a rate drift to true time. Both are
drawn per seed (by default up to 10ms and 100ppm) and kept across
restarts. Everything on a host follows its clock: `Now`, sleeps, timers
and deadlines, its disk, and the latency of the fault points it calls.
Network latency, fault times and checks use true time.

## Hosts and processes

A host has processes, disks, named devices, an address and a clock. A
process is a group of goroutines with its own World.

- **Power off** (`Host.PowerOff`, or the `host.power-loss` fault) halts
  the host's goroutines for good at their next World operation, and
  deferred functions don't run. Timers never fire, connections go
  silent, and the disk keeps only what was durable. **Power on**
  (`Host.PowerOn`) boots the host again.
- **Kill** stops one process. The disk keeps the page cache, and the
  kernel closes the process's sockets, so peers see EOF and resets.
  **Termination** sends SIGTERM, then kills the process after a grace
  period.
- **Restart** reruns the start function on what the disk kept. Memory
  is gone.
- **Pause** (`Pause`, `Resume`) freezes the goroutines, like a long GC
  pause or a frozen VM. The clock keeps running, so timers fire late,
  all at once.
- **Lose** removes a host for good, disk and all. It stands for a dead
  server that is replaced through membership changes.

## What the scheduler catches

The scheduler sees every goroutine, so it can name problems that a real
runtime can't:

- **Deadlock:** all goroutines are blocked. The report lists each one
  with what it waits for ("receive from chan#12 (empty)", "lock",
  "WaitGroup.Wait").
- **Leaks and lost liveness:** workload goroutines are still running at
  the end.
- **Blocking outside the World:** a goroutine that holds the baton for
  10 seconds of wall time (50 under `-race`) is blocked on a raw channel
  or real I/O, or is stuck in a loop. The **watchdog** then reports its
  stack instead of hanging. A goroutine that is computing fails only if
  the process used half that time in CPU, or held the baton six times as
  long, so a goroutine starved on a loaded machine isn't blamed. A
  failure inside go-dst-kit's own code says so.
- **Misuse:** a World operation from a goroutine the World didn't start,
  such as one from a leftover `go` statement. This is checked on every
  operation (below).
- **Step and time limits:** a run that goes on too long fails, naming
  its busiest goroutines.
- **A goroutine ended by `runtime.Goexit`:** `t.FailNow`, `t.Fatal` or
  `require.*` on the test's own `*testing.T`, or a library's Goexit. A
  killed goroutine never ends (it stays parked for good), so a goroutine
  of the run that ends without returning was ended by the program, and
  the run fails with the line that called it. The one exception is
  `dsttest.T`'s `FailNow`, which tells the scheduler first (its failure
  is already recorded). The loop runs on a goroutine of its own, which
  `Run` waits for: a Goexit in an `Always` check ends that goroutine
  rather than the caller's, and fails the run instead of hanging it.

## Knowing which goroutine

Every check above needs to know which goroutine is calling. Go has no
public goroutine identity, so this is the kit's one dependency on the
runtime's internals. It lives in one package, `internal/goid`:

- **On amd64 and arm64**, the identity is the address of the runtime's
  `g` structure for the goroutine, read with two assembly instructions
  in a few nanoseconds. The garbage collector never moves a `g`, and a
  `g` is reused only after its goroutine exits, so two live goroutines
  never share one.
- **Elsewhere** (386, or the `purego` build tag), it is the number
  parsed from the first line of `runtime.Stack`. That takes about 2µs,
  under the runtime's process-wide print lock, so simulations run slower
  there.

Every World operation compares the caller with the goroutine holding the
baton, on every platform. A Go release that changes either mechanism
breaks `internal/goid`'s tests, and the kit claims support for a Go
release only once they pass ([Compatibility](/reference/compatibility)).

## How escapes are found

One registry maps goroutine identities to the run's goroutines. Three
detectors read it:

- **The misuse check** (above). A World operation from a goroutine that
  isn't the baton holder fails the run. A goroutine that belongs to no
  run, such as one from a raw `go` statement, a finalizer or a C
  thread's callback, has its operation turned into a no-op and carries
  on, because ending it could end the process.
- **The stall watcher.** When a goroutine keeps the baton for
  `StallWarn` (250ms of wall time) without a World operation, the
  watcher finds that goroutine in a goroutine profile (every goroutine
  of a run carries the run's profiler label). It then tells two cases
  apart:
  - **Blocked:** in `time.Sleep`, a real channel or timer, a raw lock,
    I/O or a C call. This is an escape, and the warning names where it
    happened. `-dst.strict` turns these warnings into failures.
  - **Busy:** computing. After `BusyAfter` (2s) it gets a "busy"
    warning, never a failure, because it depends on the machine.

  A real wait shorter than `StallWarn` slips under the watcher, and
  `dstlint` is the safety net for those.

  The profile is process-wide and costs the same however many runs read
  it (a stop-the-world and a stack walk of every goroutine), so the runs
  sharing a process take one profile between them, not one each: a
  single sampler, up while any run is, serves every run's watcher, and
  each watcher parses it for its own run's label. Without that, three
  concurrent runs would serialize three walks a tick on the
  stop-the-world, each amplifying the others, until a sample outlasts
  the step it was for — and a sample is only taken as a step's if the
  step is still holding the baton when the sample is done, so a slow
  enough sample means a real stall is never warned of.
- **Foreign goroutines.** A goroutine started outside the World that
  waits on a simulated context fails the run.

A goroutine that relabels itself with `pprof.Do` hides from the stall
watcher ([Escapes](/guides/escapes)).

## A nil World

Library code often takes a World from a config field that callers may
leave unset. `dst.Or(w)` returns `w`, or, when `w` is nil, the calling
goroutine's World: its process's World in a simulation, and the real
World elsewhere. Inside a simulation, a nil World is almost always a
mistake, such as a field never set or one wiped by a struct assignment.
So the run records the first stack frame outside go-dst-kit, and the
sweep warns once per place ([or-falls-back]). The fallback gives the
right World, so the run stays correct, and the warning points at the
field that was probably meant to be set. The fallback to avoid is
`realworld.Default()`, which in a simulation silently runs the real
World.

## The fingerprint

Every scheduling decision, timer firing and traced event is folded into
a running hash, the **fingerprint**. Two runs with equal fingerprints
made the same decisions. A checkpoint every 1,000 steps lets [determinism
checks](/internals/determinism) find where two runs diverged.
