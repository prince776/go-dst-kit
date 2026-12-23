# API at a glance

This page lists the packages, each with one job, and the names you'll
use from each. [pkg.go.dev](https://pkg.go.dev/github.com/prince776/go-dst-kit)
documents every identifier, with runnable examples.

| Package | For |
|---|---|
| [`dst`](#dst-the-world) | the World, and everything your code uses from it |
| [`realworld`](#realworld) | the production World |
| [`dsttest`](#dsttest-the-runner) | the test runner: seeds, hosts, processes, services, checks, replay |
| [`fault`](#fault-and-faults), `fault/faults` | declaring faults and enabling them; the built-in ones |
| [`sim`](#device-and-sim-components) | what the simulation gives a component (a disk, a network, a named device), and the lifecycle calls it gets |
| [`dsttest/check`](#check-oracles) | oracles: linearizability, crash-recovery prefixes, self-identifying values |
| [`dst/dstbugs`](#dstbugs) | switches for planted bugs and candidate fixes |
| [`device`](#device-and-sim-components), `device/simdisk`, `device/simnet`, `device/devicetest` | the interface a simulated filesystem or network implements; the built-in two; the contract suites |
| [`integration/dsthttp`](#adapters), [`dstgrpc`](#adapters) | `net/http` and gRPC over the World (`dstgrpc` is its own module) |
| [`dsttest/shrink`](/internals/shrinking) | shrinking a failing run; no compatibility promise |
| `integration/x/errgroup`, `integration/x/semaphore`, `integration/x/rate`, `integration/x/dstslog` | World versions of `errgroup`, `semaphore.Weighted`, `rate.Limiter` and a `slog` handler (their own module, experimental) |

The core module has no dependencies and needs Go 1.25. What's stable:
[Compatibility](/reference/compatibility).

## `dst`: the World

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/dst)

Package `dst` is what your production code calls in place of the
standard library. Each World method and `dst` type replaces a standard
one: with the real World it is the standard call itself, and in a
simulation the scheduler and the simulated devices handle it.

**The World** (`*dst.World`):

| Group | Methods |
|---|---|
| goroutines | `Go`, `GoNamed`, `Yield`, `Gosched` |
| time | `Now`, `Since`, `Until`, `Sleep`, `After`, `AfterFunc`, `NewTimer`, `NewTicker`, `Tick` |
| randomness | `Rand`, `MathRand` |
| I/O | `FS`, `Net` |
| the host | `GOMAXPROCS`, `NumCPU`, `Hostname`, `Getenv` and the rest of the environment, `Exit` |

Also `dst.Simulated(w)`, `dst.ProcessName(w)`, and the testing aids
`dst.Buggify(w, name)`, `dst.Work(w, name, typical)` and
`dst.Logf(w, format, ...)`.

**Channels and select:** `MakeChan[T]`, `Chan[T]` (`Send`, `Recv`,
`TrySend`, `TryRecv`, `Close`, `All`), `Select` with `OnRecv`, `OnSend`,
`OnDone`, `Default`. `Select2` and `Select3` are for hot paths. `Done(ctx)`.

**Synchronization:** `Mutex`, `RWMutex`, `WaitGroup`, `Once`, `Cond`,
`Pool`, `OnceFunc`, `OnceValue`, `OnceValues`: the World's replacements
for package `sync`. Zero values work.

**Contexts:** `WithCancel`, `WithTimeout`, `WithDeadline`, their `Cause`
variants, `AfterDone`. `WithWorld(ctx, w)` makes a context carry the
World, and `FromContext(ctx)` reads it back: for code handed a
`context.Context` everywhere instead of a World (a context the kit makes
with a World carries it in a simulation; see
[Migrating](/guides/migrating#code-that-passes-a-context-context-everywhere)).

**Files** (`FS`, `File`): the `os` operations as methods of `w.FS()`, plus
`ReadFile`, `WriteFile`, `SyncDir`, `Truncate`, `Link`, `LockFile`,
`Walk`, `WalkDir`, `Glob`, `MkdirTemp`, `CreateTemp`, `DirFS`, `Getwd`,
`Chdir` and `Abs`. In production, `Getwd`, `Chdir` and `Abs` are
`os.Getwd`, `os.Chdir` and `filepath.Abs` (the working directory is the
process's). On a simulated disk, each process has a working directory of
its own — the disk's root at first, moved by `dst.Chdir`, and where the
process was started (`dsttest.Dir`) — and `Abs` joins a name against it,
cleaned, without making it absolute.

**Network** (`Net`): `Listen`, `Dial`, `DialContext`, `ListenPacket`,
`DialTimeout`, `Pipe`, `NetPipe`.

**Fault points:** `Call`, `Do`, `Inject`, `Step`, `Errors`,
`ErrInjected`, `ErrStopped`.

**Leak tracking for fakes and devices:** `Opened[T](w, kind, name, v)`
registers a resource a fake or device hands out; the `Tracker` it
returns has `Use(op)` and `Close()`. The zero `Tracker` does nothing
([Leak detection](/guides/leaks#your-own-resources-fakes-and-devices)).

**Race detection for fakes:** `Callback(ctx, fn)` runs a function of the
program's that a fake calls inside its `Call` operation, so race
detection judges it as the program's code. In the real World it calls
`fn` ([Race detection](/guides/fakes#under-race-detection)).

**Named devices:** `Device[T](w, name)`, `LookupDevice[T]`, `Devices[T]`, `OnlyDevice[T]`.
`As[T]` finds a capability through a wrapper's `Unwrap`.

**Signals:** `NotifyContext(w, ctx, signals...)` is
`signal.NotifyContext` in production. In a simulation, it delivers the
SIGTERM of a `process.terminate` fault.

**Nil Worlds:** `Or(w)` returns `w`. If `w` is nil, it returns the World
the code runs on, and inside a simulation the run reports it
([Migrating](/guides/migrating#if-you-re-a-library)). `Current()`
returns the goroutine's World, and is a last resort.

## `realworld`

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/realworld)

`realworld.New(Options)` makes a real World: the standard library behind
one branch. `Options.FS` and `Options.Net` swap in [your own filesystem or
network](/guides/devices). `Options.Devices` adds [named
devices](/guides/custom-devices), and `Options.Process` names the program.
`realworld.Default()` is one process-wide real World, for libraries whose
callers pass none.

## `dsttest`: the runner

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/dsttest)

**Running:**

| Function | Does |
|---|---|
| `Run(t, opts, setup)` | the usual entry point: sweeps seeds as a test, prints replay commands, honours the `-dst.*` flags, and returns the `Report` |
| `Sweep(t, opts, setup)` | the same sweep, returning a `Report` to assert on instead of failing the test, for a planted bug or a measurement: it runs `opts` as written, whatever `-dst.seeds`, `-dst.first` or `-dst.keepgoing` say |
| `Explore(t, opts, setup)` | [guided exploration](/guides/guided-exploration) |
| `RunSeed`, `RunPath` | one seed or one path, returning its `Result` |
| `Plants(t, opts, setup, plants)` | [shows each check catches its planted bug](/guides/proving-checks) |

**The Harness** (`*dsttest.Harness`), given to the setup function:

| Group | Methods |
|---|---|
| the system | `Host`, `Hosts`, `Process`, `Service`, `Go`, `World` |
| checks | `Always`, `Final`, `Sometimes`, `Fail`, `Failf`, `FailCheck`, `T` (a seed's `testing.TB` for [assertions](/guides/assertions)) |
| coverage | `Mark`, `Count` |
| what the faults did | `Timeline`, `Quiet`, `Link`, `Phase`, `Elapsed`, `Now`, `Seed` |
| this run's settings | `Settings`, `FaultSettings`, `FaultOn`, `FaultSummary` |
| driving faults by hand | `Partition`, `Heal` |
| failure semantics | `OnLoss`, `OnCorrupt`, `OnPanic` |
| workload variety | `Feature` |
| guidance signals | `State`, `Progress` |
| following a value ([time travel](/guides/time-travel#watches), experimental) | `Watch(name, fn)`: logs each change of `fn()`'s value in a run that records events (a bundle's rerun, `dst explain`, `dst debug`, `-dst.v`); a sweep never calls it |
| logging and notes | `Logf`, `Note` (read back with `NotesOf`, `SumNotes`) |
| the end of a run | `OnRelease` |

**A Host** (`*dsttest.Host`):

| Group | Methods |
|---|---|
| identity | `Name`, `World`, `Processes` |
| faults by hand | `PowerOff`, `PowerOn`, `Kill`, `Pause`, `Resume`, `Lose` |
| state | `Dead`, `Killed`, `Paused`, `Lost`, `Faulted`, `Timeline`, `Clock` |
| inspection | `Goroutines`, `Waiting`, `OpenFiles` |

**A Process** (`*dsttest.Process`):

| Group | Methods |
|---|---|
| identity | `Name`, `Host`, `World` |
| faults by hand | `Kill`, `Restart`, `Pause`, `Resume` |
| state | `Dead`, `Paused`, `LastExit` |
| inspection | `Goroutines`, `Waiting` |

**Host options:** `NeverCrash`, `RootDisk(mk)`, `Mount(dir, Disk(mk),
Named(name))`, `Device(name, mk)`, `Labels`. `DefaultDisk` and
`DefaultNetwork` (the built-in devices, with the run's draws) are for
wrapping.

**Configuration:** [`Options`](/reference/flags) (seeds, faults, phases,
exploration), `DefaultFaults()`, `ClockOptions`, `Point` (fault-point
overrides).

**Results:** `Report`, `Result` (with `NilWorlds`, `Devices`, and the
numbered faults `FaultLog` and `CallLog`), `Path` (with `ParsePath`, and
`Drop` and `DropCalls`, the fault events and call faults it leaves out:
`17~3,c2`, and `Swaps`, the [swap forks](/guides/time-travel#what-single-change-avoids-it):
`17/@4821="db/apply#12"`), `Fork`, `Swap`, `Divergence`, `Timeline` and its `Entry`s,
`Settings`, `Warning`, and the failure types `InvariantError`,
`FinalError`, `StuckError`, `DeadlockError`, `EscapeError`, `StallError`,
`PanicError`, `EndedError`, `MisuseError`, `LimitError`, `RaceError`
(also from [race detection](/guides/race)), `LeakError`, `LockOrderError`
(both from the [detectors](/guides/detectors)),
classified by `IsDeadlock` and `Signature`.

## `fault` and `faults`

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/fault)

`fault.Enable(names...)` makes the `Mix` for `Options.Faults`, and `Set`,
`Off`, `Limit` and `With` adjust it. `fault.Scheduled`, `PerCall` and
`Property` [declare a fault](/guides/custom-faults). `Together`, `Then`
and `Either` compose faults, and choosers such as `fault.Devices[T]` and
`fault.AnyService` pick their targets. `faults` holds [the built-in
faults](/reference/fault-model) and the families `faults.PowerLossEffects()`,
`faults.StrictPOSIX()`, `faults.Network()` and `faults.Gray()`.

## `device` and `sim`: components

[A simulated filesystem](/guides/devices) implements `device.Disk`: a
`dst.FS` plus `Crash`, `ProcessGone` and `StopFaults`. A simulated
network implements `device.Network` (`Attach`, `Block`, `Heal`,
`StopFaults`). Its `Attach` returns each host's `device.HostNet`: a
`dst.Net` plus `Crash` and `ProcessGone`, as a disk has. Every
[component](/guides/custom-devices) gets a `sim.Env`: its host's World,
seeded streams, timers (`After`), the faults (`Happens`, `Has`, `On`),
`CrashSelf`, markers and the log. Optional interfaces (`Filler`,
`Staller`, `Corrupter`, `LinkReporter`, `TimelineReporter`, `Describer`,
...) let faults and the report reach a device. `simdisk` and `simnet` are
the built-in devices. `devicetest.FS`, `Net`, `RealFS` and `RealNet`
check any implementation against the contract.

## `check`: oracles

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/dsttest/check)

- `NewHistory[In, Out](w)` records operations (`Invoke`, then `Return`,
  `Fail` or `Abandon`). `Linearizable(model, ops, opts)` checks them, and
  `KVModel()` is a key-value model.
- `NewPrefix(...)` checks crash recovery of an ordered commit log:
  `Invoke`, `Ack`, `Refused`, then `Recover` after a crash.
- `Value(key, id, size)` and `DecodeValue`: values that identify their
  writes.

## `dstbugs`

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/dst/dstbugs)

`Bug(name)` and `Fix(name)` are switches, on only in a `dstbugs`-tagged
build when named in `$DSTBUG` or `$DSTFIX`, and otherwise the constant
`false`. `Hits(name)` counts a switch's hits.

## Adapters

- `dsthttp` (`github.com/prince776/go-dst-kit/integration/dsthttp`):
  `Serve`, `ServeTLS`, `ListenAndServe`, `ListenAndServeTLS`, `Shutdown`,
  `Close`, `Client`, `DefaultClient`, `Transport`: `net/http` over the
  World's network, taking the program's own `*http.Server`,
  `*http.Client` and `*http.Transport` (the net/http calls in the real
  World). A `RoundTripper` of your own, such as one that adds a header or
  retries, is kept. Build it over `dsthttp.Transport(w, base)`: in a
  simulation, one that sends through an `*http.Transport` fails the run.
- `dstgrpc` (module `github.com/prince776/go-dst-kit/integration/dstgrpc`):
  `NewServer` and `NewClient` (taking grpc's own options: grpc's own
  calls in the real World), and interceptor options. Give interceptors
  with `dstgrpc.UnaryInterceptorOption` and its kin: grpc's own options
  for them are refused in a simulation.
