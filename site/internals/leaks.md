# Leak detection

This page explains what `-dst.leaks`, `-dst.leaksatexit` and
`-dst.useafterclose` do while a run goes: the registry of handles, the
wrappers that feed it, how a leak is decided, and why the run itself is
unchanged. For how to turn them on and read a finding, see
[Leak detection](/guides/leaks); for what they cannot see, see
[Limits](/limits).

## The registry

Every handle the World's filesystem or network gives simulated code gets
an **entry** in a per-run registry (`internal/resourcetrack`): its kind
(file, lock, connection, listener, packet connection), the name the
program asked for, the host and task that opened it, the process
incarnation, and the open site as program counters, symbolized only when
a report is rendered. There is no registry in the real World:
production code gets the standard library's types exactly.

An entry never refers to its handle. The handle the program holds is a
wrapper, and the entry holds a closure over a **weak pointer** to that
wrapper (`weak.Pointer`). So tracking keeps nothing alive, and an entry
reads as unreachable once the garbage collector has collected the
wrapper. Closing the handle removes the entry from the open set.

## The wrappers

Tracking sits at the World boundary: the simulated World's `FS` and `Net`
are wrapped (`dst`'s `trackFS` and `trackNet`) before the program sees
them, whatever device is below. Built-in and user-written devices go
through the same wrapping, so no device carries a hook or an annotation
([the built-ins get no special treatment](/guides/custom-devices)).

A wrapper must change nothing the program can see, or tracking would move
the schedule it is watching. So:

- **Names come from the program's own arguments**: the path, the
  address, the dir and pattern of a temp file; an accepted connection is
  the listener's address and an ordinal. The wrapper never calls the
  device to ask for a name, because a device method may take a lock and
  yield.
- **The method set matches the inner handle's.** Standard code asserts
  optional interfaces (`io.ReaderFrom`, `io.WriterTo`, `io.StringWriter`,
  `CloseWrite`, `CloseRead`) and takes another path when they are missing.
  So each kind has **generated variants**, one type per combination of
  those interfaces the inner implements (32 for a connection, 8 for a
  file, 2 for a packet connection, 1 for a listener), as `httpsnoop` does
  for `http.ResponseWriter`. They are generated from one table
  (`go generate ./dst`); a parity test checks every combination by
  reflection and a staleness test fails if the generated file is behind.
  The kit's other optional methods (socket setters, `Fdatasync`, ...) are
  reached through `dst.As`, which the wrappers' `Unwrap` supports.
- **Every method is an explicit forward.** That one place per call is where
  the use-after-close hook sits, as the first statement of each forward
  (`Close` is the one interception: it unregisters, then forwards).
- **Every way to open is covered**: `Open`, `Create`, `OpenFile`,
  `CreateTemp`, the `DirFS` the filesystem hands out, `LockFile`, and
  `Listen`, `Dial`, `DialContext`, `ListenPacket` on the network.

A lock is not a handle but an unlock function; the entry's liveness is a
weak pointer to a small holder the returned function captures, and
calling the function counts as close.

## When a leak is decided

A leak is a handle that became **unreachable while open**. The registry
judges at two moments:

1. **At the end of a seed**, once the run is over and before it is
   released (Release drops the scheduler's pending timers, and a handle
   that only a pending timer callback reaches, the idle-reaper idiom
   `w.AfterFunc(idle, func() { f.Close() })`, is not a leak),
   `runtime.GC()` runs twice (a
   `sync.Pool`'s victim cache survives one collection), and every open
   entry whose weak pointer is nil is a leak.
2. **At the end of every process incarnation**, before its entries are
   moved or dropped. A clean end (`w.Exit(0)`, a termination that
   drained) snapshots the incarnation's open entries; an unclean one
   (kill, crash, power loss) drops them, because killed goroutines run no
   defers and the handles died with the process. Before either, the
   registry runs two collections (only when the incarnation has anything
   open) and records the entries that are already unreachable as leaks. A
   handle still reachable at a crash, say a killed goroutine's frame holds
   it, is *dropped by the crash*, not a leak.

`-dst.leaksatexit` additionally reports the snapshot of the clean ends
(exit code 0), reachable or not, and leaves out those already reported as
leaks.

The compiler's liveness decides what is reachable: a variable the code
never reads again is dead from its last use, which is why a handle that
is last used before a long wait is reported (the guide's liveness gotcha).

## The cap

A registry keeps at most 8192 open entries, and as many exited and leaked
ones. Past the cap a handle still works and is simply untracked; the seed's
record and the sweep's summary note it, and the cap alone fails no seed.

## Determinism

Tracking itself never waits, yields, draws a random number or calls a
device, so the same seed has the same fingerprint, steps and simulated
time with `-dst.useafterclose` on or off, and with `-dst.leaks` on or off
for code that doesn't observe the collector (a differential test over a
user-written disk and network whose every method yields checks it).
The exception is the judging itself: the two `runtime.GC()` calls at each
incarnation end that has handles open empty every process-wide
`sync.Pool`, so code whose path depends on a pool's contents (a library's
pooled buffers), on weak pointers, finalizers or cleanups can take
another path with `-dst.leaks` on. The collections can't be dropped: the
verdict needs them. `-dst.freshpools` is the existing tool for
pool-sensitive programs: with it, the runner runs two collections before
each seed in a worker, so every seed starts with empty pools whatever
the worker ran before, and a `-dst.leaks` run is repeatable (it does not
make the run equal to the run without `-dst.leaks`: the collections
inside the run still happen). A replay is a fresh process, so it starts
with empty pools as well. Within one build, the collector is precise and
the program's state at a given point is a function of the seed, so the
same seed makes the same unreachable set (a different Go version or a
`-N -l` or `-cover` build can change what the compiler keeps live). The report is a pure function of
the findings, sorted by open site, name, kind, host and incarnation
(never by an ID, an address or the order they happened in), with equal
findings merged. A worker process gives the same text as the test
process.

## Use after close

The hook at the head of each forwarding method reads one flag when
recording is off. With it on, a call that **starts** on a handle already
closed is recorded; the first `Close` remembers its task and site. An
operation already blocked inside the handle when it was closed never
reaches the hook again, so the shutdown idiom is quiet by construction.
Events are grouped by kind, operation, handle kind and both sites, with a
count; the groups kept per seed are capped and the counts are not.
Accessors that work on a closed handle in the standard library (`Name`,
`LocalAddr`, `RemoteAddr`, `Addr`) are not hooked. It reports and never
fails a seed. A call that reaches the inner handle through `dst.As` skips
the hook, and a `Close` through the unwrapped handle is invisible.

## Failing a seed

The shape follows the other detectors: the findings are a `LeakError`
(kind `leak`); a seed that also failed on its own keeps its failure first,
its kind and its signature, and the findings are joined after it. When
lock-order detection (`-dst.lockdep`) and leak detection both fail one
seed, both findings are in the one error, the lock-order findings first
and the leaks after, `errors.As` finds each type, and with no failure of
the seed's own the kind is `lockorder`, the first detector's; the two
detectors share one join, split and wire shape (`dsttest/findings.go`),
so a third adds a row. The
record crosses the worker pipe, and a replay line carries `-dst.leaks` and
`-dst.leaksatexit` when the run had them by flag, because a replay is a
fresh process.
