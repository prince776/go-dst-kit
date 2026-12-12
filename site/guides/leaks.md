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

A **leak** is a handle that became unreachable while it was still open.
A handle that a variable, a field or a goroutine still reaches is not a
leak, closed or not. Nor is one that only a pending timer callback
reaches, such as an idle reaper started with `w.AfterFunc`.

This function forgets to close the file on its error path:

<<< @/snippets/leaks/leaks.go#error-path

When a process runs it, the seed fails with a `LeakError`, kind `leak`:

```text
leak: 1 handle dropped while open (nothing can close it); first: file opened in example.com/store.appendEntry
unreachable while open (nobody can close them):
  file "wal.log", host db incarnation 0, opened at
  example.com/store.appendEntry (/src/store/store.go:14)
```

## Reading a finding

Each line is one handle:

- **The kind:** `file`, `lock`, `conn`, `listener` or `packetconn`, or the one your fake gave to [`dst.Opened`](#your-own-resources-fakes-and-devices).
- **The name your program gave it:** the path, the address or the lock's
  name. For an accepted connection, it is the listener's address and the
  accept's number.
- **The host, incarnation and open site** (function and file:line).

Equal findings are one line with a count, such as `(x4)`. Lines are
sorted by site, so one seed always gives the same text.

To fix one, close the handle on every path out of the function that owns
it. `defer f.Close()` right after the open succeeds is the usual cure.

## How it's controlled

| | |
|---|---|
| **Enabled by** | `-dst.leaks` or `Options.Leaks`. |
| **What's tracked** | What a simulated process opens through its World: files, advisory locks (`dst.LockFile`), connections, listeners and UDP sockets. It works the same for the built-in devices and [your own](/guides/devices). `dst.NetPipe` and `dst.Pipe` are not tracked. A resource a fake or a device hands out itself is tracked only if it calls `dst.Opened` ([below](#your-own-resources-fakes-and-devices)). |
| **When a seed is judged** | At its end, and at the end of every process incarnation: an `Exit`, a termination, a kill, a crash or a power loss. A leak in a process that later restarted is reported too. A seed the watchdog aborted is not judged. |
| **On a finding** | The seed fails. `LeaksAtExit` counts more; `UseAfterClose` only reports. |
| **Effect on the run** | None, except one: judging runs garbage collections, which empty every `sync.Pool` ([limits](/limits#leak-detection-and-what-its-tracking-costs)). |
| **Cost** | About 3 ms a seed in a restart-heavy example. [Internals](/internals/leaks#what-it-costs). |

Three options change what is counted:

| Option | Counts | Fails the seed |
|---|---|---|
| `Leaks` | handles unreachable while open | yes |
| `LeaksAtExit` | those, plus handles still open at a clean exit, reachable or not | yes |
| `UseAfterClose` | calls on a closed handle | no, it reports |

## Open at a clean exit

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

## Use after close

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
shut down. Other idioms still show up, such as a proxy whose two copy
halves each close both connections, so read the groups by site. The
counts are in the sweep summary and `-dst.json`. It reports only, until
the numbers say which kinds are precise enough to fail on.

## Your own resources: fakes and devices

The World's own handles (files, connections, listeners) are tracked for free, in a fake or a device as anywhere else. A resource your own code hands out (a blob reader, a transaction, a lease, a session) is tracked only if it calls `dst.Opened`.

A fake is reached through a `dst.Call`, so the kit never sees the value
it returns. The fake says when it hands a resource out and when it is
closed. This is test code, never production code:

<<< @/snippets/leaks/leaks.go#fake-resource

`dst.Opened(w, kind, name, v)` registers `v`, the pointer the program
ends up holding, under a kind of your choosing and the name the caller
asked for. Its `Tracker` takes `Use` and `Close`. From there it is a
handle like a file: the same registry, report, `LeaksAtExit`, crash drop
and use-after-close, so the report reads the same.

- **The owner is the receiver.** Inside a `dst.Call`, the resource
  belongs to the caller: its host, incarnation and task, and its stack
  for the open site, even when the fake runs behind a service host, on
  the service's machine. The service host's own work is the service's.
- **It counts when it arrives.** A resource opened in a call whose result
  the caller never got (`FailAfter`, a stop at a `dst.Step`, a caller
  that gave up or died) is not registered. A value returned with an
  error counts as delivered: by Go convention it is usually nil, and if
  it isn't, closing it is the caller's job.
- **The open site is the program's line,** the first frame outside the
  kit, the fake's package and test files. If the program and the fake
  share a package (an internal test), it is the first frame outside test
  files; if every frame is a test file's, the fake's, never empty.
- **Run `Opened` in the operation,** or in a goroutine it starts with
  `w.Go`: that goroutine hands out what the operation hands out. A
  long-lived server goroutine of the fake that answers requests over a
  channel has no call to belong to, so what it registers belongs to its
  own machine and is registered at once. This is a limit. So is a
  goroutine the operation started, once the call has returned: a server
  loop a fake starts lazily in its first call serves later calls as its
  own.
- **The value must not be tiny.** With tracking on, `Opened` fails the
  run with a misuse error when the value is zero-size, or has no pointers
  and is under 16 bytes: Go allocates such values together with others,
  so one dropped would never read as unreachable. Keep the `Tracker` in
  the resource (it holds a pointer), or use a larger type.
- **It costs nothing when off.** With no detector on, and in the real
  World, `Opened` returns a `Tracker` that does nothing and allocates
  nothing, so a resource can always hold one. A fake that doesn't call it
  is [not tracked](/limits#leak-detection-and-what-its-tracking-costs).

A device the program calls directly, with no `dst.Call`, registers the
same way, through any World of the run, including the one its
`sim.Env` gave it (`env.World()`). Its owner is the calling process. Where
no program task runs, such as a timer callback, the owner is the device's
own machine, reported under its host.

## When a report surprises you

A handle is unreachable from its last use, not from the end of its
scope. A process that opens a file, uses it and then waits an hour has a
leak during the hour:

<<< @/snippets/leaks/leaks.go#liveness

To keep it open, hold it in a field or use it after the wait. `_ = f`
does not help, because the compiler drops it.

A handle closed through `dst.As` is also reported. Unwrapping to the
inner handle and closing it bypasses the record, so close the handle the
World gave you.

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
