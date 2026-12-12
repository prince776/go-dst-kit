# How leak detection works

A handle the program can no longer name can never be closed. Leak
detection asks the garbage collector which handles are in that state.
This is the idea behind finalizer-based leak checks, and behind goleak
for goroutines. Here the question is asked with Go's `weak` pointers, so
tracking keeps nothing alive. [Leak detection](/guides/leaks) says how to
use it.

## The registry

Every handle that the World's filesystem or network gives simulated code
gets an **entry** in a per-run registry (`internal/resourcetrack`). An
entry holds:

- the kind: file, lock, connection, listener or packet connection;
- the name the program asked for;
- the host and task that opened it, and the process incarnation;
- the open site as program counters, turned into text only when a report
  is rendered.

There is no registry in the real World. Production code gets the
standard library's types exactly.

An entry never refers to its handle. The program holds a wrapper, and the
entry holds a closure over a `weak.Pointer` to that wrapper. Once the
collector has collected the wrapper, the entry reads as unreachable.
Closing the handle removes the entry from the open set.

## The wrappers

Tracking sits at the World boundary. The simulated World's `FS` and `Net`
are wrapped (`trackFS`, `trackNet` in `dst`) before the program sees
them, whatever device is below. Built-in and user-written devices get the
same wrapping, so no device carries a hook
([no special treatment](/guides/custom-devices)).

A wrapper must change nothing the program can see, or tracking would move
the schedule it watches. So:

- **Names come from the program's own arguments:** the path, the
  address, the dir and pattern of a temp file. An accepted connection is
  the listener's address and an ordinal. A wrapper never asks the device
  for a name, because a device method may take a lock and yield.
- **The method set matches the inner handle's.** Standard code asserts
  optional interfaces (`io.ReaderFrom`, `io.WriterTo`, `io.StringWriter`,
  `CloseWrite`, `CloseRead`) and takes another path when they are missing.
  So each kind has **generated variants**, one type per combination of
  those interfaces the inner handle implements. That is 32 for a
  connection, 8 for a file, 2 for a packet connection and 1 for a
  listener, as `httpsnoop` does for `http.ResponseWriter`.
- **The variants come from one table** (`go generate ./dst`). A parity
  test checks every combination by reflection, and a staleness test fails
  if the generated file is behind.
- **Other optional methods** (socket setters, `Fdatasync`) are reached
  through `dst.As`, which the wrappers' `Unwrap` supports.
- **Every method is an explicit forward.** The use-after-close hook is
  the first statement of each. `Close` is the one interception: it
  unregisters, then forwards.
- **Every way to open is covered:** `Open`, `Create`, `OpenFile`,
  `CreateTemp`, the `DirFS` the filesystem hands out and `LockFile`, and
  on the network `Listen`, `Dial`, `DialContext` and `ListenPacket`.

A lock is not a handle but an unlock function. Its entry's liveness is a
weak pointer to a small holder that the returned function captures.
Calling the function counts as close.

## When a leak is decided

A leak is a handle that became **unreachable while open**. The compiler's
liveness decides what is reachable. A variable the code never reads
again is dead from its last use, so a handle last used before a long wait
is reported.

The registry judges at two moments.

**At the end of a seed.** The run is over, and it is not yet released.
Release drops the scheduler's pending timers, so a handle that only a
timer callback reaches, such as the idle-reaper idiom
`w.AfterFunc(idle, func() { f.Close() })`, is not a leak. `runtime.GC()`
runs twice, because a `sync.Pool`'s victim cache survives one
collection. Then every open entry whose weak pointer is nil is a leak. A
seed the watchdog aborted is not judged, because its last goroutine may
still be running.

**At the end of every process incarnation.** It happens before the
incarnation's entries are moved or dropped:

| The incarnation ended by | Its open entries | Reported |
|---|---|---|
| `w.Exit(0)`, or a termination that drained | snapshotted | by `LeaksAtExit`, reachable or not, unless already reported as leaks |
| a kill, a crash, a power loss | dropped, because killed goroutines run no defers and the handles died with the process | never |

Before either, the registry runs two collections, only when the
incarnation has something open. It records the entries that are already
unreachable as leaks. A handle still reachable at a crash, such as one a
killed goroutine's frame holds, is *dropped by the crash*, not a leak.

## Fakes and devices

A fake is reached through `dst.Call`, which returns an arbitrary type, so
the kit can't wrap it as it wraps `FS` and `Net`. `dst.Opened` is the
registration the fake calls itself, and it is **one mechanism**: the FS
and Net wrappers build their entries and their `trackClose` (the close and
use hook) with the same functions `Opened` uses (`newEntry`, the
registry's `Register`, `trackClose.close` and `use`). The typed wrappers
are a convenience on top. An entry from `Opened` has the same fields, the
same weak liveness, and the same end-of-process, crash, report and replay
paths.

Every simulated World of a run finds the run's registry through the
scheduler, a device's own World (`sim.Env.World()`) and the network's
included, so a device that passes its own World is tracked like one that
passes a process's.

Four things are special, all for a fake behind a `dst.Call`:

- **The owner.** With a service host, the operation runs in a task of
  the service host's machine, with no frame of the caller on its stack.
  `Call` captures the host, incarnation, task and stack of the goroutine
  that made it (never the machine of the World it was given) when a
  detector is on, and an entry opened inside the operation, or in a
  goroutine the operation started with `w.Go`, takes them. Where no
  program task runs (a device's timer callback), the owner is the World's
  own machine, reported under its host. A goroutine shares the call only
  while it is open: after the call delivered or discarded its result (a
  server loop started lazily by a fake's first call), it registers at
  once, as its own.
  With no detector on, `Call` captures nothing and allocates nothing more
  than before.
- **Delivery.** An entry opened inside a `Call` is parked on the call and
  registered only when the call hands its result to the caller, in the
  caller's goroutine. A result that is discarded (`FailAfter`, a stop at a
  step, a caller that gave up) registers nothing. A caller whose
  incarnation has ended registers nothing. A value returned with an error
  counts as delivered. An inner `Call` inside an outer one's operation
  hands its entries up to the outer one, so a discarded outer result
  discards them too.
- **Tiny values.** Go places a zero-size or pointer-free value under 16
  bytes beside others, so a weak pointer to one never reads as dropped.
  `Opened` refuses them with a misuse error when tracking is on.
- **The open site.** The captured stack starts in the fake, then, for a
  service host, continues with the caller's. The site is the first frame
  that is not the kit's, not in the package of the function that called
  `Opened`, and not in a `_test.go` file; failing that, the first not in
  that package; failing that, the first not in a `_test.go` file (program
  and fake in one package); failing that, the first not the kit's. Files keep the
  plain rule (the first frame not the kit's).

## Use after close

The hook at the head of each forwarding method reads one flag when
recording is off. With it on, a call that **starts** on an already
closed handle is recorded. The first `Close` remembers its task and site.

An operation already blocked inside the handle when it was closed never
reaches the hook again, so the shutdown idiom is quiet by construction.
Accessors that work on a closed handle in the standard library (`Name`,
`LocalAddr`, `RemoteAddr`, `Addr`) are not hooked.

Events are grouped by kind, operation, handle kind and both sites, with a
count. The groups kept per seed are capped, and the counts are not.

It reports and never fails a seed. A call that reaches the inner handle
through `dst.As` skips the hook, and a `Close` through the unwrapped
handle is invisible.

## The cap

A registry keeps at most 8192 open entries, and as many exited and leaked
ones. Past the cap a handle still works and is simply untracked. The
seed's record and the sweep summary say so. The cap alone fails no seed.

## What it costs

On an example whose process is terminated and restarted every few hundred
milliseconds, `-dst.leaks` took about 3 ms more per seed (7.5 ms to
10.5 ms). Nearly all of it is the two collections at the end of the run
and of each incarnation. `-dst.useafterclose` was within noise of off
(about 5%), on that example and on a larger system's whole test suite.

The cost of `-dst.leaks` grows with the live heap and with the number of
incarnation ends that have handles open.

## Why the run is unchanged

Tracking never waits, yields, draws a random number or calls a device.
So the same seed has the same fingerprint, steps and simulated time:

- with `-dst.useafterclose` on or off;
- with `-dst.leaks` on or off, for code that doesn't observe the
  collector. A differential test over a user-written disk and network
  whose every method yields checks this.

The exception is the judging. The two `runtime.GC()` calls at each
incarnation end that has handles open empty every process-wide
`sync.Pool`. Code whose path depends on a pool's contents (a library's
pooled buffers), on weak pointers, on finalizers or on cleanups can take
another path with `-dst.leaks` on. The collections can't be dropped,
because the verdict needs them.

`-dst.freshpools` is the tool for such programs:

- The runner runs two collections before each seed in a worker, so every
  seed starts with empty pools, whatever the worker ran before.
- A `-dst.leaks` run is then repeatable. It still differs from a run
  without `-dst.leaks`, because the collections inside the run happen.
- A replay is a fresh process, so it starts with empty pools as well.

Within one build, the collector is precise and the program's state at a
given point is a function of the seed. So the same seed makes the same
unreachable set. A different Go version, or a `-N -l` or `-cover` build,
can change what the compiler keeps live.

The report is a pure function of the findings. It is sorted by open site,
name, kind, host and incarnation, never by an ID, an address or the order
things happened in. Equal findings are merged. A worker process gives the
same text as the test process.

The first line is one plain sentence whose grammar follows its count:
`leak: 1 handle dropped while open (nothing can close it); first: file
opened in example.com/store.appendEntry`, or `2 handles ... (nothing can
close them)`, with `, 2 handles still open at a clean exit` added when
the run has exit findings. `Signature` folds the singular and the plural
into one, so a bug that leaks one handle in one seed and two in another is
one signature.

## Failing a seed

All detectors share one shape, in `dsttest/findings.go`.

- The findings are a `LeakError`, kind `leak`, or a `LockOrderError`,
  kind `lockorder`.
- A seed that also failed on its own keeps its failure first, with its
  kind and its signature. The findings are joined after it.
- When lock-order and leak detection both fail one seed, both findings
  are in one error. The lock-order findings come first and the leaks
  after, and `errors.As` finds each type.
- With no failure of the seed's own, the kind is `lockorder`, the first
  detector's.
- The detectors share one join, split and wire shape, so a new detector
  adds a row.
- The record crosses the worker pipe. A replay line carries the detector
  flags given on the command line (`-dst.leaks`, `-dst.leaksatexit`,
  `-dst.useafterclose`, `-dst.lockdep`, `-dst.lockdepmax=N`), because a
  replay is a fresh process. An `Options` field needs no flag, because
  the test sets it again.
