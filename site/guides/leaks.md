# Leak detection

A file, a connection or a listener that is opened and never closed
holds a descriptor, a lock or a port for as long as the process lives.
The bug hides on paths a normal run never takes: an error return, a
retry, a restart.

**Leak detection** tracks every handle a simulated process opens, and
fails the seed when one was dropped while still open, so nothing can
ever close it. It does for handles what goleak does for goroutines.

```sh
go test -dst.leaks ./...
```

or in the test itself, so CI and everyone else gets it:

<<< @/snippets/leaks/leaks.go#turn-on

It is one of the [detectors](/guides/detectors).

## What it finds

This function forgets to close the file on its error path:

<<< @/snippets/leaks/leaks.go#error-path

When a process runs it, the seed fails with a `LeakError`, kind `leak`:

```text
leak: leaked handles (unreachable while open, so nothing can ever close
them): 1 handles; first: file opened in example.com/store.appendEntry
unreachable while open (nobody can close them):
  file "wal.log", host db incarnation 0, opened at
  example.com/store.appendEntry (/src/store/store.go:14)
```

## Reading a finding

Each line is one handle:

- **The kind:** `file`, `lock`, `conn`, `listener` or `packetconn`.
- **The name your program gave it:** the path, the address or the lock's
  name. For an accepted connection, it is the listener's address and the
  accept's number.
- **The host and incarnation** that opened it.
- **The open site:** the function and file:line.

Equal findings are one line with a count, such as `(x4)`. Lines are
sorted by site, so one seed always gives the same text.

To fix one, close the handle on every path out of the function that owns
it. `defer f.Close()` right after the open succeeds is the usual cure.

## How it's controlled

| | |
|---|---|
| **Enabled by** | `-dst.leaks` or `Options.Leaks`. |
| **What's tracked** | What a simulated process opens through its World: files, advisory locks (`dst.LockFile`), connections, listeners and UDP sockets. It works the same for the built-in devices and [your own](/guides/devices). `dst.NetPipe` and `dst.Pipe` are not tracked. |
| **When a seed is judged** | At its end, and at the end of every process incarnation: an `Exit`, a termination, a kill, a crash or a power loss. A leak in a process that later restarted is reported too. A seed the watchdog aborted is not judged. |
| **On a finding** | The seed fails. The leak options differ in what they count, below. |
| **Effect on the run** | None, except one: judging runs garbage collections, which empty every `sync.Pool` ([limits](/limits#leak-detection-and-what-its-tracking-costs)). |
| **Cost** | About 3 ms a seed in a restart-heavy example. [Internals](/internals/leaks#what-it-costs). |

A **leak** is a handle that became unreachable while it was still open.
A handle that a variable, a field or a goroutine still reaches is not a
leak, closed or not. Three options change what counts:

| Option | Counts | Fails the seed |
|---|---|---|
| `Leaks` | handles unreachable while open | yes |
| `LeaksAtExit` | those, plus handles still open at a clean exit, reachable or not | yes |
| `UseAfterClose` | calls on a closed handle | no, it reports |

`LeaksAtExit` catches "forgot to close in shutdown" when a global still
holds the handle. It implies `Leaks`.

<<< @/snippets/leaks/leaks.go#at-exit

A **clean exit** is `w.Exit(0)`, or a termination (SIGTERM) after which
every goroutine returned. A kill, a crash, a power loss, `w.Exit` with
another code and a termination that ran out of grace are not clean. A
start function returning is not an exit.

`w.Exit` runs no deferred functions, like `os.Exit`. A handle behind a
pending `defer f.Close()` is reported, so close before exiting.
Goroutines still running at a clean exit are not reported yet.

`UseAfterClose` records three kinds of event, and never fails a seed:

<<< @/snippets/leaks/leaks.go#use-after-close

- **A call that starts after another goroutine closed the handle,** with
  the closing site and the using site.
- **A double `Close` from another goroutine.**
- **A use or second `Close` in the goroutine that closed it,** counted
  apart as "same goroutine". It is a plain bug, or the `defer f.Close()`
  plus an explicit `f.Close()` idiom.

An operation already blocked in the handle when `Close` ran is never
reported, because closing a listener to stop its `Accept` is how programs
shut down. Other shutdown idioms still show up, such as a proxy whose
two copy halves each close both connections. Read the groups by site.
The counts are in the seed's record, the sweep summary and `-dst.json`.
It stays reporting only until the numbers say which kinds are precise
enough to fail on.

## What it reports that may be safe

A handle is unreachable from its last use, not from the end of its
scope. A process that opens a file, uses it and then waits an hour has a
leak during the hour:

<<< @/snippets/leaks/leaks.go#liveness

If the handle should stay open, something must still hold it: a field
the program keeps, or a use after the wait. `_ = f` does not help,
because the compiler drops it.

A handle closed through `dst.As` is also reported. Unwrapping to the
inner handle and closing it bypasses the record, so close the handle the
World gave you. A handle that only a pending timer callback reaches, such
as an idle reaper started with `w.AfterFunc`, is not a leak.

## The knobs

| Option | Flag | Default | Meaning |
|---|---|---|---|
| `Leaks` | `-dst.leaks` | off | fail a seed that dropped handles open |
| `LeaksAtExit` | `-dst.leaksatexit` | off | also fail for handles open at a clean exit; implies `Leaks` |
| `UseAfterClose` | `-dst.useafterclose` | off | report use after close |
| `FreshPools` | `-dst.freshpools` | off | start every seed with empty pools, so a `-dst.leaks` run repeats exactly |

Use `FreshPools` when your code or a library depends on a `sync.Pool`'s
contents. In simulated code, use `dst.Pool`, which judging doesn't
affect. A registry holds at most 8192 open handles. Past that, handles
work but go untracked, and the seed's record and the sweep summary say
so. See [limits](/limits#leak-detection-and-what-its-tracking-costs).

Next: [Lock-order detection](/guides/lockdep).
