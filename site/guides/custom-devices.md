# Your own devices

You need this when a program on a host talks to something besides its
disk and network, such as an HSM, a second disk or a sensor, and the
test needs a fake of it.

A host in a simulation has a clock, disks, a network address and its
processes. Anything else the program talks to on that host (a
hardware security module, a second disk, a GPU, a sensor) is a **named
device**: you give the simulation a fake of it, production gives the real
client, and the program finds it by name.

The worked example is `examples/hsm`: a signing service whose HSM is a
fake of about 40 lines of code (`fake_test.go`).

## Declaring one

In the test, give the host the device with `dsttest.Device`:

<<< @/snippets/customdevices/devices_test.go#host

In production, hand the real client to the real World:

<<< @/snippets/customdevices/devices_test.go#production

The program reaches it the same way in both:

<<< @/snippets/customdevices/devices_test.go#lookup

Use `LookupDevice` on a production path where the device is optional: a
`realworld.Named` that lacks it would make `Device` panic at run time.
A host's processes all see the host's devices.

A second disk is a mount: `dsttest.Mount(dir, dsttest.Disk(mk))` puts
the host's files under `dir` on the disk `mk` makes, and
`dsttest.Named(name)` makes it a named device too, which the program
finds with `dst.Device` and `fault.Devices` targets by name.
`dsttest.DefaultDisk(env)` is the disk the simulation would have made
(with this run's disk faults), for a wrapper to wrap.

## The fake: `sim.Env`

The constructor gets a `sim.Env`, the device's view of the simulation:

| Method | For |
|---|---|
| `World()` | the device's own goroutines and timers, if it needs any |
| `Caller()` | the process calling into it now ("db1", "db1/sidecar"): who owns a session or a lock |
| `After(d, fn)` | a callback d from now on the World's clock, within the step (no goroutine; it may only change state and wake waiters) |
| `Now()` | true time since the run's start, for the device's reports only: it waits with `World()` |
| `Rand(label)`, `ConfigRand(label)` | randomness from the seed |
| `Happens`, `Has`, `On` | ask about the faults the run turned on |
| `CrashSelf()` | lose the host's power from inside a call (power failing mid-write) |
| `Mark`, `Logf`, `Verbose` | coverage markers and the event log |
| `Misuse(msg)` | fail the run when code does what the real device can't (a dead process's session used) |

The HSM fake keeps its sessions by `env.Caller()`, so it knows whose they
are:

<<< @/../examples/hsm/fake_test.go#open

## The lifecycle

A device hears of power losses and process deaths by implementing the
interfaces in package `sim`. The simulation calls each of a host's
components (its disks included) **in name order**, in this order:

| Event | What happens |
|---|---|
| power loss | every process stops; `Crash()` on each component; then the network hears of it. No `ProcessGone`. |
| power on | `Restart()` on each component; then the processes boot |
| kill (or the end of a termination) | `ProcessGone(p)` on each component; no `Crash` |

Each callback is called once per event, within the simulation's step: it
must not block. It changes the device's state and may wake waiters.

What a real device does on each is what the fake should do. The HSM
drops a dead process's sessions, and all of them at a power loss:

<<< @/../examples/hsm/fake_test.go#lifecycle

That is what makes the example's planted bug (a service that keeps its
session ID across restarts) fail: after a kill, the ID it reuses belongs
to no one.

## Wrappers keep what they wrap

A wrapper (logging, metrics, encryption) around a disk or device keeps
the wrapped one's capabilities if it has an `Unwrap() any` method:
`dst.As[T]` finds a `T` through it, and the simulation's faults and
helpers use `As`. The example's wal disk is wrapped by a logger that
implements nothing but `OpenFile` and `Unwrap`, and keeps `LockFile` and
`disk.stall` working:

<<< @/../examples/hsm/hsm_test.go#logged

The walk stops at the **outermost** implementation, as `errors.As` does:
a wrapper that implements an interface itself (a `Crash`, a `Stall`)
gets the call, and is responsible for passing it inward.

## Faults on your device

A fault can target a device by name or by type: see
[your own faults](./custom-faults).
