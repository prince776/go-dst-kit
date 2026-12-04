# Your own devices

You need this when a program uses something on its host besides the
disk and network (an HSM, a second disk, a GPU, a sensor). That's a
**named device**: the simulation gets a fake, production the real
client, and the program finds it by name.

Three steps: declare it, write its fake, and make the fake hear what
happens to its host. The example is `examples/systems/hsm`, a signing
service with an HSM fake of about 40 lines (`fake_test.go`).

## 1. Declare it

In the test, use `dsttest.Device`:

<<< @/snippets/customdevices/devices_test.go#host

In production, give the real World the real client:

<<< @/snippets/customdevices/devices_test.go#production

The program finds it either way:

<<< @/snippets/customdevices/devices_test.go#lookup

Two devices are there without being named: `root`, the host's root
disk, and `net`, the run's network (a test's handle on them; code under
test uses `w.FS()` and `w.Net()`). `Devices[T]` and `OnlyDevice[T]`
count them when they are a `T`.

If it's optional in production, use `LookupDevice`: `Device` panics on
a `realworld.Named` without it. All of a host's processes see its
devices.

A second disk is a mount: `dsttest.Mount(dir, dsttest.Disk(mk))`.
`dsttest.Named(name)` also names it, for `dst.Device` and
`fault.Devices`. To wrap the usual disk (with this run's faults), use
`dsttest.DefaultDisk(env)`.

## 2. Write the fake

The fake's constructor gets a `sim.Env`, its line up to the simulation
([how faults reach a component](/guides/custom-faults#up-and-down-the-simulation-and-a-component)):

| Method | For |
|---|---|
| `World()` | waiting, sleeping and its own goroutines and timers, on its host's clock |
| `Name()` | its name ("db1/hsm-a"), which namespaces its streams, markers and faults |
| `Caller()` | the calling process ("db1", "db1/sidecar"): who owns a session or lock |
| `After(d, fn)` | a callback after d of World time, within the step (no goroutine: only change state, wake waiters) |
| `Elapsed()` | true time since the run's start, for reports only; wait with `World()` |
| `Rand(label)`, `ConfigRand(label)` | seeded randomness: `Rand` follows the run (a fork reseeds it), `ConfigRand` is for properties fixed per run (is this device slow?) |
| `Happens`, `Has`, `On` | the faults: a per-call fault now, a property, a fault on this run. Never true for a fault the test didn't enable |
| `CrashSelf()` | lose the host's power mid-call (mid-write) |
| `Mark`, `Logf`, `Verbose` | coverage markers (which also steer guided exploration), the event log |
| `Misuse(msg)` | fail the run on what the real device can't do (a dead process's session used) |

Keep three rules, or runs stop replaying: wait only through `World()`
or `After` (no `go` statement, no lock that can block); draw randomness
only from `Rand` and `ConfigRand`; inject faults only through
`Happens`, `Has` and `On`.

The HSM fake keys sessions by `env.Caller()`:

<<< @/../examples/systems/hsm/fake_test.go#open

## 3. Make it hear its host: the lifecycle

A device implements package `sim`'s interfaces to hear of power losses
and process deaths. A host's components (disks included) are called **in
name order**, and its attachment to the network (a `device.HostNet`,
which hears the same calls) last:

| Event | What happens |
|---|---|
| power loss | every process stops; `Crash()` on each component. No `ProcessGone` |
| power on | `Restart()` on each component; then the processes boot |
| kill (or the end of a termination) | `ProcessGone(p)` on each component; no `Crash` |
| freeze (`host.pause`: the whole host, kernel included) | every process stops running; `Pause()` on each component that is a `sim.Pauser` |
| thaw | `Resume()` on each; then the processes run on. A power loss during a freeze sends `Crash` and no `Resume` |

`Crash` and `ProcessGone` are required of a disk and of a network
attachment; `Restart`, `Pause` and `Resume` are optional, for any
component. A paused *process* (`process.pause`) is no event: its kernel
runs. Package `sim`'s doc has the whole table, with what each event
means in a kernel.

Each runs once per event, within the step: no blocking, only state
changes and waking waiters. The HSM, like a real one, drops a dead
process's sessions, and all of them at a power loss:

<<< @/../examples/systems/hsm/fake_test.go#lifecycle

So the planted bug, reusing a session ID across restarts, fails: after a
kill, the ID belongs to no one.

## When a run ends

The runner calls `Release()` on a device that has one
(`device.Releaser`). It empties the device for good, so goroutines left
parked holding it keep only a shell
([When a run ends](/guides/devices#when-a-run-ends)).

## Wrappers keep what they wrap

A wrapper (logging, metrics, encryption) with `Unwrap() any` keeps what
it wraps: faults and helpers use `dst.As[T]`, which looks through it.
The example's wal disk logger has only `OpenFile` and `Unwrap`, and
`LockFile` and `disk.stall` still work:

<<< @/../examples/systems/hsm/hsm_test.go#logged

As with `errors.As`, the **outermost** implementation wins: a wrapper
with its own `Crash` or `Stall` gets the call and must pass it inward.

## Faults on your device

Faults target a device by name or type: see
[your own faults](./custom-faults).
