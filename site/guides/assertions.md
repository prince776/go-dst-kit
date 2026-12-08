# Assertions and your test helpers

Your existing test helpers and assertion libraries work inside a
simulation. Code that takes a `testing.TB` (testify's `assert` and
`require`, gotest.tools, quicktest, `t.Fatalf`, your own `mustOpen(t,
...)`) runs unchanged when you hand it `h.T(check)`: a `testing.TB` that
belongs to one seed.

<<< @/../examples/systems/ledger/ledger_test.go#harness

The helper is an ordinary one, typed `testing.TB`, so the same function
serves a plain unit test and the simulation:

<<< @/../examples/systems/ledger/ledger_test.go#helper

## The model

- **A `*T` is safe to share.** Make it once in setup and capture it in any
  number of `h.Go` goroutines, nested `w.Go` children, fakes and service
  code. Calling `h.T` again with the same name returns the same `*T`.
- **`Error` from any simulated goroutine fails the seed** under the T's
  check name: an `*InvariantError` named `"transfer"`, which
  [Plants](/guides/proving-checks) match like an `Always` or a `Final`.
  The failure's first line is the assertion's `file:line` and its message
  (for testify, its `Error:` field), and the seed's report ends with the
  last 20 lines its T values logged.
- **`FailNow`, `Fatal` and `require.*` end the simulated goroutine that
  called them**, whichever one it is. That differs from `testing.T`,
  whose `FailNow` is legal only on the test's own goroutine. Here it is
  safe because every simulated goroutine is the simulation's. In an
  `Always` check they end the check.
- **Use several names only to label failures by role**: `h.T("client")`,
  `h.T("ledger-invariant")`. One per check, not one per goroutine.
- **Production code never takes a TB.** Only test-side code does:
  workloads, fakes, checks.

The rest of `testing.TB`:

| Method | Inside a simulation |
|---|---|
| `Log`, `Logf`, `Output`, `Attr` | the run's event log (`-dst.v`, the bundle); a failing seed's report shows the last 20 lines |
| `Helper` | as testing's: the reported line is the helper's caller's |
| `Failed` | whether the seed has failed, by any check |
| `Skip`, `Skipf`, `SkipNow` | **fail the seed**: a seed can't be skipped, so a skip would count as a pass. Skip before `dsttest.Run` instead |
| `Cleanup` | runs after the seed's Final checks pass, last registered first, and may use the World. A seed that failed runs none: its goroutines stop where they are, as a killed process's do |
| `TempDir` | a new, empty directory on the **calling goroutine's host's** simulated disk, made durably, named the same in every run of the seed. From setup, which runs on no host, it fails the seed: call it in the host's start function or a workload |
| `ArtifactDir` (Go 1.26) | as `TempDir`, but one directory per check, the same at every call. It is simulated: an artifact to keep is written by the test after the run |
| `Context` | carries the calling goroutine's World; canceled before the cleanups |
| `Setenv`, `Chdir` | the calling process's environment and working directory, not the test process's |
| `Name` | `TestStore/seed=5` |

A host's start function runs again at every boot, so a `TempDir` made
there is new each time. A data directory that must outlive restarts is a
fixed path on the host's disk.

## Helpers typed `*testing.T`

`h.T` is a `testing.TB`, not a `*testing.T`. A helper declared `func
mustOpen(t *testing.T, ...)` won't take it. Change the parameter to
`testing.TB`: every `*testing.T` is one, so the real tests keep working.
The compiler points at each: `cannot use tr (variable of type
*dsttest.T) as *testing.T value in argument to mustOpen`. A helper
that calls `t.Run`, `t.Parallel` or `t.Deadline` can't be a `testing.TB`
one. Keep that part in the test function. testify's `suite.Suite`, which
needs a `*testing.T`, can't run inside a simulation.

## testify's `Eventually`, `Never` and `EventuallyWithT`

These can't be used inside a simulation. They poll the condition on a
goroutine of their own, waiting on real tickers. A condition that uses
the World there (reads its clock, takes a World lock, sends on a World
channel) fails the seed as misuse, since the World didn't start that
goroutine. One that doesn't waits in real time, which the seed can't
replay, and a long wait is reported as a goroutine blocked outside the
World. Wait in simulated time instead: a loop on `w.Sleep` with a
deadline from the World's clock, failing through the T (the ledger
example's):

<<< @/../examples/systems/ledger/ledger_test.go#eventually

## Never capture the test's own `t`

The `t` your test function receives isn't the seed's, and neither is any
other `*testing.T` of the test: a subtest's parent, or one a mock
controller (gomock's `NewController(t)`) was made with. Used from
simulated code, a failure on it fails the test without naming a seed,
and in a worker process (the default) it would never reach the test at
all. The kit turns most of these into a failure of the seed, but not
all of them, so use `h.T`:

- **`t.FailNow`, `t.Fatal`, `require.*` or a bare `runtime.Goexit`** on a
  simulated goroutine ends it with `runtime.Goexit`, which the scheduler
  always reports as a failure of the seed, naming the line and pointing
  at `h.T`. In an `Always` check it fails the seed too, and the run
  returns.
- **`t.Error`, `t.Errorf` or `t.Fail`** leave no trace in the run, so the
  runner watches the test's tree around each run. In a worker process,
  which runs this one test, any failure in the process counts (the
  sweep's `t`, its parent, a mock's); in this process (`-dst.inprocess`),
  a failure of the sweep's top-level test does. A run during which the
  tree went from passing to failed fails as a misuse, and a worker whose
  tree failed is replaced. The limits:
  - Nothing is seen once the test has already failed, for any reason.
  - In this process, a run is blamed only when it ran alone. With
    several runs at once (`Parallel` above 1) no seed is blamed: the
    test fails saying which runs were in flight, and to rerun with
    `-dst.parallel=1`.
  - In this process the test's `t` stays failed, so only the first such
    failure is seen.

`t.Log` on the test's `t` from simulated code is lost in a worker. Use
`h.T(...).Log`.
