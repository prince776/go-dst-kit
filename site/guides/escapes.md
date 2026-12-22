# Escapes

Code that waits outside the World **escapes** into real time. No seed
controls real time, so a failing seed with an escape may not replay.
Read this page when a seed doesn't replay, when a run warns of a
real-time wait, or when you audit a migration.

The example `examples/mistakes/escapes` is a database client with three
escapes that come from real libraries, each next to its fix.

## Hard failures

These fail the run, and the report includes the stack:

- **A goroutine started outside the World waits on a simulated
  context.** `database/sql` and `pgx` do this in their cancel watchers.
  The example's version looks like this:

  <<< @/../examples/mistakes/escapes/escapes.go#watcher

  Its `Done` call (or `Err`, or `Deadline`) would wake at a real moment.
  Use `dst.AfterDone(ctx, conn.Close)` instead.
- **A dead process's handle is used,** for example from a package
  variable across a restart, or by another process through shared Go
  memory. A killed process's own deferred `Close` at the end of the run
  is fine.
- **A World operation comes from a goroutine the World didn't start.**
  `net/http`'s server does this for each connection: serve with
  `dsthttp.Serve(w, srv, ln)`. `crypto/tls` does it only when a
  handshake's context ends mid-handshake (see [TLS](#tls)).
- **A select has a case on a native Go channel,** one wrapped in
  `dst.RecvOnly`. The simulation can't wait on it, so the case could
  never run. Make the channel with `dst.MakeChan(w, n)`, or fake the
  library that hands it out.
- **A goroutine is blocked outside the World, or computing, for 10s of
  wall time** (50s under `-race`). This is the watchdog, described
  below.

## Warnings: blocked or busy

Only one goroutine runs at a time in a simulation. A goroutine that
keeps the simulation for `StallWarn` (250ms of wall time) without
reaching a World operation is reported in one of two ways:

- **Blocked outside the World,** for example in `time.Sleep`, in a
  select or receive on a real timer or channel, on a `sync.Mutex` or
  `sync.WaitGroup`, or in I/O. This is an escape, and the warning names
  the frame of your code it waits from:

  ```
  warning, in 3 seeds (first 1): client was blocked outside the World for 300ms
  of wall time, in select at golang.org/x/time/rate.(*Limiter).wait (rate.go:280)
  ```

- **Busy:** running or runnable in two samples taken `BusyAfter` (2s)
  apart. This is a slow step, not an escape.

Warnings don't fail the run. They are in `Report.Stalls`, and each
place is logged once. `-dst.strict` (`Options.StrictEscapes`) makes the
blocked ones fail the run, but not the busy ones, which depend on the
machine's speed. On a slow machine, such as a shared CI runner, raise
`StallWarn` and `BusyAfter`.

The **watchdog** fails the run when one goroutine keeps the simulation
for 10s of wall time (50s under `-race`). That happens when the
goroutine is blocked outside the World, or computing while the process
used at least half that time in CPU (or for six times that, whatever the
CPU). A goroutine that is merely starved on a loaded machine isn't
failed as looping. The failure says how much CPU the process used. When
the goroutine was in go-dst-kit's own code, it says so and asks you to
report it as a bug.

The example's other two escapes show up as blocked warnings:
`x/time/rate`'s `Wait`, and the `time.Sleep` in a retryer like the AWS
SDK's. Fix them with `integration/x/rate` (x/time's limiter on the
World's clock) and with `w.Sleep`.

## What the run doesn't see

- **A short real wait.** A 10ms `time.Sleep` ends before the watcher
  looks (after 250ms, plus up to a fifth more), yet it still breaks
  determinism. `dstlint` catches it.
- **A Done channel captured before the goroutine started,** as in
  `done := ctx.Done(); go func() { <-done }()`. `dstlint` reports it.
- **A goroutine with its own profiler labels** (`pprof.Do`). It hides
  from the watcher.

## Remedies dstlint points to

[Compatibility](/reference/compatibility#fidelity-how-close-the-simulation-is-to-the-real-thing)
lists what a simulation doesn't model, such as package-level
variables, the process id and environment, exit, signals and cgo.
dstlint reports each of them in simulated code. These are the fixes
that need more than a substitution:

- **`iter.Pull`** runs the sequence on a coroutine the World didn't
  start, so a World operation in it fails the run. Range over the
  sequence instead.
- **A finalizer that asserts an object was closed** (and exits if not)
  misfires in a simulation, where a crash leaves a machine's objects
  open. Don't register it for objects made in a simulated World (check
  `dst.Simulated(w)` at construction). Find leaks with the runner
  instead: goroutines left at the end of a run, or an `h.Final` that
  counts what is still open.
- **A pooled value that is itself tied to a World,** such as a
  `*dst.Timer` in a `dst.Pool`. The pool's `New` can't know the
  caller's World. Branch where the World is known: if
  `dst.Simulated(w)`, make a fresh one in `w`, and otherwise take one
  from the pool. The real World then keeps its pooling exactly.
- **An exported API that returns a channel,** such as `CloseChan()
  <-chan struct{}`. dstmigrate changes its result to `dst.Chan[T]`,
  which breaks callers. Keep the signature with `c.Raw()`, which returns
  the native channel behind a real World's `dst.Chan` (it panics on a
  simulated one), and give simulated callers the `dst.Chan` through
  another method.
- **A receive-only channel that a library hands you** is used through
  `dst.RecvOnly(ch)`, with the real World only, because a simulated
  World can't wait on it: a select on it fails the run. Fake the library
  in a simulation.

### A library that uses crypto/rand {#crypto-rand}

A library may draw from `crypto/rand.Reader` on its own, for example
etcd's raft for its election timeouts. The determinism check then
reports the first seeds as nondeterministic. Don't turn the check off:
a failing seed wouldn't replay. `rand.Reader` is a variable, so give the
test binary one that follows the seed inside a simulation, in a
`_test.go` file:

<<< @/snippets/escapes/escapes_test.go#cryptorand

This covers a library's timeouts and identifiers. It doesn't make
signing or key generation replay: the crypto packages read a byte more or
less at random on purpose. A process that both signs and draws its
timeouts from `rand.Reader` can still differ between runs.

`math/rand`'s top-level functions have no such variable. A library that
calls them needs an option for its source, or a fake.

### TLS {#tls}

`crypto/tls` works over the simulated network: pass `Time: w.Now` in the
`tls.Config`, and load fixed certificates from `testdata`. The one escape
is `HandshakeContext` with a context that ends during the handshake,
because the standard library closes the connection from a goroutine of
its own. Watch the context from the World instead:

<<< @/snippets/escapes/escapes_test.go#handshake

`(*tls.Conn).Close` sets a write deadline from the real clock, which
simulated time is past, so it closes the connection but returns a timeout
error, and the peer sees no close alert.

## dstlint

```
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstlint@latest ./...
```

dstlint checks **simulated code**: a package in which one of the
non-test files imports `dst`, or one of the files has a
`//dst:simulated` comment. `dstmigrate` writes that comment into each
package it rewrites.

A `_test.go` file is checked only when it imports a go-dst-kit package.
It is not checked when it builds the real World (imports `realworld`)
without importing `dsttest`. Such a file holds the package's ordinary
tests on the real World, as `dstmigrate -tests -test-world
'realworld.Default()'` writes them, and nothing simulated runs them. A
helper that simulations call belongs in a test file that doesn't import
`realworld`, where it is checked.

There are two ways to opt out, and each is a decision written down in
the code:

- `//dst:real` in any file of a package takes the whole package out.
  Use it for a package that imports `dst` only to set up the real World.
- `//dst:ok rule: why` excuses one line from that rule, and `//dst:ok
  why` excuses it from every rule. A reason that starts with a word and
  a colon (`Note: ...`) reads as a rule name, and dstlint reports the
  unknown rule. Write `//dst:ok: Note: ...` to excuse every rule with
  such a reason.

`-scope` prints each package's verdict and the reason. When none of the
packages it was given is in scope, dstlint says it checked nothing.

dstlint reports raw goroutines, channels, selects, the clock, sync
primitives, `sync/atomic` (rule `atomic`, because dst's typed atomics
are explored), context timers, global randomness, and the entry points
of os, net, net/http and gRPC, each with its World replacement
([Substitutions](/reference/substitutions) is the same table). It also
reports:

- A `dst.Step` whose error is thrown away (rule `step-result`).
- A `realworld.Default` or `realworld.New` outside `main` of package
  `main` (rule `real-world`). Falling back to the real World runs the
  code outside the simulation. Use `dst.Or(w)`, or leave the World nil.

Two rules target the escapes on this page:

- A `go` statement whose function captures a context or a Done channel,
  or is passed a context (rule `context-watcher`). The fix is `dst.AfterDone`, and `//dst:ok`
  can't excuse it.
- `x/time/rate`'s methods that read the real clock (`Wait`, `WaitN`,
  `Allow`, `Reserve`, `Reservation.Delay`; rule `real-clock`). The fix is
  `integration/x/rate`, or the forms that take `w.Now()`.

On `examples/mistakes/escapes`, dstlint reports all three escapes.
