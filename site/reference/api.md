# API at a glance

The library is a handful of packages, each with one job. This page is a
map: what each package is for, and the names you'll actually use. The
full documentation of every identifier is on
[pkg.go.dev](https://pkg.go.dev/github.com/prince776/go-dst-kit): each
package's documentation opens with what it's for and which part to use,
and has runnable examples of its main types and functions.

| Package | For |
|---|---|
| [`dst`](#dst-the-world) | the World, and everything your code uses from it |
| [`realworld`](#realworld) | the production World |
| [`dsttest`](#dsttest-the-runner) | the test runner: seeds, hosts, processes, services, checks, replay |
| [`fault`](#fault-and-faults), `faults` | declaring faults and enabling them; the built-in ones |
| [`sim`](#device-and-sim-components) | what the simulation gives a component (a disk, a network, a named device), and the lifecycle calls it gets |
| [`check`](#check-oracles) | oracles: linearizability, crash-recovery prefixes, self-identifying values |
| [`dstbugs`](#dstbugs) | switches for planted bugs and candidate fixes |
| [`device`](#device-and-sim-components), `device/simdisk`, `device/simnet`, `device/devicetest` | the interface a simulated filesystem or network implements; our two; the contract suites |
| [`dsthttp`](#adapters), [`dstgrpc`](#adapters) | `net/http` and gRPC over the World (`dstgrpc` is its own module) |
| [`experimental/shrink`](/internals/shrinking) | shrinking a failing run; no compatibility promise |
| `contrib/errgroup`, `contrib/rate`, `contrib/dstslog` | World versions of `errgroup`, `rate.Limiter` and a `slog` handler (their own module, experimental) |

What is stable and what may change is on [Compatibility](/reference/compatibility).

The core module has no dependencies and needs Go 1.25.

## `dst`: the World

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/dst)

What your code holds and calls. It mirrors the standard library, so most
names are the ones you know.

**The World** (`*dst.World`):

| Group | Methods |
|---|---|
| goroutines | `Go`, `GoNamed`, `Yield`, `Gosched` |
| time | `Now`, `Since`, `Until`, `Sleep`, `After`, `AfterFunc`, `NewTimer`, `NewTicker`, `Tick` |
| randomness | `Rand`, `MathRand` |
| I/O | `FS`, `Net` |
| the host | `GOMAXPROCS`, `NumCPU`, `Hostname`, `Getenv` and the rest of the environment, `Exit` |

Functions of a World: `dst.Simulated(w)`, `dst.ProcessName(w)`, and the
testing aids `dst.Buggify(w, name)` and `dst.Logf(w, format, ...)`.

**Channels and select:** `MakeChan[T]`, `Chan[T]` (`Send`, `Recv`,
`TrySend`, `TryRecv`, `Close`, `All`), `Select` with `OnRecv`, `OnSend`,
`OnDone`, `Default`; `Select2` and `Select3` for hot paths; `Done(ctx)`.

**Synchronization:** `Mutex`, `RWMutex`, `WaitGroup`, `Once`, `Cond`,
`Pool`, `OnceFunc`, `OnceValue`, `OnceValues`. Zero values work.

**Contexts:** `WithCancel`, `WithTimeout`, `WithDeadline`, their `Cause`
variants, `AfterDone`.

**Files** (`FS`, `File`): the `os` operations as methods of `w.FS()`, plus
`ReadFile`, `WriteFile`, `SyncDir`, `Truncate`, `Link`, `LockFile`,
`Walk`, `WalkDir`, `Glob`, `MkdirTemp`, `CreateTemp`, `DirFS`.

**Network** (`Net`): `Listen`, `Dial`, `DialContext`, `ListenPacket`;
`DialTimeout`, `Pipe`, `NetPipe`.

**Fault points:** `Call`, `Do`, `Inject`, `Step`, `Errors`,
`ErrInjected`, `ErrStopped`.

**Named devices:** `Device[T](w, name)`, `LookupDevice[T]`, `Devices[T]`;
`As[T]` finds a capability through a wrapper's `Unwrap`.

**Signals:** `NotifyContext(w, ctx, signals...)`: SIGTERM from a
`process.terminate` in a simulation, `signal.NotifyContext` in production.

**Nil Worlds:** `Or(w)` is `w`, or when it's nil the World the code runs on,
reported inside a simulation; see [Migrating](/guides/migrating#if-you-re-a-library).
`Current()` returns the calling goroutine's World, a last resort.

## `realworld`

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/realworld)

`realworld.New(Options)` makes a real World: each call is the standard
library behind one branch. `Options.FS` and `Options.Net` swap in your own
filesystem or network ([Your own filesystem or network](/guides/devices)),
`Options.Devices` gives named devices ([Your own
devices](/guides/custom-devices)), and `Options.Process` names the program. `realworld.Default()` is one real World for the
whole process, for libraries whose callers pass none.

## `dsttest`: the runner

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/dsttest)

**Running:**

| Function | Does |
|---|---|
| `Run(t, opts, setup)` | the usual entry point: sweeps seeds as a test, prints replay commands, honours the `-dst.*` flags |
| `Sweep(t, opts, setup)` | the same, returning a `Report` to assert on instead of failing the test |
| `Explore(t, opts, setup)` | [guided exploration](/guides/guided-exploration) |
| `RunSeed`, `RunPath` | one seed or one path, returning its `Result` |
| `Plants(t, opts, setup, plants)` | [shows each check catches its planted bug](/guides/proving-checks) |

**The Harness** (`*dsttest.Harness`), given to the setup function:

| Group | Methods |
|---|---|
| the system | `Host`, `Hosts`, `Process`, `Service`, `Go`, `World` |
| checks | `Always`, `Final`, `Fail`, `Failf` |
| coverage | `Sometimes`, `Expect`, `Count` |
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
`OpenFiles`. **A Process** (`*dsttest.Process`): `Name`, `Host`, `World`;
`Kill`, `Restart`, `Pause`, `Resume`; `Dead`, `Paused`; `Goroutines`,
`Waiting`. Host options: `NeverCrash`, `RootDisk(mk)`, `Mount(dir, Disk(mk),
Named(name))`, `Device(name, mk)`, `Labels`. `DefaultDisk` and
`DefaultNetwork` are ours, with the run's draws, for wrapping.

**Configuration:** `Options` (seeds, faults, phases, exploration; see
[Flags and options](/reference/flags)), `DefaultFaults()`, `ClockOptions`,
`Point` (fault-point overrides).

**Results:** `Report`, `Result` (with `NilWorlds` and `Devices`), `Path`
(with `ParsePath`), `Fork`, `Divergence`, `Timeline` and its `Entry`s,
`Settings`, and the failure types `InvariantError`, `FinalError`,
`StuckError`, `DeadlockError`, `EscapeError`, `StallError`,
`PanicError`, `EndedError`, `MisuseError`, `LimitError`, `RaceError` (and
the `Warning`s a sweep reports). `IsDeadlock` and `Signature` help classify failures.

## `fault` and `faults`

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/fault)

`fault.Enable(names...)` makes the `Mix` a test puts in
`Options.Faults`; `Set`, `Off`, `Limit` and `With` adjust it.
`fault.Scheduled`, `PerCall` and `Property` declare a fault;
`Together`, `Then` and `Either` compose them; choosers such as
`fault.Devices[T]` and `fault.AnyService` pick targets. Package `faults`
holds the built-in faults and the families `faults.Disk()`,
`faults.Network()` and `faults.Gray()`. See [Your own
faults](/guides/custom-faults) and [the fault model](/reference/fault-model).

## `device` and `sim`: components

`device.Disk` (a `dst.FS` plus `Crash`, `ProcessGone` and `StopFaults`)
and `device.Network` (`Attach`, `HostDown`, `ProcessGone`, ...) are what a
simulated filesystem or network implements. `sim.Env` is what the
simulation gives every component: its host's World, seeded streams,
timers (`After`), the faults (`Happens`, `Has`, `On`), `CrashSelf`,
markers and the log. Optional interfaces (`Filler`, `Staller`,
`Corrupter`, `LinkReporter`, `TimelineReporter`, `Describer`, ...) let the
faults and the report reach a device. `simdisk` and `simnet` are ours;
`devicetest.FS`, `Net`, `RealFS` and `RealNet` check any implementation.
See [Your own filesystem or network](/guides/devices) and [Your own
devices](/guides/custom-devices).

## `check`: oracles

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/check)

- `NewHistory[In, Out](w)` records client operations (`Invoke`, then
  `Return`, `Fail` or `Abandon`); `Linearizable(model, ops, opts)` checks
  them; `KVModel()` is a key-value model.
- `NewPrefix(...)` checks crash recovery for an ordered commit log:
  `Invoke`, `Ack`, `Refused`, then `Recover` after a crash.
- `Value(key, id, size)` and `DecodeValue` make values that identify
  their writes.

## `dstbugs`

[godoc](https://pkg.go.dev/github.com/prince776/go-dst-kit/dstbugs)

`Bug(name)` and `Fix(name)` are switches, on only in a build with the
`dstbugs` tag and only when named in `$DSTBUG` or `$DSTFIX`. Everywhere
else they're the constant `false`. `Hits(name)` counts how often a switch
was reached.

## Adapters

- `dsthttp`: `Serve`, `ListenAndServe`, `Client`, `DefaultClient`, `Transport`, for
  `net/http` servers and clients over the World's network.
- `dstgrpc` (module `github.com/prince776/go-dst-kit/dstgrpc`):
  `NewServerExact`, `NewClientExact`, and interceptor options.
