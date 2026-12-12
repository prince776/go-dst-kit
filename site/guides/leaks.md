# Leak detection

A file, a connection or a listener that a process opens and then loses
without closing it holds a file descriptor, a lock or a port for as long
as the process lives. The bug hides because the leak is on a path a normal
run never takes: an error return, a retry, a restart. `-dst.leaks` tracks
every handle a simulated process opens and fails the seed when one was
dropped while still open, so that nobody can ever close it. This page is
how to turn it on, what a finding looks like and how to read it, and
what a clean exit means to `-dst.leaksatexit`. What the detector can and
cannot see is in [Limits](/limits#leak-detection-and-what-its-tracking-costs);
how it works is in [the internals page](/internals/leaks).

It is experimental and off by default.

## Turning it on

The flag, for a sweep you run by hand:

```console
$ go test -dst.leaks ./...
```

or in the test itself, so CI and everyone else gets it:

<<< @/snippets/leaks/leaks.go#turn-on

Tracking only watches: the wrappers never wait, yield or draw a random
number, and with `-dst.useafterclose` alone the run is the same, step for
step. With `-dst.leaks` there is one exception: judging a process's end
runs two full garbage collections, which empty every `sync.Pool`. Code
whose path depends on the collector (a library's pooled buffers, weak
pointers, finalizers) can run differently with leak detection on than
off. `-dst.freshpools` starts every seed with empty pools, so the same
seed gives the same run every time with `-dst.leaks` on. Simulated code
should use `dst.Pool`, which is not affected.

## What counts as a leak

**A leak is a handle that became unreachable while it was still open.**
Nothing in the program can name it any more, so nothing can ever close
it. A handle that something still reaches, a variable, a struct field, a
goroutine's frame, is not a leak under `-dst.leaks`, closed or not.

What it tracks is whatever a simulated process opens through its World:
files (`Open`, `Create`, `OpenFile`, temp files, `DirFS` opens), advisory
file locks (`dst.LockFile`), connections, listeners and UDP sockets (`dst.NetPipe` and `dst.Pipe`
are not tracked),
whether the filesystem and network are the built-in ones or
[your own](/guides/devices).

The seed is judged at its end, and again at the end of every process
incarnation (an `Exit`, a termination, a kill, a crash, a power loss), so
a handle leaked in a process that later restarted is reported too.

## What a finding looks like

A seed with leaks fails with a `LeakError`, kind `leak`. This one is
from a process running the function below, whose error path forgets the
close:

<<< @/snippets/leaks/leaks.go#error-path

```text
leak: leaked handles (unreachable while open, so nothing can ever close them): 1 handles; first: file opened in example.com/store.appendEntry
unreachable while open (nobody can close them):
  file "wal.log", host db incarnation 0, opened at example.com/store.appendEntry (/src/store/store.go:14)
```

Each line is one finding: the kind (`file`, `lock`, `conn`, `listener`,
`packetconn`), **the name your program gave it** (the path, the address,
the lock's name; for an accepted connection, the listener's address and
the accept's number), the host and the process incarnation that opened
it, and the function and file:line that opened it. Equal findings are
one line with a count (`(x4)`), and the lines are sorted by site, never
by address or by the order things happened, so one seed always gives the
same text.

When the seed also failed on its own, the seed's own failure comes first
and the findings follow it. Its kind and its signature stay the seed's
own, and `errors.As` finds the `*LeakError` either way.

To fix one, close the handle on every path out of the function that
owns it: `defer f.Close()` right after the open succeeds is the usual
cure.

## The liveness gotcha

"Unreachable" is what the garbage collector says, and the compiler decides
how long a variable lives: **a handle is unreachable from its last use,
not from the end of its function.** A process that opens a file, uses it
and then waits for an hour has a leak during the hour, even though the
variable is still in scope:

<<< @/snippets/leaks/leaks.go#liveness

If the handle is meant to stay open (a long-lived connection held by a
goroutine), something must still hold it: a struct field the program
keeps, or a use after the wait. A test that wants to hold a handle across
a wait must really use it afterwards: `_ = f` is no use at all, and the
compiler drops it.

## Open at a clean exit

`-dst.leaksatexit` is stricter: it also fails a seed for handles a process
opened that were **still open when it exited cleanly**, reachable or not.
This catches "forgot to close in shutdown" while the handle is still
held by a global.

<<< @/snippets/leaks/leaks.go#at-exit

It implies `-dst.leaks`. A **clean exit** is `w.Exit(0)`, or a
termination (SIGTERM) whose process drained: every goroutine returned. Not
clean, and so not reported: `w.Exit` with another code, a kill, a crash,
a power loss, a termination that ran out of grace. A start function
returning is not an exit: a process ends by one of those, not by its
start function returning.

`w.Exit` runs no deferred functions, like `os.Exit`. So a handle behind a
pending `defer f.Close()` is open at `Exit(0)` and is reported: close
before exiting. Goroutines still running at a clean exit are not
reported yet.

## Use after close (reporting only)

`-dst.useafterclose` records, and never fails a seed:

<<< @/snippets/leaks/leaks.go#use-after-close

- a call that **starts after another goroutine closed** the handle (a
  lifecycle race), with the closing site and the using site;
- a **double `Close`** from a different goroutine than the first;
- a use or a second `Close` **in the goroutine that closed it**, counted
  apart as "same goroutine": a plain bug rather than a race, or, for
  a second `Close`, the `defer f.Close()` plus an explicit `f.Close()`
  idiom that checks the error.

A shutdown idiom that is not blocked at the `Close` can still show up:
a proxy whose two copy halves each close both connections records a
double close from another goroutine every time. Expect some noise and
read the groups by site.

An operation already blocked in the handle when `Close` ran is never
reported: closing a listener to stop its `Accept`, or a reader loop that
ends when its connection is closed, is how programs shut down. The seed's
record carries the counts and the sites, the sweep's summary lists the
counts per kind and the first sites, and `-dst.json` carries the groups.
`Run`, `Sweep`, `Explore` and `Plants` all print and write them.
Because it is noisy by nature, it is reporting only until the numbers
say which kinds are precise enough to fail on.

## When it reports something unexpected

- **A handle is closed through `dst.As`.** Unwrapping to the inner handle
  and closing it directly bypasses the record, which still reports the
  handle open. Close the handle the World gave you.
- **A hand-written test holds a handle with `_ = f`.** See the liveness
  gotcha above: use the handle after the wait.
- **The registry's cap.** At 8192 handles open at once the registry stops
  taking new ones: they work as usual, but go untracked. The seed's record
  and the sweep's summary say so, and the cap alone fails no seed.

## What it costs

A seed the watchdog aborted is not judged: its last goroutine may still
be running.

On an example with a process terminated and restarted every few hundred
milliseconds, `-dst.leaks` took about 3 ms more per seed (7.5 ms to
10.5 ms), nearly all of it the two garbage collections at the end of
the run and of each incarnation. `-dst.useafterclose` was within noise of
off on that example (about 5%) and on a larger system's whole test suite. The cost of `-dst.leaks` grows with the live
heap and with the number of incarnation ends that have handles open.
Without `-dst.leaks` a seed's fingerprint and step count are the same
with the options on or off; with it they are too, unless the code
depends on pool contents or the collector (see "Turning it on").
