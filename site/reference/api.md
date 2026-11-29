# API at a glance

The library is a handful of packages, each with one job. This page is a
map: what each package is for, and the names you'll actually use. The
full documentation of every identifier is on
[pkg.go.dev](https://pkg.go.dev/github.com/prince776/go-dst-kit).

| Package | For |
|---|---|
| [`dst`](#dst-the-world) | the World, and everything your code uses from it |
| [`realworld`](#realworld) | the production World |
| [`dsttest`](#dsttest-the-runner) | the test runner: seeds, machines, faults, checks, replay |
| [`check`](#check-oracles) | oracles: linearizability, crash-recovery prefixes, self-identifying values |
| [`dstbugs`](#dstbugs) | switches for planted bugs and candidate fixes |
| [`device`](#device-simulated-devices), `device/simdisk`, `device/simnet`, `device/devicetest` | the interface a simulated filesystem or network implements; our two; the contract suites |
| [`dsthttp`](#adapters), [`dstgrpc`](#adapters) | `net/http` and gRPC over the World (`dstgrpc` is its own module) |
| [`experimental/shrink`](/internals/shrinking) | shrinking a failing run; no compatibility promise |

The core module has no dependencies and needs Go 1.25.

## `dst`: the World

What your code holds and calls. It mirrors the standard library, so most
names are the ones you know.

**The World** (`*dst.World`):

| Group | Methods |
|---|---|
| goroutines | `Go`, `GoNamed`, `Yield`, `Gosched` |
| time | `Now`, `Since`, `Until`, `Sleep`, `After`, `AfterFunc`, `NewTimer`, `NewTicker`, `Tick` |
| randomness | `Rand`, `MathRand` |
| I/O | `FS`, `Net` |
| the machine | `GOMAXPROCS`, `NumCPU`, `Simulated` |
| testing aids | `Buggify`, `Logf` |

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

**Fault points:** `Call`, `Do`, `Inject`, `Errors`, `ErrInjected`.

**Nil Worlds:** `Or(w)` is `w`, or when it's nil the World the code runs on,
reported inside a simulation; see [Migrating](/guides/migrating#if-you-re-a-library).
`Current()` returns the calling goroutine's World, a last resort.

## `realworld`

`realworld.New(Options)` makes a real World: each call is the standard
library behind one branch. `Options.FS` and `Options.Net` swap in your own
filesystem or network ([Your own filesystem or network](/guides/devices)). `realworld.Default()` is one real World for the
whole process, for libraries whose callers pass none.

## `dsttest`: the runner

**Running:**

| Function | Does |
|---|---|
| `Run(t, opts, setup)` | the usual entry point: sweeps seeds as a test, prints replay commands, honours the `-dst.*` flags |
| `Sweep(opts, setup)` | the same, returning a `Report` instead of failing a test |
| `Explore(opts, setup)` | [guided exploration](/guides/guided-exploration) |
| `RunSeed`, `RunPath` | one seed or one path, returning its `Result` |
| `Plants(t, opts, setup, plants)` | [proves each check catches its planted bug](/guides/proving-checks) |

**The Harness** (`*dsttest.Harness`), given to the setup function:

| Group | Methods |
|---|---|
| the system | `Machine`, `Machines`, `Go`, `World` |
| checks | `Always`, `Final`, `Fail`, `Failf` |
| coverage | `Sometimes`, `Expect`, `Count` |
| what the faults did | `Cut`, `Link`, `Phase`, `Elapsed`, `Swarm`, `Seed` |
| driving faults by hand | `Partition`, `Heal` |
| failure semantics | `OnLoss`, `OnCorrupt`, `OnPanic` |
| workload variety | `Feature` |
| guidance signals | `State`, `Progress` |
| logging | `Logf` |

**A Machine** (`*dsttest.Machine`): `Name`, `World`; `Crash`, `Kill`,
`Restart`, `Pause`, `Resume`, `Lose`; `Dead`, `Killed`, `Paused`, `Lost`,
`Slow`; `Downtime`, `Pauses`, `DiskStalls`, `Clock`; `Goroutines`,
`Waiting`, `OpenFiles`. Machine options: `NeverCrash`, `Mount(dir)`, `WithDisk`, `WithMount`.
`DefaultDisk` and `DefaultNetwork` are ours, with the seed's draws, for
wrapping.

**Configuration:** `Options` (seeds, faults, phases, exploration; see
[Flags and options](/reference/flags)), `Faults` and `AllFaults`,
`ClockOptions`, `Point` (fault-point overrides).

**Results:** `Report`, `Result` (with `NilWorlds` and `Devices`), `Path` (with `ParsePath`), `Fork`,
`Divergence`, `Swarm`, and the failure types `InvariantError`,
`FinalError`, `StuckError`. `IsDeadlock` and `Signature` help classify
failures.

## `device`: simulated devices

`Disk` (a `dst.FS` plus `Crash` and `StopFaults`) and `Network` (`Attach`,
`Crash`, `Block`, `Heal`, `StopFaults`) are what a simulated filesystem or
network implements. `Env` and `NetEnv` are what the simulation gives them:
seeded streams, true time, wait queues, timers, the enabled fault classes,
markers. Optional interfaces (`Filler`, `Staller`, `Corrupter`,
`CutReporter`, `LinkReporter`, `Describer`, …) let the nemesis and the
report reach a device. `simdisk.New(env, opts)` and `simnet.New(env, opts)`
are ours; `devicetest.FS`, `Net`, `RealFS` and `RealNet` check any
implementation. See [Your own filesystem or network](/guides/devices).

## `check`: oracles

- `NewHistory[In, Out](w)` records client operations (`Invoke`, then
  `Return`, `Fail` or `Abandon`); `Linearizable(model, ops, opts)` checks
  them; `KVModel()` is a key-value model.
- `NewPrefix(...)` checks crash recovery for an ordered commit log:
  `Invoke`, `Ack`, `Refused`, then `Recover` after a crash.
- `Value(key, id, size)` and `DecodeValue` make values that identify
  their writes.

## `dstbugs`

`Bug(name)` and `Fix(name)` are switches, on only in a build with the
`dstbugs` tag and only when named in `$DSTBUG` or `$DSTFIX`. Everywhere
else they're the constant `false`. `Hits(name)` counts how often a switch
was reached.

## Adapters

- `dsthttp`: `Serve`, `ListenAndServe`, `Client`, `DefaultClient`, `Transport`, for
  `net/http` servers and clients over the World's network.
- `dstgrpc` (module `github.com/prince776/go-dst-kit/dstgrpc`):
  `NewServerExact`, `NewClientExact`, and interceptor options.
