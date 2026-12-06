# API at a glance

The packages, each with one job, and the names you'll use.
[pkg.go.dev](https://pkg.go.dev/github.com/prince776/go-dst-kit)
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
| `integration/x/errgroup`, `integration/x/rate`, `integration/x/dstslog` | World versions of `errgroup`, `rate.Limiter` and a `slog` handler (their own module, experimental) |

The core module has no dependencies and needs Go 1.25. What's stable:
[Compatibility](/reference/compatibility).

## `dst`: the World

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/dst)

What your code calls; it mirrors the standard library.

**The World** (`*dst.World`):

| Group | Methods |
|---|---|
| goroutines | `Go`, `GoNamed`, `Yield`, `Gosched` |
| time | `Now`, `Since`, `Until`, `Sleep`, `After`, `AfterFunc`, `NewTimer`, `NewTicker`, `Tick` |
| randomness | `Rand`, `MathRand` |
| I/O | `FS`, `Net` |
| the host | `GOMAXPROCS`, `NumCPU`, `Hostname`, `Getenv` and the rest of the environment, `Exit` |

Also `dst.Simulated(w)`, `dst.ProcessName(w)`, and the testing aids
`dst.Buggify(w, name)` and `dst.Logf(w, format, ...)`.

**Channels and select:** `MakeChan[T]`, `Chan[T]` (`Send`, `Recv`,
`TrySend`, `TryRecv`, `Close`, `All`), `Select` with `OnRecv`, `OnSend`,
`OnDone`, `Default`; `Select2` and `Select3` for hot paths; `Done(ctx)`.

**Synchronization:** `Mutex`, `RWMutex`, `WaitGroup`, `Once`, `Cond`,
`Pool`, `OnceFunc`, `OnceValue`, `OnceValues`. Zero values work.

**Contexts:** `WithCancel`, `WithTimeout`, `WithDeadline`, their `Cause`
variants, `AfterDone`. `WithWorld(ctx, w)` makes a context carry the
World, and `FromContext(ctx)` reads it back: for code handed a
`context.Context` everywhere instead of a World (a context the kit makes
with a World carries it in a simulation; see
[Migrating](/guides/migrating#code-that-passes-a-context-context-everywhere)).

**Files** (`FS`, `File`): the `os` operations as methods of `w.FS()`, plus
`ReadFile`, `WriteFile`, `SyncDir`, `Truncate`, `Link`, `LockFile`,
`Walk`, `WalkDir`, `Glob`, `MkdirTemp`, `CreateTemp`, `DirFS`; `Getwd`
and `Abs` (`os.Getwd` and `filepath.Abs` in production; on a simulated
disk the working directory is its root, `"."`, and `Abs` cleans a name
without making it absolute).

**Network** (`Net`): `Listen`, `Dial`, `DialContext`, `ListenPacket`;
`DialTimeout`, `Pipe`, `NetPipe`.

**Fault points:** `Call`, `Do`, `Inject`, `Step`, `Errors`,
`ErrInjected`, `ErrStopped`.

**Named devices:** `Device[T](w, name)`, `LookupDevice[T]`, `Devices[T]`;
`As[T]` finds a capability through a wrapper's `Unwrap`.

**Signals:** `NotifyContext(w, ctx, signals...)`: SIGTERM from a
`process.terminate` in a simulation, `signal.NotifyContext` in production.

**Nil Worlds:** `Or(w)` is `w`, or if nil the World the code runs on,
reported inside a simulation
([Migrating](/guides/migrating#if-you-re-a-library)). `Current()` returns
the goroutine's World, a last resort.

## `realworld`

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/realworld)

`realworld.New(Options)` makes a real World: the standard library behind
one branch. `Options.FS` and `Options.Net` swap in [your own filesystem or
network](/guides/devices), `Options.Devices` adds [named
devices](/guides/custom-devices), `Options.Process` names the program.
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
| checks | `Always`, `Final`, `Sometimes`, `Fail`, `Failf` |
| coverage | `Mark`, `Count` |
| what the faults did | `Timeline`, `Quiet`, `Link`, `Phase`, `Elapsed`, `Seed` |
| this run's settings | `Settings`, `FaultSettings`, `On`, `Rate` |
| driving faults by hand | `Partition`, `Heal` |
| failure semantics | `OnLoss`, `OnCorrupt`, `OnPanic` |
| workload variety | `Feature` |
| guidance signals | `State`, `Progress` |
| logging and notes | `Logf`, `Summary`, `Note` (read back with `NotesOf`, `SumNotes`) |

**A Host** (`*dsttest.Host`): `Name`, `World`, `Processes`; `Crash`,
`Kill`, `Restart`, `Pause`, `Resume`, `Lose`; `Dead`, `Killed`, `Paused`,
`Lost`, `Faulted`; `Timeline`, `Clock`; `Goroutines`, `Waiting`,
`OpenFiles`.

**A Process** (`*dsttest.Process`): `Name`, `Host`, `World`; `Kill`,
`Restart`, `Pause`, `Resume`; `Dead`, `Paused`; `Goroutines`, `Waiting`.

**Host options:** `NeverCrash`, `RootDisk(mk)`, `Mount(dir, Disk(mk),
Named(name))`, `Device(name, mk)`, `Labels`. `DefaultDisk` and
`DefaultNetwork` (the built-in devices, with the run's draws) are for wrapping.

**Configuration:** [`Options`](/reference/flags) (seeds, faults, phases,
exploration), `DefaultFaults()`, `ClockOptions`, `Point` (fault-point
overrides).

**Results:** `Report`, `Result` (with `NilWorlds` and `Devices`), `Path`
(with `ParsePath`), `Fork`, `Divergence`, `Timeline` and its `Entry`s,
`Settings`, `Warning`, and the failure types `InvariantError`,
`FinalError`, `StuckError`, `DeadlockError`, `EscapeError`, `StallError`,
`PanicError`, `EndedError`, `MisuseError`, `LimitError`, `RaceError`,
classified by `IsDeadlock` and `Signature`.

## `fault` and `faults`

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/fault)

`fault.Enable(names...)` makes the `Mix` for `Options.Faults`; `Set`,
`Off`, `Limit` and `With` adjust it. `fault.Scheduled`, `PerCall` and
`Property` [declare a fault](/guides/custom-faults); `Together`, `Then`
and `Either` compose them; choosers such as `fault.Devices[T]` and
`fault.AnyService` pick targets. `faults` holds [the built-in
faults](/reference/fault-model) and the families `faults.PowerLossEffects()`,
`faults.StrictPOSIX()`, `faults.Network()` and `faults.Gray()`.

## `device` and `sim`: components

[A simulated filesystem](/guides/devices) implements `device.Disk` (a
`dst.FS` plus `Crash`, `ProcessGone`, `StopFaults`); a network,
`device.Network` (`Attach`, `Block`, `Heal`, `StopFaults`), whose
`Attach` returns each host's `device.HostNet` (a `dst.Net` plus `Crash`
and `ProcessGone`, as a disk has). Every
[component](/guides/custom-devices) gets a `sim.Env`: its host's World,
seeded streams, timers (`After`), the faults (`Happens`, `Has`, `On`),
`CrashSelf`, markers and the log. Optional interfaces (`Filler`,
`Staller`, `Corrupter`, `LinkReporter`, `TimelineReporter`, `Describer`,
...) let faults and the report reach a device. `simdisk` and `simnet` are
the built-in devices; `devicetest.FS`, `Net`, `RealFS` and `RealNet` check any
implementation.

## `check`: oracles

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/dsttest/check)

- `NewHistory[In, Out](w)` records operations (`Invoke`, then `Return`,
  `Fail` or `Abandon`); `Linearizable(model, ops, opts)` checks them;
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

- `dsthttp` (`github.com/prince776/go-dst-kit/integration/dsthttp`): `Serve`, `ListenAndServe`, `Client`, `DefaultClient`,
  `Transport`: `net/http` over the World's network.
- `dstgrpc` (module `github.com/prince776/go-dst-kit/integration/dstgrpc`):
  `NewServerExact`, `NewClientExact`, and interceptor options.
