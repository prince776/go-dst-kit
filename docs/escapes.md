# Escapes

A simulation is deterministic because everything that waits waits in the
World: its goroutines, timers, channels, locks, files and network. Code
that waits anywhere else **escapes**: it waits in real time, which no
seed controls, and a failing seed may not replay. The kit catches
escapes three ways: statically (`dstlint`), at run time as failures, and
at run time as warnings.

The example is `examples/escapes`: a database client with three escapes
an audit of real libraries found, each planted beside the World's way of
doing the same.

## Hard failures

These fail the run, with the stack:

- **A goroutine started outside the World waits on a simulated
  context.** A cancel watcher as `database/sql` and `pgx` start one:

  ```go
  go func() {
  	select {
  	case <-ctx.Done():
  		conn.Close()
  	case <-done:
  	}
  }()
  ```

  Its `Done` (or `Err`, `Deadline`) call on a simulated context fails the
  run: it would wake at a real moment, beside the simulation's
  goroutines. Use `dst.AfterDone(ctx, conn.Close)`.
- **A dead process's handle is used.** A file, socket or listener dies
  with its process, as the kernel closes them. Using one afterwards (kept
  in a package variable across a restart, or shared with another process
  through Go memory) fails the run: the real program couldn't. A killed
  process's own deferred `Close`, at the end of the run, doesn't.
- **A World operation from a goroutine the World didn't start**, and a
  goroutine blocked outside the World, or computing on the CPU, for 10s
  of wall time (the watchdog; 50s under `-race`), as before.

## Warnings: blocked or busy

A goroutine that holds the simulation for `StallWarn` (250ms of wall
time) without a World operation is looked at. The report says which of
two it is:

- **Blocked outside the World**: in `time.Sleep`, a select or receive on
  a real timer or channel, a raw lock or WaitGroup, I/O. This is an
  escape. The warning names what it waits in and the frame of yours it
  waits from:

  ```
  warning, in 3 seeds (first 1): client was blocked outside the World for 300ms
  of wall time, in select at golang.org/x/time/rate.(*Limiter).wait (rate.go:280)
  ```

- **Busy**: running or runnable in two samples, for `BusyAfter` (2s). A
  slow step, not an escape.

The run passes with warnings (`Report.Stalls`, logged once per site).
`-dst.strict` (`Options.StrictEscapes`) fails a run at a blocked
warning, never at a busy one: busy depends on the machine's speed, and
failing on it would make CI flaky. Raise `StallWarn` and `BusyAfter` on a
slow CI machine.

The example's other two escapes are warnings of this kind:
`x/time/rate`'s `Wait` sleeps on a real timer (blocked in select), and
an AWS SDK-style retryer sleeps between attempts with `time.Sleep`
(blocked in `time.Sleep`). The fixes: a limiter on World time
(`contrib/rate`, which is x/time's limiter on the World's clock) and
`w.Sleep`.

## What the run doesn't see

- **A short real wait.** A 10ms `time.Sleep` returns before the watcher
  looks (250ms, seen within a fifth of that more). It still breaks
  determinism. `dstlint` is the net for those.
- **A goroutine reading a Done channel captured before it started**
  (`done := ctx.Done(); go func() { <-done }()`). It never calls `Done`
  itself. `dstlint` reports it.
- **A goroutine that sets its own profiler labels** (`pprof.Do`) hides
  itself from the watcher: no warning.
- **`context.AfterFunc` on a World context**, and a std
  `context.WithTimeout` or `WithDeadline` child of one. The context
  package runs an AfterFunc's function on a goroutine of its own when the
  context ends, beside the simulation, and a std timeout child ends on a
  real timer, at a real moment. Neither fails the run unless the
  function, or code polling `ctx.Err()`, then makes a World operation.
  Use `dst.AfterDone` and `dst.WithTimeout`; dstlint reports both in a
  `//dst:simulated` package, but not in libraries.
- **A data race between simulated goroutines.** `-race` can't see one:
  the hand-off orders every step before the next. Run the code's
  ordinary real-World tests under `-race`.

## dstlint

```
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstlint@latest ./...
```

It checks **simulated code**: a package one of whose non-test files
imports `dst`, or any of whose files has a `//dst:simulated` comment
(`dstmigrate` writes one into each package it rewrites). A `_test.go`
file is checked only when it imports a go-dst-kit package: a package's
ordinary tests run in the real World. Two opt-outs, each a written-down
decision:

- `//dst:real` in any file of a package takes the whole package out, for
  one that imports `dst` only to wire up the real World;
- `//dst:ok rule: why` excuses one line of that rule, `//dst:ok why` of
  every rule. A reason that starts with a word and a colon (`Note: ...`)
  reads as rules, and dstlint reports the unknown one; write
  `//dst:ok: Note: ...` to excuse every rule with it.

`-scope` prints each package's verdict and why. When none of the
packages it was given is in scope, dstlint says it checked nothing.

It reports raw goroutines, channels, selects, the clock, sync
primitives, context timers, global randomness and the os, os/exec, net
(including name resolution), net/http (servers, clients, transports,
httptest) and gRPC entry points, each with its World replacement and its
rule's name in brackets (`[escape]`, `[dst-current]`, `[context-watcher]`,
`[real-clock]`, `[global-primitive]`, `[pooled-world-value]`,
`[now-sub]`, `[unset-world]`, `[global-mutable]`, `[atomic]`: sync/atomic,
where dst's typed atomics would be explored, and `[step-result]`:
`dst.Step`'s error thrown away). It also reports what
the Go runtime gives each real process and a simulation's one test
process can't (migrating.md §3): `[exit]` (`os.Exit`, `log.Fatal`, a
logger's Fatal; `log.Panic`), `[iter-pull]`, `[cgo]`, `[gc-timing]`
(finalizers, cleanups, `weak`), `[process-state]` (pid, hostname,
environment, and registries written outside `init`), `[map-order]` (a
map range that makes World operations, `sync.Map.Range`, reflect's map
iteration) and `[hidden-order]` (`maphash.MakeSeed`,
`runtime.NumGoroutine`, ordering by address). In every package's
`_test.go` files, `[setup-state]` reports a setup given to
`dsttest.Run`, `Sweep` or `Explore` that writes a variable declared
outside it which the test reads after the run (directly, or through a
pointer it hands a helper of the package that writes through it):
seeds run in worker processes, so the write stays there and an
assertion on it after the sweep passes on the value it started with.
Report per-run observations with `h.Note`, or use `h.Count` or a check
inside the run. `[run-order]` reports a run made only on some paths
(inside a range over a map, or an if, switch or loop whose condition
reads an earlier run's result), and a `t.Fatal`, `Skip` or `return` on
an earlier run's result before a later run: a worker finds its Runner
by the test's full name and the order of its runs, and sees the earlier
runs' reports empty. Excuse a line with
`//dst:ok why` (every rule on it) or `//dst:ok now-sub: why` (only the
rules named), at the end of the line or alone on the line above;
`-disable=now-sub,unset-world` turns rules off. Two rules concern the
escapes above:

- a `go` statement whose function captures a context or a Done channel,
  or is passed a context, is reported with `dst.AfterDone` as the fix,
  and `//dst:ok` can't excuse it;
- `x/time/rate`'s methods that read the real clock (`Wait`, `WaitN`,
  `Allow`, `Reserve`, `Tokens`, `SetLimit`, `SetBurst`,
  `Reservation.Delay` and `Cancel`) are reported, pointing to
  `contrib/rate` or the forms taking `w.Now()`.

On `examples/escapes` it reports the cancel watcher, the `rate.Wait` and
the `time.Sleep`: the three plants.
