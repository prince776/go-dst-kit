# Your own devices

Read this page when your program uses something on its host besides the
disk and the network, for example:

- a hardware security module (HSM);
- a second disk;
- a GPU or a sensor.

Each of these is a **named device**. In a simulation the program gets a
fake, and in production it gets the real client. Either way, the
program finds the device by name through its World.

There are three steps: declare the device, write its fake, and make the
fake hear what happens to its host. The example is `examples/systems/hsm`,
a signing service with an HSM fake of about 40 lines, in its
`fake_test.go`.

## 1. Declare it

In the test, attach the fake to a host with `dsttest.Device`:

<<< @/snippets/customdevices/devices_test.go#host

In production, your `main` gives the real World the real client:

<<< @/snippets/customdevices/devices_test.go#production

The program's code finds the device the same way in both cases:

<<< @/snippets/customdevices/devices_test.go#lookup

Two devices are present without being named: `root`, the host's root
disk, and `net`, the run's network. They give a test a handle on these
devices. Code under test uses `w.FS()` and `w.Net()` instead.
`Devices[T]` and `OnlyDevice[T]` include them when they are a `T`.

If the device is optional in production, look it up with
`LookupDevice`. `Device` panics when the real World's `realworld.Named`
doesn't have it. All of a host's processes see the host's devices.

A second disk is a mount: `dsttest.Mount(dir, dsttest.Disk(mk))`.
`dsttest.Named(name)` also gives it a name, for `dst.Device` and
`fault.Devices`. To wrap the usual disk with this run's faults, use
`dsttest.DefaultDisk(env)`.

## 2. Write the fake

The fake's constructor gets a `sim.Env`, which is how the fake talks to
the simulation ([how faults reach a
component](/guides/custom-faults#up-and-down-the-simulation-and-a-component)).
Its methods:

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

Follow three rules, or runs stop replaying:

- Wait only through `World()` or `After`. Don't use a `go` statement or
  a lock that can block.
- Draw randomness only from `Rand` and `ConfigRand`.
- Inject faults only through `Happens`, `Has` and `On`.

The HSM fake keys its sessions by `env.Caller()`, the process that
opened them:

<<< @/../examples/systems/hsm/fake_test.go#open

## 3. Make it hear its host: the lifecycle

A device implements package `sim`'s interfaces to hear about power
losses and process deaths. A host's components, disks included, are
called **in name order**. The host's attachment to the network (a
`device.HostNet`, which hears the same calls) is called last:

| Event | What happens |
|---|---|
| power loss | every process stops; `Crash()` on each component. No `ProcessGone` |
| power on | `Restart()` on each component; then the processes boot |
| kill (or the end of a termination) | `ProcessGone(p)` on each component; no `Crash` |
| freeze (`host.pause`: the whole host, kernel included) | every process stops running; `Pause()` on each component that is a `sim.Pauser` |
| thaw | `Resume()` on each; then the processes run on. A power loss during a freeze sends `Crash` and no `Resume` |

A disk and a network attachment must implement `Crash` and
`ProcessGone`. `Restart`, `Pause` and `Resume` are optional, for any
component. A paused *process* (`process.pause`) is not an event for
devices, because its host's kernel keeps running. Package `sim`'s
documentation has the whole table, with what each event means in a
kernel.

Each method runs once per event, inside the current step. It must not
block, and should only change state and wake waiters. Like a real HSM,
the fake drops a dead process's sessions, and drops all of them at a
power loss:

<<< @/../examples/systems/hsm/fake_test.go#lifecycle

So the planted bug, which reuses a session ID across restarts, fails:
after a kill, the ID belongs to no one.

## Resources your device hands out

The World's own handles (files, connections, listeners) are tracked for free by the [leak detectors](/guides/leaks), in a fake or a device as anywhere else. A resource your own code hands out (a blob reader, a transaction, a lease, a session) is tracked only if it calls `dst.Opened` ([Your own resources](/guides/leaks#your-own-resources-fakes-and-devices)).

## Under race detection

[Race detection](/guides/race) judges a named device like the disk and
the network: its code is device code, and races inside it are dropped.
The program reaches a named device by calling its methods directly, with
no World call in between, so the kit tells its code by its package: code
in the package of a run's device is device code. Two consequences:

- **Keep the device in a package of its own.** A device declared in the
  package under test stays the program's code, and its internal races
  are reported.
- **Keep the program out of the device's package.** Program code there is
  judged as the device's, and its races are dropped.

The [device rules](/guides/devices#under-race-detection) apply, and a
fake behind `dst.Call` follows them too.

## When a run ends

At the end of a run, the runner calls `Release()` on each device that
has one (`device.Releaser`). It empties the device for good, so
goroutines left parked holding the device keep only an empty shell
([When a run ends](/guides/devices#when-a-run-ends)).

## Wrappers keep what they wrap

A wrapper, such as one for logging, metrics or encryption, keeps the
abilities of what it wraps if it has an `Unwrap() any` method. Faults
and helpers use `dst.As[T]`, which looks through it. In the example, a
logging wrapper of its `wal` disk has only `OpenFile` and `Unwrap`, and
`LockFile` and `disk.stall` still work:

<<< @/../examples/systems/hsm/hsm_test.go#logged

As with `errors.As`, the **outermost** implementation wins. A wrapper
with its own `Crash` or `Stall` method gets the call, and must pass it
on to what it wraps.

## Faults on your device

Faults target a device by its name or its type. See [Your own
faults](/guides/custom-faults).
