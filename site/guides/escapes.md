# Escapes

You need this when a seed doesn't replay, a run warns of a real-time
wait, or you're auditing a migration. Code that waits outside the World
**escapes** into real time, which no seed controls, so its failing seed
may not replay.

`examples/mistakes/escapes` is a database client with three escapes from real
libraries, each beside its fix.

## Hard failures

These fail the run, with the stack:

- **A goroutine started outside the World waits on a simulated
  context,** like `database/sql`'s and `pgx`'s cancel watchers:

  <<< @/../examples/mistakes/escapes/escapes.go#watcher

  Its `Done` (or `Err`, `Deadline`) call would wake at a real moment.
  Use `dst.AfterDone(ctx, conn.Close)`.
- **A dead process's handle is used** (from a package variable across a
  restart, or by another process via Go memory). A killed process's own
  deferred `Close` at the run's end is fine.
- **A World operation from a goroutine the World didn't start**, and a
  goroutine blocked outside the World, or computing on the CPU, for 10s
  of wall time (the watchdog; 50s under `-race`).

## Warnings: blocked or busy

A goroutine holding the simulation for `StallWarn` (250ms of wall time)
without a World operation is reported as:

- **Blocked outside the World** (in `time.Sleep`, a select or receive on
  a real timer or channel, a raw lock or WaitGroup, I/O): an escape,
  named with your frame it waits from:

  ```
  warning, in 3 seeds (first 1): client was blocked outside the World for 300ms
  of wall time, in select at golang.org/x/time/rate.(*Limiter).wait (rate.go:280)
  ```

- **Busy**: running or runnable in two samples, for `BusyAfter` (2s). A
  slow step, not an escape.

Warnings don't fail the run (`Report.Stalls`, logged once per site).
`-dst.strict` (`Options.StrictEscapes`) fails on blocked ones only, since
busy depends on machine speed. On slow CI, raise `StallWarn` and
`BusyAfter`.

The **watchdog** fails the run when one goroutine holds the simulation
for 10s of wall time (50s under `-race`): blocked outside the World, or
computing while the process used at least half that in CPU (or for six
times that, whatever the CPU). A goroutine merely starved on a loaded
machine isn't failed as looping. The failure says how much CPU the
process used, and, when the goroutine was in go-dst-kit's own code, says
so and asks for a report.

The example's other two escapes are blocked warnings: `x/time/rate`'s
`Wait` and an AWS SDK-style retryer's `time.Sleep`. Fix them with
`integration/x/rate` (x/time's limiter on the World's clock) and `w.Sleep`.

## What the run doesn't see

- **A short real wait.** A 10ms `time.Sleep` ends before the watcher
  looks (250ms, plus up to a fifth), yet breaks determinism. `dstlint`
  catches it.
- **A Done channel captured before the goroutine started**
  (`done := ctx.Done(); go func() { <-done }()`). `dstlint` reports it.
- **A goroutine with its own profiler labels** (`pprof.Do`) hides from
  the watcher.

## Remedies dstlint points to

[Compatibility](/reference/compatibility#fidelity-how-close-the-simulation-is-to-the-real-thing)
lists what a simulation doesn't model (package-level variables, the
pid and environment, exit, signals, cgo); dstlint reports each in
simulated code. The fixes that need more than a substitution:

- **`iter.Pull`** runs the sequence on a coroutine the World didn't
  start, so a World operation in it fails the run. Range over the
  sequence instead.
- **A finalizer that asserts an object was closed** (and exits if not)
  misfires in a simulation, where a crash abandons a machine's objects
  open. Don't register it for objects made in a simulated World
  (`dst.Simulated(w)` at construction), and find leaks with the runner
  instead: goroutines left at a run's end, or an `h.Final` that counts
  what is still open.
- **A pooled value that is itself World-bound** (a `*dst.Timer` in a
  `dst.Pool`): `New` can't know the caller's World. Branch where the
  World is known: `if dst.Simulated(w)`, make one in `w`; otherwise take
  one from the pool, which keeps the real World's pooling exactly.
- **An exported API that returns a channel** (`CloseChan() <-chan
  struct{}`): dstmigrate changes its result to `dst.Chan[T]`, which
  breaks callers. Keep the signature with `c.Raw()`, the native channel
  behind a real World's `dst.Chan` (it panics on a simulated one), and
  give simulated callers the `dst.Chan` through another method.
- **A receive-only channel a library hands you** is used through
  `dst.RecvOnly(ch)`, in the real World only: a simulated World can't
  wait on it. Fake the library in a simulation.

## dstlint

```
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstlint@latest ./...
```

It checks **simulated code**: a package one of whose non-test files
imports `dst`, or any of whose files has a `//dst:simulated` comment
(`dstmigrate` writes one into each package it rewrites). A `_test.go`
file is checked only when it imports a go-dst-kit package, and not when
it builds the real World (imports `realworld`) without importing
`dsttest`: that is the package's ordinary tests on the real World, as
`dstmigrate -tests -test-world 'realworld.Default()'` writes them, and
nothing simulated runs them. A helper that simulations call belongs in a
test file that doesn't import `realworld`, where it is checked. Two
opt-outs, each a written-down decision:

- `//dst:real` in any file of a package takes the whole package out, for
  one that imports `dst` only to wire up the real World;
- `//dst:ok rule: why` excuses one line of that rule, `//dst:ok why` of
  every rule. A reason that starts with a word and a colon (`Note: ...`)
  reads as rules, and dstlint reports the unknown one; write
  `//dst:ok: Note: ...` to excuse every rule with it.

`-scope` prints each package's verdict and why. When none of the
packages it was given is in scope, dstlint says it checked nothing.

It reports raw goroutines, channels, selects, the clock, sync
primitives, `sync/atomic` (`[atomic]`: dst's typed atomics are
explored), context timers, global randomness and os, net, net/http and
gRPC entry points, with their World replacements
([Substitutions](/reference/substitutions) is the same table), and a
`dst.Step` whose error is thrown away (`[step-result]`), and
`realworld.Default` or `realworld.New` outside `main` of package `main`
(`[real-world]`: a fallback to the real World runs the code outside the
simulation; use `dst.Or(w)`, or leave the World nil). Two rules
target these escapes:

- a `go` statement whose function captures a context or Done channel,
  or is passed a context, with `dst.AfterDone` as the fix; `//dst:ok`
  can't excuse it;
- `x/time/rate`'s real-clock methods (`Wait`, `WaitN`, `Allow`,
  `Reserve`, `Reservation.Delay`), pointing to `integration/x/rate` or the
  forms taking `w.Now()`.

On `examples/mistakes/escapes` it reports all three plants.
