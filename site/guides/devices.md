# Bringing your own filesystem or network

You need this when your production code runs on a filesystem or network
of your own, or a test should model storage or a network differently
from the built-in disk and network.

The disk and network every simulated host gets aren't special. They're
two **devices**, `device/simdisk` and `device/simnet`, built only on the
public `device` and `sim` packages, and you can use your own instead: in
production, in simulation, or both.

| You want | Use |
|---|---|
| Production code on your own filesystem or network | `realworld.Options{FS, Net}` |
| Ours, with something added (metrics, quotas, encryption) | wrap `dsttest.DefaultDisk(env)` |
| A different storage model in simulation (an object store, a network filesystem) | your own `device.Disk` |
| A different network model | your own `device.Network` |
| Something else on the host (an HSM, a sensor) | a named device: [Your own devices](/guides/custom-devices) |

The rest of the World (the scheduler, time, goroutines, channels, locks,
randomness) stays closed. Those are what make a run a function of its
seed, and nothing needs a different implementation of them.

## In production

<<< @/snippets/devices/disk.go#production

`w.FS()` and `w.Net()` are then exactly what you gave, and everything in
the library that touches files or sockets goes through them: the `dst`
helpers, `dsthttp`'s transport and listeners, `dstgrpc`'s clients. Leave a
field nil for the `os` or `net` package.

## In simulation: wrap ours

Most of the time you want our disk's crash model and faults, plus
something of yours on top. Wrap it:

<<< @/snippets/devices/devices_test.go#wrap

`DefaultDisk(env)` is the disk the host would have had, with this run's
draws and disk faults. Your wrapper sees every call, and the crashes and
faults stay ours. Give the wrapper an `Unwrap`:

<<< @/snippets/devices/disk.go#quota

Without it, the wrapper hides what the disk underneath can do. The dst
helpers (`LockFile`, `Link`, `Fdatasync`) and the faults (`disk.full`,
`disk.stall`) find those capabilities through `Unwrap`. The contract test
below fails on a wrapper that forgot it.

## In simulation: replace ours

When your storage really behaves differently, write a device. A disk is a
`dst.FS` plus three lifecycle calls:

<<< @/snippets/devices/disk.go#skeleton

It gets a `sim.Env` from the simulation:

| From `Env` | For |
|---|---|
| `World()` | waiting: the World of the device's host, so its sleeps and conditions are simulated |
| `After(d, fn)` | a cheap timer for the device's own events, run inside the simulation's step |
| `Rand(label)`, `ConfigRand(label)` | randomness from the seed, in streams named per device, so two hosts' disks never correlate. `Rand` follows the run; `ConfigRand` is for per-run properties (is this disk slow?) |
| `Happens(f)`, `Has(f, key)`, `On(f)` | faults: whether a per-call fault happens in this call, a property holds, a fault is on in this run. A fault the test didn't enable never happens |
| `CrashSelf()` | the power failing *inside* one of your calls |
| `Caller()` | which process is calling ("db1/sidecar") |
| `Logf`, `Mark`, `Misuse` | the event log; coverage markers, which also steer guided exploration; a hard failure when a caller does what the real system can't |

Optional interfaces let the faults and the report reach your device:
`Filler` (a full disk), `Staller` (a disk that stops answering),
`Corrupter` (silent corruption), `OpenFileLister`, `Mounter` (a root disk
that holds mounts), and `Describer`, which puts the run's draws for your
device on the failure report. A device without one never gets that
fault.

### A worked example: an object store as a filesystem

`examples/blobfs` is a filesystem kept in an object store, the kind a
FUSE mount of a bucket gives. Its rules aren't a disk's:

- Names are durable at once, because each create or rename is a request
  to the store.
- A file's data is durable at `Sync`, which uploads the whole file. Until
  then a power loss loses it; a kill doesn't, because the page cache is
  the host's.
- A failed upload leaves the data dirty, so the next `Sync` retries it.

Its lifecycle is a few lines:

<<< @/../examples/blobfs/blobfs.go#lifecycle

It declares its own faults the way the built-in ones are declared:

<<< @/../examples/blobfs/blobfs.go#faults

and asks for them inside its upload (the `IgnoreFaults` and
`SwallowUploadError` branches are the example's planted bugs):

<<< @/../examples/blobfs/blobfs.go#inject

A test enables them with `Options.Faults.With(blobfs.Faults...)`. With
faults off, the device injects nothing. More on declaring faults is in
[Your own faults](/guides/custom-faults).

## The rules a device must keep

A device runs inside the simulation, so it must not make the simulation
lie:

- **Never block outside the simulation.** Wait with the World from
  `env.World()` (its `Sleep`, `Cond`, channels), or schedule with
  `env.After`. Don't start goroutines of your own with `go`, and don't
  use a lock that can block: only one simulated goroutine runs at a time.
- **Draw only from `Env`.** Randomness from anywhere else breaks replay.
- **Inject only through `Env`.** `Happens`, `Has` and `On` say no when
  the test didn't enable the fault, or the fault phase is over.

The runner's escape detectors and determinism checks catch a device that
breaks the first two, the way they catch any other escape.

## Prove it behaves

A custom filesystem that doesn't behave like a filesystem makes every
simulation on it lie. `device/devicetest` runs the same contract our
built-ins pass:

<<< @/snippets/devices/devices_test.go#contract

`devicetest.Net` does the same for a network, and `RealFS` and `RealNet`
check production implementations against `os` and `net` semantics.
