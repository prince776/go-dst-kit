# Changelog

v0.3.0 will be the first public release. v0.1.0 and v0.2.x were
pre-release versions, retracted from v0.3.0 on; the changes below are
listed against v0.2.0 for code written against it.

## Unreleased (since v0.2.0)

This release is a redesign: hosts, processes and services in place of
machines, faults declared in package `fault` and enabled by name, every
seed in a worker process, and pluggable disks, networks and devices. Code written
against v0.2.0 needs the changes below; each removed or renamed name is
listed with what replaces it.

### Go releases

The core module needs Go 1.25. `dstlint` and `dstmigrate` (module
`.../dstlint`) now need Go 1.26, so they work on Go 1.27 (x/tools
v0.53). A run of either that loads nothing, or whose packages every one
fails to load because the tool's Go is older than the module's, exits
non-zero naming the cause and the fix (build the tool with the
project's toolchain): it used to exit 0 having changed nothing.

### Flags

| Flag | Change |
|---|---|
| `-dst.parallel=N` | now the number of **worker processes** running seeds (was: seeds run at once in the test's process) |
| `-dst.xprocess` | removed (it was added after v0.2.0): the determinism check's second run is always in another process. A script that passes it dies with `flag provided but not defined: -dst.xprocess` |

| `-dst.seeds`, `-dst.first`, `-dst.keepgoing` | now shape `dsttest.Run` alone. `Sweep`, `Explore` and `Plants` run the `Options` they were given, and say so once in `-v` output when one of these is set (was: every `Run` and `Sweep` in the package, so `go test ./... -dst.seeds=N` stretched planted-bug sweeps and measurements). A correctness sweep written with `Sweep` should be a `Run`, which returns the same `Report` |

`-dst.seed` and `-dst.v` are unchanged (they replay through `Run`; a
`Sweep` ignores them, as before). The new flags are in the site's flags
reference.

### Package `dst`

| Was | Now |
|---|---|
| `dst.Call(ctx, w, name, errs, op)` | `dst.Call(w, ctx, name, errs, op)`: the World first, as in every `dst` function |
| `dst.Inject` returns a `dst.Fault` | it returns a `dst.Decision` (`None`, `Fail`, `FailAfter`); `dst.Fault` is gone, clear of `fault.Fault` |
| `w.Buggify(name)` | `dst.Buggify(w, name)` |
| `w.Logf(format, ...)` | `dst.Logf(w, format, ...)` |
| `w.Simulated()` | `dst.Simulated(w)` |

A World's methods are now only what standard-library code does; the
kit's own helpers are `dst` functions.


New, for code handed a `context.Context` everywhere (most command-line
tools): `dst.WithWorld(ctx, w)` makes a context carry the World and
`dst.FromContext(ctx)` reads it back, falling back to the World the code
runs on when the context carries none (a simulation warns where,
pointing at the `context.Background()` or `TODO()` the context most
likely came from). A context the kit makes with a World (`WithCancel`,
`WithTimeout`, `WithDeadline` and their `Cause` variants,
`NotifyContext`, and through them dsthttp's and dstgrpc's request
contexts and `integration/x/errgroup.WithContext`) carries it in a
simulation, and a helper given an explicit World and a context carrying
another fails the run as misuse. `dstmigrate -world-ctx` migrates a
ctx-threaded package without touching signatures: each function with a
context parameter and no World in reach gets `w := dst.FromContext(ctx)`
at the top. dstlint's new `root-context` rule reports a fresh
`context.Background()`/`TODO()` where the context the code was given (or
a World) is in reach, and `from-context` reports a `dst.FromContext`
where a World is already in reach. The guides' migrating page has a
section, "Code that passes a context.Context everywhere".

### Package `dsttest`

| Was | Now |
|---|---|
| `dsttest.Machine`, `MachineOption` | `dsttest.Host`, `HostOption` |
| `Harness.Machine(name, start, ...)`, `Harness.Machines()` | `Harness.Host(name, start, ...)`, `Harness.Hosts()` |
| `Options.Faults` of type `dsttest.Faults` (`Crash`, `Partition`, `Disk`, `Network`, `Pause`, `Points`, `Services`) | a `fault.Mix`: `fault.Enable("host.power-loss", "link.cut", ...)`, with the families `faults.PowerLossEffects()`, `faults.Network()`, `faults.Gray()`. Leaving it unset means no faults |
| `dsttest.AllFaults` | `dsttest.DefaultFaults()`, a new Mix each call |
| `dsttest.NeverCrash` (a variable) | `dsttest.NeverCrash()` |
| `dsttest.Swarm`, `Harness.Swarm()`, `Result.Swarm` | `Settings` (`Harness.Settings()`, `Result.Settings`) for the scheduler, clocks and constant device behaviour; each fault's own draws in `Result.Faults` and `Harness.FaultSettings(name)` |
| `dsttest.Sweep(opts, setup)` | `dsttest.Sweep(t, opts, setup)`: seeds run in worker processes, which rerun the test |
| `Options.StrictIdentity` | removed: goroutine identity is checked on every World operation where it is cheap, always |

Between v0.2.0 and now, these were added and then replaced before any
release:

| Was | Now |
|---|---|
| `dsttest.WithDisk(mk)` | `dsttest.RootDisk(mk)` |
| `dsttest.WithMount(dir, mk)`, `Device(name, mk, MountAt(dir))`, `DeviceOption` | `dsttest.Mount(dir, dsttest.Disk(mk), dsttest.Named(name))` |
| `Harness.Cut(from, to)` | the timeline: `Harness.Timeline()`, `Harness.Link(from, to)`, `Harness.Quiet(...)` |
| `dsttest.Shrink`, `Shrunk` | package `dsttest/shrink` (experimental) |
| `dsttest.Explore(opts, setup)` | `dsttest.Explore(t, opts, setup)`, as `Sweep` |
| package `github.com/prince776/go-dst-kit/experimental/shrink`; `shrink.Run(opts, setup, path, budget)` | `github.com/prince776/go-dst-kit/dsttest/shrink`, the package name unchanged: `sed -i 's#go-dst-kit/experimental/shrink"#go-dst-kit/dsttest/shrink"#' $(grep -rl go-dst-kit/experimental/shrink --include=*.go .)`; `shrink.Run(t, opts, setup, path, budget)` |
| `dst.Exit(w, code)` | `w.Exit(code)` |
| `dst.Get[T](w)` | `dst.OnlyDevice[T](w)` |
| `faults.X` variables (`faults.HostPowerLoss`, `faults.Gray`, ...) | functions: `faults.HostPowerLoss()`, `faults.Gray()` |
| `fault.Span` | `fault.Uniform` |
| `device.Machine`, `NetEnv`, `Randomness`, `Timer`, `Waiter`, `Reporting`, `CrashKind` | `sim.Env`, which every device gets (its host's World, streams, timers, faults, markers) |
| `device.Spell`, `SpellReporter`, `FS.Spells`, `FS.Stalls`, `Network.Cuts`, `Network.Spells` | `device.Period` and `device.TimelineReporter`; intervals are `sim.Span` |
| `device.FaultSet`, `device.LinkOptions`, `simnet.LinkOptions` | faults in package `fault`, enabled by name |
| `device.Describer` | `sim.Describer` |

### Releasing a finished run

Goroutines still blocked when a run ends stay parked for good, and keep
what they reference. Once a run's `Result` is complete, the runner now
empties the run in place, so they keep shells: the scheduler's state,
every device that implements the new `device.Releaser` (`Release()`;
simdisk, simnet and `examples/systems/blobfs` do), and every function the new
`Harness.OnRelease(fn)` registered, for a test's fakes. A device or
fake of your own that holds much data should implement or register one
([devices-released], [on-release-called]).

### Renamed and removed in v0.3.0

From the pre-release API review: old name, then what replaces it. To
upgrade code written against v0.2.x, follow the site's guide,
`site/guides/upgrading.md` (/guides/upgrading): the order to work in,
the renames grouped, and what has no one-for-one replacement. Each moved
package's row has a `sed` for its import lines.

| Was | Now |
|---|---|
| `dsttest.Result` fields `Checkpoints`, `Expect`, `Forked`, `ForkSteps`, `FirstMarks`, `FirstPairs`, `FirstStates`, `FirstProgress`, `Via`; type `dsttest.ProgressLevel` | unexported: exploration's and the determinism check's own |
| dstlint rules `current`, `ctx-watcher`, `shared-primitive`, `mutable-global` | `dst-current`, `context-watcher`, `global-primitive`, `global-mutable` (a `//dst:ok` naming an old one excuses nothing and is reported with the new name) |
| `dstlint.Rules` (a mutable slice) | `dstlint.Rules()` |
| `//dst:ok Note: why` (any capitalised word and a colon) excused every rule | it reads as rules, as `note: why` always did: the unknown one is reported. `//dst:ok: why` excuses every rule with a reason read as is |
| `-dst.explore.by` | `-dst.exploreby` |
| `dst open BUNDLE` | `dst timeline BUNDLE` (writes the page, prints its URL; it never opened a browser) |
| `dst diff -context N` | `dst diff -around N`, as `trace` spells it |
| `dst` exit codes: every error 1 | usage errors 2; `diff` exits 1 when the bundles differ (it exited 0), 2 when it can't read one; `dst help`, `-h` |
| `dst.Locker` | `dst.FileLocker` (not a sync.Locker) |
| `sim.Env.Now()` | `sim.Env.Elapsed()` (time since the run's start, not a wall time) |
| `faults.Disk()` | `faults.PowerLossEffects()` |
| `device.Network`'s `Attach(h) dst.Net`, `HostDown(host)`, `ProcessGone(p)` | `Attach(h) device.HostNet`: the host's attachment is a `dst.Net` with `Crash()` and `ProcessGone(p)`, the lifecycle a `device.Disk` has, and `Restart()` if it is a `sim.Restarter`. A network of your own moves the body of `HostDown(host)` to its per-host type's `Crash()` and `ProcessGone` beside it; a wrapper's `Attach` returns a type that embeds the inner `device.HostNet`. The calls come when they did: after the host's other components |
| `simdisk.FS` | `simdisk.Disk` (it implements `device.Disk`, as `simnet.Network` implements `device.Network`) |
| a network's `Latency()` and a disk's `Full()`, found by bare method sets | `device.LatencyReporter` and `device.FullReporter`; the runner finds both through `dst.As`, so a wrapper that Unwraps keeps them |
| `Harness.On(name)` (a query) | `Harness.FaultOn(name)`: `On*` names only register callbacks |
| `Harness.Summary(name)` | `Harness.FaultSummary(name)` |
| `Harness.Expect(names...)` | `Harness.Sometimes(name)` for each name, in setup (`dstupgrade` rewrites it) |
| `Harness.Rate(name)` | removed: `Harness.FaultSettings(name).Rate` |
| `FaultState.Settings` (a string) | `FaultState.Summary`; `Settings` now means only the run's non-fault settings (`Harness.Settings`, `Result.Settings`) |
| `dsttest.Report.Escapes`, type `dsttest.Escape` | `Report.Stalls`, type `Stall` (they are stall warnings; `EscapeError` is unchanged) |
| `dsttest.Host.Crash`, `Host.Restart` | `Host.PowerOff`, `Host.PowerOn` (as `fault.Host` says it); "kill" stays a process's word |
| `fault.Host.Freeze`, `Thaw` | `Pause`, `Resume` |
| marker `host crashed` | `host powered off` (`h.Sometimes` names it) |
| event log `inject: freeze NAME`, `inject: thaw NAME` | `inject: pause NAME`, `inject: resume NAME` |
| `link.cut`'s summary "a split of the nodes" | "a split of the hosts" |
| `-dst.json` field `trace`; `"schema": 1` | `fingerprint`; `"schema": 2` (a reader of schema 1 must be updated) |
| bundle format `dst-bundle/1.0`: manifest `sim_time_ns`, `failure.error`, `failure.time_ns`; events' `t_ns` | `dst-bundle/2.0`: `sim_ns` for each, `failure.message`. `dst` reads 2.x only; a 1.x bundle fails saying to use the dst that wrote it (rerun the seed to write a new one) |
| `dst explain -json` field `error` | `message` |
| `internal/bundle.Failure.Error` (Go) | `Message` |
| corpus entries (`testdata/dst/...`): `trace`, no version | `fingerprint` and `"version": 2`. Unnumbered entries still read (their `trace` is the fingerprint); `-dst.save` rewrites a drifted one in the new form. An entry from a newer kit, or that doesn't parse, fails the test naming the file and what to do |
| `simdisk.FS` fields `OnCrashLoss`, `OnCrashLost`, `OnHoles`, `OnDirsUnordered` | unexported (the package's tests'); a crash's markers report the same |
| `simdisk.FS` fields `OnCorrupt`, `OnError` | removed (nothing set them; `Harness.OnCorrupt` and the error markers report the same) |
| `simdisk.Mux`, `simdisk.NewMux` | unexported: `dsttest.Mount` (a `Host` option) mounts a disk |
| `simnet.ErrTimeout` | removed: `errors.Is(err, os.ErrDeadlineExceeded)` |
| `simnet.Network.Partition`, `Partitioned` | unexported: `Harness.Partition` |
| `simnet.Host` | unexported (it collided with `sim.Host`) |
| `devicetest.FSChecks`, `NetChecks`, `NetLifecycleChecks` | unexported: `devicetest.FS`, `Net`, `RealFS`, `RealNet`, `NetLifecycle` run them |
| `Options.Explore` (an int), `ExploreBy` (a comma-separated string), `ExploreFresh`, `ExploreStrike`, `ExploreBudget`, `ExploreRootBudget`, `ExploreBatch` | `Options.Explore`, an `ExploreOptions`: `Runs`, `By` (a `[]string`), `Fresh`, `Strike`, `Budget`, `RootBudget`, `Batch`; the tuning is marked experimental. A `Sweep` given `Explore.Runs` or `-dst.explore` says in the log that it doesn't explore |
| `dsttest.Runner`, `dsttest.NewRunner`, `dsttest.Variant` | unexported; what they said about worker processes is the package doc's "Worker processes" |
| `docs/` (Markdown guides in the repository) | the site, `site/` (`site/guides/`, `site/reference/`, `site/internals/`): what only `docs/` said was ported first. Tools' messages that named `docs/compatibility.md`, `docs/migrating.md` or `docs/fault-model.md` name the site's pages |
| `third_party/go/LICENSE` | the end of `NOTICE`, which lists the files adapted from Go; their headers point there |
| package `github.com/prince776/go-dst-kit/dsthttp` | `github.com/prince776/go-dst-kit/integration/dsthttp`, still in the core module (the package name stays `dsthttp`); dstmigrate imports the new path: `sed -i 's#go-dst-kit/dsthttp"#go-dst-kit/integration/dsthttp"#' $(grep -rl go-dst-kit/dsthttp --include=*.go .)` |
| module `github.com/prince776/go-dst-kit/dstgrpc` (tags `dstgrpc/v…`) | module `github.com/prince776/go-dst-kit/integration/dstgrpc` (tags `integration/dstgrpc/v…`), the package still named `dstgrpc`. The old path's last version, `dstgrpc/v0.2.1`, is deprecated and retracts every version of it; dstmigrate imports the new path: `sed -i 's#go-dst-kit/dstgrpc"#go-dst-kit/integration/dstgrpc"#' $(grep -rl go-dst-kit/dstgrpc --include=*.go .)`, then `go get github.com/prince776/go-dst-kit/integration/dstgrpc` |
| module `github.com/prince776/go-dst-kit/contrib` (packages `contrib/errgroup`, `contrib/rate`, `contrib/dstslog`; never tagged) | module `github.com/prince776/go-dst-kit/integration/x` (`integration/x/errgroup`, `integration/x/rate`, `integration/x/dstslog`), still experimental, tags `integration/x/vX.Y.Z`; dstlint's advice for `x/time/rate` names `integration/x/rate`: `sed -i 's#go-dst-kit/contrib/#go-dst-kit/integration/x/#' $(grep -rl go-dst-kit/contrib/ --include=*.go .)`, then `go get github.com/prince776/go-dst-kit/integration/x` |
| `examples/wal`, `dedupe`, `objstore`, `heartbeat`, `lease`, `gcounter`, `twophase`, `workerpool`, `escapes`; `examples/payments`, `hsm`, `blobfs`, `hubnet`, `sidecar`, `consumer`; `examples/quickstart` | `examples/mistakes/...` (each with planted classic mistakes), `examples/systems/...`, `examples/tutorial/quickstart` (beside the tutorial's chapters); the examples module isn't published, so only paths change |
| package `github.com/prince776/go-dst-kit/faults` | `github.com/prince776/go-dst-kit/fault/faults`, beside `fault`. The package name stays `faults`, so only the import line changes: `sed -i 's#go-dst-kit/faults"#go-dst-kit/fault/faults"#' $(grep -rl go-dst-kit/faults --include=*.go .)` |
| package `github.com/prince776/go-dst-kit/dstbugs` | `github.com/prince776/go-dst-kit/dst/dstbugs`, beside the World it ships with in production builds. The package name stays `dstbugs`: `sed -i 's#go-dst-kit/dstbugs"#go-dst-kit/dst/dstbugs"#' $(grep -rl go-dst-kit/dstbugs --include=*.go .)` |
| package `github.com/prince776/go-dst-kit/check` | `github.com/prince776/go-dst-kit/dsttest/check`: oracles for simulation tests, beside the runner. The package name stays `check`: `sed -i 's#go-dst-kit/check"#go-dst-kit/dsttest/check"#' $(grep -rl go-dst-kit/check --include=*.go .)` |
| `scripts/` (the gate, test-fast, nightly, perf, release-smoke, the laws and skills checks, demo) and `oracle/crash` | `tools/` and `tools/oracle/crash`: repository tooling, not packages; `scripts/X` is `tools/X` |

The compatibility page gains "What you type and what gets written": the
promise for `-dst.*` flags, `-dst.json`, corpus entries, bundles,
`cmd/dst`, markers and dstlint's comments and rules. Its fidelity table
no longer calls `dstgrpc` API-equivalent: `dsthttp` is, for handlers and
clients; `dstgrpc` is behavioural for the documented cases. The site's
page, `site/reference/compatibility.md`, is the one copy.

### Behaviour that changed under the same name

- **`h.Sometimes(name)`** now declares, in setup, that some seed of the
  sweep must reach name, and returns the marker to call where it
  happens (`elected := h.Sometimes("leader elected")`, then `elected()`);
  called after setup it panics, naming the behaviour. `h.Mark(name)`
  counts a behaviour without requiring it.
- **A nondeterministic seed's report** says where its runs first
  differed in `Sweep` (logged) and `Plants`, as in `Run`, and names the
  lock or channel a goroutine handed off at and the goroutines it woke,
  so a map ranged over shows at the range, not where its effect is seen.
  Its four pinpointing reruns write bundles; two that played differently
  are kept as `A` and `B` for `dst diff`.
- **`dst diff` compares steps.** Bundles are `dst-bundle/2.1` and hold
  every step (`steps.tsv.gz`); `diff` names the first step two runs
  differ at even when every logged event agrees, and says when a bundle
  has no step log.

- **A worker's default heap budget** (`-dst.budget`'s `heap`) is a
  quarter of physical memory divided among the workers, from 128 MiB to
  1 GiB (was 1 GiB each): 8 workers on a 16 GB machine now get 512 MiB
  each ([worker-heap-default]). `runs` and `parked` are unchanged.
- **Every worker runs with GOMAXPROCS 1** unless you set GOMAXPROCS or
  `-test.cpu` (was P/N, more than 1 with `-dst.parallel` below P): more
  Ps only slowed a run ([worker-gomaxprocs]).

- **A host's tree over several disks** (`dsttest.Mount`) resolves the
  names involved before it refuses a rename or link across disks, or the
  removal of a mount point, as Linux does: ordinary `Stat` calls on the
  disks. A refusal is now a scheduling point on any disk and waits out a
  stalled one, and the errors come in Linux's order: a rename across
  disks from a missing directory is `ENOENT`, of a missing file
  `EXDEV`; a link of a missing file is `ENOENT`, onto an existing name
  `EEXIST` ([mounts]).

- **Guided exploration** no longer counts go-dst-kit's own frames
  (dsttest's harness, the fault injector) as interleaving-pair sites, so
  an exploration's runs change once, and then move only when your code
  moves, not with a kit release ([kit-frames-arent-sites]).
- Seeds run in **worker processes**, so a setup function's writes to the
  test function's variables aren't seen by the test after the sweep:
  report per-run values with `Harness.Note` and read them from the
  `Report` (`dsttest.NotesOf`, `dsttest.SumNotes`). In a worker, the
  test's earlier `Run`, `Sweep`, `Explore` and `Plants` calls return the
  reports they returned in the test's process, so a test can assert
  between sweeps (a planted bug's sweep must fail, then the fix's must
  pass). A worker whose test takes another path before its sweep (a run
  more or less, or with other options) fails the sweep, saying which
  run differed. Reports past 64 MiB in all aren't handed over: there
  the earlier call returns an empty report.
- **`dstlint -only rule[,rule]`** reports just the rules named, to adopt
  the linter one rule at a time. With `-disable` too, `-only` chooses
  and `-disable` takes away. An unknown name is an error listing the
  rules.
- **dstlint's run-order rule reports only a run inside a range over a
  map.** Runs and stops decided by an earlier report are fine now; a
  `//dst:ok run-order` excuse on one is no longer needed.
- **dstlint's unset-world rule counts only a set that always runs**: a
  literal whose World is set later only in a branch, loop, closure or
  defer is reported, with how to fix or excuse it. Code linted clean
  before may get new `[unset-world]` reports.
- **dstlint's new `real-world` rule** reports `realworld.Default` and
  `realworld.New` in a simulated package's non-test code: a fallback like
  `if w == nil { w = realworld.Default() }` runs that code on the real
  clock, disk and network inside a simulation, unreported. Fall back with
  `dst.Or(w)` (or `dst.Current()`), or leave the World nil. `main` of
  package `main`, test files and `//dst:real` packages aren't reported.
  Code linted clean before may get new `[real-world]` reports.
- **dstlint has two new rules**: `atomic` reports `sync/atomic` in
  simulated code (dst's typed atomics take a scheduling point at each
  operation), and `step-result` reports a `dst.Step` whose error is
  thrown away. dstmigrate rewrites a variable or field only atomics touch
  to dst's typed atomic, and atomic's types to dst's, and reports the
  rest. Turn either off with `-disable`.
- **The faults line names a test's own power-off.** A failure whose
  Final or check powered a host off reported `faults: none`, hiding
  that the crash model had been applied; it now adds "the test itself
  powered off HOST (its disk kept only what was durable)". A fault's
  power-off isn't listed there.
- **A powered-off host's World is for its disk only.** After
  `m.PowerOff()` (or a kill, until the restart), `m.World().FS()` reads
  what the crash kept and may write what the next boot reads, and
  `Now` and `Rand` answer. `Go`, `GoNamed`, `Sleep`, every timer and
  ticker, and `Net()` on it fail the run as misuse naming the host.
  Before, a goroutine started there silently never ran, a timer
  deadlocked the run, and `Listen` succeeded on a host that was off.
- **`Harness.FailCheck(name, err)`** fails the run as the named check,
  from any goroutine of the run, a host's boot code included, and
  registers the name, so `Plants` matches a plant caught there as it
  matches an `Always` or `Final`. The workaround through a named
  `Always` is no longer needed.
- **dstlint leaves real-World test files unchecked**: a `_test.go`
  file that imports `realworld` and not `dsttest` is the package's
  ordinary tests on the real World (what `dstmigrate -tests` writes), so
  its `sync/atomic` calls and other escapes are no longer reported. A
  file importing `dsttest`, or `dst` alone (a helper simulations call),
  is checked as before. dstmigrate rejects a `-test-world` that isn't a
  Go expression up front instead of panicking.
- **`dsttest.Plants` says which checks failed a plant's seeds** when
  none was the plant's own: "no seed of 8 failed by its own checks
  [\"sorted\"] (8 failed: 8 by \"ordered\")". It used to say "all known
  base bugs" even for a plant declaring no KnownBase; known base bugs
  are now mentioned only when some of the seeds are listed.
- **`dst.Getwd(fsys)` and `dst.Abs(fsys, name)`** are `os.Getwd` and
  `filepath.Abs` on the World's filesystem: os's and filepath's own in
  production. On a simulated disk (or a rooted or supplied FS) the
  working directory is the root, `"."`, and `Abs` cleans the name
  without making it absolute, so a program that makes its paths
  absolute (tidwall/wal's `Open`) reaches the same files instead of
  failing every seed with "path escapes from parent". dstmigrate
  rewrites `os.Getwd` and `filepath.Abs` to them; dstlint reports them,
  and now also `filepath.EvalSymlinks`, `os.TempDir`, `os.UserHomeDir`,
  `UserCacheDir`, `UserConfigDir`, `os.Executable` and
  `ioutil.ReadDir`, which dstlint didn't see. The "path escapes from parent" error names
  the remedy.
- **dstmigrate `-world-field` no longer adds a nil dereference.** It
  put `w := dst.Or(opts.World)` at the top of the function, above the
  function's own `if opts == nil` check, so a documented
  `Open(path, nil)` panicked in production after migration. The read
  now goes after such a check (or before the first statement that
  reads through `opts` anyway); where the function shows neither
  before the World's first use, the read is guarded (`if opts != nil`)
  and reported. Re-run dstmigrate or move the line by hand.
- **dstmigrate retypes an atomic variable all or nothing.** A local
  declared `n := int32(0)` had its atomic calls rewritten to methods
  but kept its type, which didn't build. A variable declared with a
  constant zero (`:=` or `var`) now becomes `var n dst.Int32`; one
  given another value, or declared by a `:=` of several names, keeps
  its type and its calls, reported (dstlint's `atomic` rule reports
  the calls).
- **dstlint checks every package that imports `dst`**, not only those
  marked `//dst:simulated`: a package one of whose non-test files
  imports `dst` is simulated code. `//dst:real` opts a package out, and
  a `_test.go` file is checked only when it imports a go-dst-kit
  package. A project linted clean before may get new reports in its
  unmarked packages: excuse deliberate lines with `//dst:ok rule: why`,
  or mark a wiring-only package `//dst:real`. `dstlint -scope` shows the
  verdict for each package; dstmigrate now marks the packages it
  rewrites.
- The runner's output says **host** and **process**: coverage markers
  are `host crashed`, `process killed`, `host paused`, `host lost`,
  `process terminated`, `a host has a slow disk`; the event log's clock
  line is `host NAME clock`. A test that keyed on a `machine ...` marker
  needs the new name.
- **`dst.Mutex.TryLock` is a scheduling point in a simulation**, as
  `Lock` and `RWMutex.TryLock` already were: another goroutine may run
  before it tries. Seeds of code that calls it run a different schedule,
  so a failing seed found before this may replay differently.
- **The watchdog counts CPU for a computing goroutine.** It still fails
  a run whose goroutine holds the simulation for 10s of wall time, but a
  goroutine computing (not blocked) fails only if the process used half
  that in CPU, or after 60s whatever the CPU: one starved on a loaded
  machine is no longer failed as looping. Under `-race` the limit is
  50s. Its message gives the CPU used, and names go-dst-kit's own code
  when the goroutine was in it.
- **`disk.holes` hits a never-synced file at its configured rate.** In
  an ordered disk's crash, a file that had never been synced drew
  `disk.holes` once per unsynced write, so it got holes in almost every
  crash whatever the rate (and the crash took time quadratic in those
  writes, the event log counting the file once per write in "files with
  holes"). It now draws once per file, at the rate set. Only seeds with
  such a crash change, from that crash on; a failing seed found before
  this may replay differently if its history had one.
- **A worker process can't hang a sweep.** A seed whose worker never
  answers (blocked outside any run) is ended a little before the test's
  `-test.timeout` and fails as `seed N hung: its worker gave no answer
  before the test's timeout`, with the worker's goroutines; before, the
  test timed out naming no seed. A worker that sends what isn't a
  message of the protocol is killed and its seed fails saying so (the
  sweep used to wait for it for good), and a worker refused at its hello
  (it reached a different call) is killed and none of its answers are
  used. `dstlint`'s setup-state and run-order rules now also follow a
  test's helper closures and cover `dsttest.Plants`.
- **A data race in a worker is never dropped.** Under `-race`, a seed
  whose worker's race report reached the test's process after its
  answer passed with no `RaceError`; the test's process now waits for
  the report.
- **Half-close.** A simulated connection has `CloseWrite` and
  `CloseRead`, as `*net.TCPConn` does; `dst.CloseWrite(c)` and
  `dst.CloseRead(c)` call them on any connection that has them (a
  simulated connection is no `*net.TCPConn`, so a type assertion to it
  fails in a simulation).
- **Socket methods.** `dst.SetAcceptDeadline`, `SetLinger`, `SetNoDelay`,
  `SetKeepAlive`, `SetKeepAlivePeriod`, `SetKeepAliveConfig`,
  `SetReadBuffer`, `SetWriteBuffer`, `ReadFromUDP`, `WriteToUDP` and
  the `AddrPort` forms call the socket's own method of that name (as
  `dst.CloseWrite` does), so code holding a World's `net.Conn` has what
  `*net.TCPConn` and `*net.UDPConn` have. On a simulated socket a
  listener's deadline and `SetLinger(0)` do what the kernel does; the
  rest are accepted. See Limits for what isn't supported.
- **New files on the simulated disk get the usual umask** (022): a file
  made with `os.Create`'s 0666 is 0644, a directory made with 0777 is
  0755, as on a default Linux or macOS. They used to keep the bits asked
  for.
- **The default disk faults are what real file systems do; what POSIX
  also allows is `faults.StrictPOSIX()`.** The crash oracle
  (`tools/oracle/crash`) ran on ext4 in four modes, XFS, Btrfs, ext4
  without a journal and ext2, on two kernels, and three defaults
  changed to what it saw. Each old behaviour is still there as a fault
  of its own, off unless enabled, and
  `fault.Enable(faults.StrictPOSIX()...)` turns all three on. **A test
  that relied on the old defaults to find a missing directory fsync or
  a record torn mid-line must add it**: those are portability bugs,
  which a default Linux file system hides.
  - **An fsync keeps the path to what it covers.** A file's `Sync` now
    also makes the file's name durable, and any `Sync` the creation of
    every directory above that wasn't durable yet. No file system in
    the oracle ever lost either. The old behaviour (an fsync covers
    only what it names) is the new fault `disk.fsync-strict`.
  - **`disk.torn` tears as a file system does:** of the bytes a write
    overwrites, a prefix that ends at a page boundary; never part of
    what it appends. The old tear at any byte, appends included, is the
    new fault `disk.torn-bytes` (a device that tears a block).
  - **`disk.dirs-unordered` is no longer in `faults.PowerLossEffects()`
    or `dsttest.DefaultFaults()`.** Only ext4 without a journal did what
    it does; it is documented as a file system without a journal.

  **Seeds' histories changed** for runs with these faults on (5 of the
  32 seeds of the kit's determinism golden). In the kit's own examples
  the quickstart and `examples/mistakes/wal` now enable
  `faults.StrictPOSIX()`, because two of their planted bugs need it.
- **The simulated network follows a real kernel in seven more places**,
  each found by running the same scenarios on simnet and on Linux (the
  new network oracle, `tools/oracle/net`). What a test may see change:
  - **Heals are slower.** What a partition held used to arrive at the
    heal. It now arrives at the sender's next TCP retransmission after
    it (200ms doubling to 120s, counted from when the data was sent), so
    a connection that was stalled for a time stays stalled for up to
    about as long again, at most 123s; a later write doesn't hurry it.
    A test that expects recovery within a fixed time of `Heal`, or has a
    short `RecoveryPhase`, may need longer. The same holds after a host
    frozen whole thaws.
  - **Dials across a partition time out.** A dial into a partition used
    to wait for the heal for ever. Its SYN is now retransmitted as
    Linux does since v6.5 (after 1s four times, then 2s to 32s): it
    connects at the first retransmission after the heal, or fails with
    `ETIMEDOUT` after 132.5s. A dial to a powered-off host fails after
    132.5s, not 127s.
  - **An error is reported once.** After `ECONNRESET` or `ETIMEDOUT`,
    later reads return EOF and later writes fail with `EPIPE`; they used
    to repeat the error. A reset that arrives after the peer's FIN gives
    EOF and `EPIPE`, never `ECONNRESET`.
  - **A reset keeps what had arrived.** Data received before a reset is
    still read, then `ECONNRESET`; it used to be discarded. A response
    is still lost to a client whose first call after the reset is a
    write that it gives up on.
  - **Keep-alive gives up after 153.6s**, not 150s: kernel timers fire
    late by their timer wheel's granularity.
  - The retransmission timer gives up without sending once more: a
    partition healed after the last retransmission (826.8s) doesn't
    save the connection.

  **Seeds' histories changed** (24 of the 32 seeds of the kit's
  determinism golden). `devicetest`'s `lifecycle/nothing-crosses-boots`
  accepts the reset from the write or the read, and
  `lifecycle/partition-holds` waits 3s after the heal, so a network of
  your own passes with either behaviour.
- **Simulated connections give up on data that is never
  acknowledged**, as Linux's retransmission timer does with its default
  `tcp_retries2` of 15: a connection with data written to a peer whose
  host lost power or is frozen whole, or across a cut (either way),
  fails with `ETIMEDOUT` 949.7s after the data was sent, keep-alive on
  or off, where a `Read` without a deadline used to wait for ever; a
  retransmission that reaches a host that rebooted resets the
  connection. And an end that is over (reset, or timed out) now answers
  data that still reaches it with a reset, where it used to drop it.
  **Seeds' histories changed** wherever data went unacknowledged (the
  timer's steps; 17 of the 32 seeds of the kit's determinism golden).
- **A freeze now ends even if the host's main process died inside it.**
  A termination begun before a `host.pause` could kill the process
  during the freeze; the pause's end then skipped the thaw, and the
  host stayed frozen to the network for the rest of the run, so the
  restarted process could reach nothing (the nightly sweep found it in
  `examples/systems/consumer`, 49 of 31,000 seeds). The thaw now always
  comes, and a main process started again inside a freeze is held by it
  like any other. **Seeds' histories changed** where that happened (4 of
  the 32 seeds of the kit's determinism golden).
- **A host frozen whole (`host.pause`, `Host.Pause`) answers nothing on
  the simulated network**, as a stopped virtual machine doesn't: a dial
  to it waits (its SYN is retransmitted), what is sent to it is held and
  arrives when it runs again, and its peers' keep-alive probes go
  unanswered, so a freeze of more than 150s ends their connections with
  `ETIMEDOUT`. It used to accept connections and data while frozen. A
  host with one process paused (`process.pause`) answers as before.
  Components hear a freeze through the new optional `sim.Pauser`
  (`Pause()`, `Resume()`), and `sim.Host` has `Paused()`. **Seeds'
  histories changed** wherever a host was frozen with connections to it
  (13 of the 32 seeds of the kit's determinism golden).
- **Every World of a run has its root disk as the device `root` and the
  run's network as `net`**, as the test's factories returned them:
  `dst.Device[*mynet.Network](w, "net")` in a check, from a host's
  World or the harness's own, instead of a variable the factory sets. A
  fault of a test's own chooses the network at a host with
  `fault.Devices[T]("net")` (`HOST/net`), as it could already choose the
  root disk (`HOST/disk`). Two things change for existing tests:
  `dst.Devices[T]` and `dst.OnlyDevice[T]` now count the root disk and
  the network when they are a `T` (`OnlyDevice[device.Disk]` on a host
  with one named mount finds two: ask by name), and a host can't have a
  device of its own named `root` or `net` (the setup panics, saying so).
  No built-in fault's choices change.
- **A network without datagrams can pass `devicetest.Net`.** A network
  whose `ListenPacket` (and `Dial("udp")`) returns an error that is
  `errors.ErrUnsupported` has the six `udp/` checks skipped, each logged
  with `t.Logf` as `NAME: skipped, why`; any other error fails them as
  before. `examples/systems/hubnet` is such a network: a network of a test's
  own, in place of simnet, built on the public packages alone.
- **Simulated connections have TCP keep-alive**, on by default with
  Go's settings (15s idle, a probe every 15s, 9 probes). A connection
  whose peer's host lost power, or is cut off, now fails with
  `ETIMEDOUT` 150s after the peer last answered, where a `Read` without
  a deadline used to wait for ever; a probe that reaches a host that
  rebooted resets the connection without a write. `dst.SetKeepAlive`,
  `SetKeepAlivePeriod` and `SetKeepAliveConfig` change it (they were
  accepted with no effect). A run that keeps a connection idle across a
  power loss or partition longer than that sees the error.
- **`disk.holes` no longer leaves holes in what a file's unsynced
  writes appended.** It still leaves each overwritten page of durable
  data old or new on its own, but the appended range now survives as a
  prefix cut at a page boundary, with no zeros inside the size: what
  ext4's `data=ordered` and XFS do, checked on real file systems by the
  new crash oracle (`oracle/crash`). The old behaviour is the new fault
  `disk.data-writeback` (`faults.DiskDataWriteback()`), which models
  ext4 `data=writeback` or ext2 and is not in `faults.PowerLossEffects()`
  or the default mix: enable it by name. **Seeds' histories changed**
  wherever a crash wrote a file back with holes (8 of the 32 seeds of
  the kit's determinism golden): a seed that failed before may not
  replay, and a failure that needed zeros inside an appended range needs
  `disk.data-writeback` now.
- **Listing through a handle of a removed directory fails** on the
  simulated disk with `ENOENT`, as Linux's `getdents` does; it used to
  list nothing.
- **The simulated disk's `Rename` refuses a directory as the new name**
  (`EEXIST`), as `os.Rename` does; it used to replace an empty one. A
  device that runs the contract suite fails `fs/rename` until it does
  the same. Several error kinds on rare paths now match Linux (`Link`
  and `Rename` check order, `Preallocate` and `Fdatasync` on a closed
  or read-only handle, `MmapRead` through a write-only handle), and
  `RemoveAll` no longer fails when another goroutine removes the name
  first.
- Seeds' histories are now pinned: `internal/determinism` records the
  history of each seed of one program that uses every facility, and
  fails when a change moves any. From here on a change that moves seeds
  says so in this file.
