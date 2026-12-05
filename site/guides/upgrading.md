# Upgrading from v0.2.x

v0.3.0 renames and moves much of v0.2.x's API. The changelog's tables
([Package `dst`](/reference/changelog#package-dst),
[Package `dsttest`](/reference/changelog#package-dsttest),
[Renamed and removed in v0.3.0](/reference/changelog#renamed-and-removed-in-v0-3-0))
list every name with what replaces it, and they are the guide. Most rows
are mechanical renames. This page gives the order to work in and the changes that need
you. It applies as well to code written against a main between v0.2.0
and v0.3.0.

## The order

1. **Start green and committed.** Run the tests on the old kit and note
   which pass and which seeds fail already. The rewrite is then one diff
   to review, and a failure afterwards is either the upgrade's or one
   you knew about.

2. **Require the new kit.**

   ```sh
   go get github.com/prince776/go-dst-kit@v0.3.0
   ```

   Two modules moved. If you used `.../dstgrpc`, require
   `go get github.com/prince776/go-dst-kit/integration/dstgrpc`; if you
   used `.../contrib`, require
   `go get github.com/prince776/go-dst-kit/integration/x`.

3. **Rename.** Work through [The renames](#the-renames) below. Start
   with the import paths, where each moved package's changelog row has
   a `sed`, then let the compiler find the rest (build with
   `go vet -tags dstbugs ./...` too, so files behind build tags are
   covered). Run `go mod tidy`, and review `git diff`.

4. **Fix the rest**, from [What needs you](#what-needs-you) below.

5. **Update dstlint and dstmigrate.** They now need Go 1.26
   (`go install github.com/prince776/go-dst-kit/dstlint/cmd/dstlint@latest`,
   the same for `dstmigrate`). Then run `dstlint ./...` again: the new
   `atomic` and `step-result` rules, and `unset-world`'s stricter count,
   can report code that linted clean before.

6. **Update what isn't Go.** Scripts and CI jobs:
   - `-dst.explore.by` is now `-dst.exploreby`;
   - `-dst.xprocess` is gone, because every seed already runs in another process;
   - `dst open` is now `dst timeline`;
   - `dst diff -context N` is now `-around N`;
   - `dst` exits 2 for a usage error.

   A reader of `-dst.json` must read schema 2: `trace` is now
   `fingerprint`. `dst` refuses a v0.2 bundle: rerun the seed to write a
   new one. Corpus entries still read, and `-dst.save` rewrites a
   drifted one in the new form.

7. **Run the tests**, with enough seeds: see
   [When the tests run](#when-the-tests-run).

## The renames

The mechanical rows of the three tables, grouped. Move the import paths
first: until then nothing else type-checks.

- **Import paths:**
  - `faults` → `fault/faults`
  - `dstbugs` → `dst/dstbugs`
  - `check` → `dsttest/check`
  - `dsthttp` → `integration/dsthttp`
  - `dstgrpc` → `integration/dstgrpc`
  - `contrib/...` → `integration/x/...`
  - `experimental/shrink` → `dsttest/shrink`

  The package names are unchanged, so only the import lines change.
- **`dst`:**
  - `dst.Call(ctx, w, ...)` → `dst.Call(w, ctx, ...)`: the World first.
  - `w.Buggify`, `w.Logf`, `w.Simulated()` → `dst.Buggify(w, ...)`,
    `dst.Logf(w, ...)`, `dst.Simulated(w)`. This covers
    `dst.Current().Simulated()`.
  - `dst.Locker` → `dst.FileLocker`.
  - `dst.Get[T]` → `dst.OnlyDevice[T]`.
  - `dst.Exit(w, code)` → `w.Exit(code)`.
- **`dsttest` names:**
  - `Machine` → `Host`, and `MachineOption`, `Harness.Machine` and
    `Machines` to match.
  - `Swarm` → `Settings`.
  - `AllFaults` → `DefaultFaults()`.
  - `NeverCrash` → `NeverCrash()`.
  - `WithDisk` → `RootDisk`.
  - `WithMount(dir, mk)` → `Mount(dir, Disk(mk))`.
  - `Escape` and `Report.Escapes` → `Stall` and `Stalls`.
- **Harness queries:**
  - `h.On` → `h.FaultOn`.
  - `h.Summary` → `h.FaultSummary`.
  - `h.Rate(n)` → `h.FaultSettings(n).Rate`.
  - `FaultState.Settings` → `Summary`.
  - `h.Expect(a, b)` → `h.Sometimes(a)` and `h.Sometimes(b)`.
- **Host power words:**
  - `Host.Crash` and `Restart` → `PowerOff` and `PowerOn`.
  - `fault.Host.Freeze` and `Thaw` → `Pause` and `Resume`.
  - The marker `"host crashed"` → `"host powered off"`.
- **Exploration options:** `Options.Explore` (a count) and the
  `ExploreX` fields → the `Explore` struct.
  - `Explore: 50` → `Explore: dsttest.ExploreOptions{Runs: 50}`.
  - `o.ExploreStrike` → `o.Explore.Strike`.
  - `ExploreBy: "markers,states"` → `By: []string{"markers", "states"}`.
    An `ExploreBy` that isn't a literal: `strings.Split(s, ",")`.
  - Delete `StrictIdentity`.
- **`t` first:** `dsttest.Sweep`, `dsttest.Explore` and `shrink.Run`
  now take the test's `*testing.T` (or `B`, `F`, `testing.TB`) as their
  first argument.
- **Others:**
  - `faults.Disk()` → `faults.PowerLossEffects()`.
  - `faults.Network`, `faults.Gray` and the other families → calls.
  - `fault.Span` → `fault.Uniform`.
  - `simdisk.FS` → `simdisk.Disk`.
  - `sim.Env.Now()` → `Elapsed()`.
  - `simnet.ErrTimeout` → `os.ErrDeadlineExceeded`.
  - In `//dst:ok` comments, give the renamed rules their new names.
  - `//dst:ok Note: why` → `//dst:ok: Note: why`. It used to excuse
    every rule; left as it was, it would now read as a rule named
    `Note`.

Rename only the kit's names, where the old one no longer compiles: a
`Crash` or `Restart` method of your own stays, and so does
`fault.Process`'s `Restart`. A blind text replace of `.Crash()` or
`.Restart()` gets these wrong.

## What needs you

These have no one-for-one replacement.

- **`h.Sometimes(name)` where the behaviour happened** still compiles,
  but `Sometimes` now declares a requirement, in setup, and returns the
  marker to call where it happens. Called during the run, it panics,
  naming the behaviour. Move it to setup and call its marker in its
  place: `retried := h.Sometimes("retried")` in setup, `retried()` where
  `h.Sometimes("retried")` was. A behaviour that need not happen in every
  sweep is counted with `h.Mark(name)`, which may be called anywhere.
- **`Result.Via` and `Result.FirstStates`** are unexported now, along
  with `Checkpoints`, `Expect`, `Forked`, `ForkSteps`, `FirstMarks`,
  `FirstPairs` and `FirstProgress`; they belong to exploration and the
  determinism check. A measurement that printed or counted them has to
  drop that part: nothing replaces them.
- **`Options.Faults`** was a `dsttest.Faults` struct and is now a
  `fault.Mix`.
  - Its fields (`Crash`, `Partition`, `Disk`, `Network`, ...) become
    the fault names they stood for:
    `fault.Enable("host.power-loss", "link.cut", ...)`.
  - The families are `faults.PowerLossEffects()`, `faults.Network()` and
    `faults.Gray()`.
  - An unset Mix means no faults.
- **`dst.Inject`** returns a `dst.Decision` (`None`, `Fail`,
  `FailAfter`); `dst.Fault` is gone.
- **`Harness.Cut`** is replaced by the timeline: `h.Timeline()`,
  `h.Link(from, to)` and `h.Quiet(...)`.
- **`dsttest.Shrink`** is now `shrink.Run(t, opts, setup, path, budget)`
  in `dsttest/shrink`.
- **`Device(name, mk, MountAt(dir))`** becomes
  `dsttest.Mount(dir, dsttest.Disk(mk), dsttest.Named(name))`.
- **A device or network of your own** gets a `sim.Env` (the second table
  under "Package `dsttest`").
  - `device.Network`'s `Attach` returns a `device.HostNet`: move
    `HostDown`'s body to its `Crash()`.
  - `simnet.Partition` is now `Harness.Partition`.
  - `simdisk.Mux` is now `dsttest.Mount`.
  - `devicetest`'s `FSChecks`, `NetChecks` and `NetLifecycleChecks` are
    run by `devicetest.FS`, `Net`, `RealFS`, `RealNet` and
    `NetLifecycle`.
- **A wrapper of your own around `dst.Call`** that takes `(ctx, w)`:
  swap the arguments inside it, as well as at the direct calls.
- **`err == simnet.ErrTimeout`** becomes `err == os.ErrDeadlineExceeded`,
  which misses a wrapped error: use `errors.Is`.

## When the tests run

- **Schedules differ.** A seed replays only on the kit version that ran
  it ([Determinism and replay](/reference/compatibility#determinism-and-replay)),
  so a failing seed you noted fails at another seed now, or not at all
  within the sweep. A scripted test that pins a schedule to reach a
  situation may no longer reach it: check its markers, not just that it
  passes.
- **Seeds run in worker processes**, which rerun the test function up
  to the sweep they serve.
  - A setup function's writes to the test's variables aren't seen after
    the sweep: report them with `h.Note`.
  - A switch set with `os.Setenv` in one test stays set for every later
    test in the same `go test` run, and in every worker started after
    it. Use `t.Setenv`.
  - See [What a setup may depend on](/internals/execution).
- **`-dst.seeds`, `-dst.first` and `-dst.keepgoing` shape `Run` alone.**
  `Sweep`, `Explore` and `Plants` run the `Options` they were given, so
  `-dst.seeds=5` no longer shortens them.
- **A small `-dst.seeds` fails `h.Sometimes`.** A quick run to check the
  port reaches fewer markers. "no seed ever reached ..." with no failing
  seed is a reach failure, not a bug. For a marker that a fraction `p`
  of seeds reach, about `3/p` seeds reach it at least once 95% of the
  time.
