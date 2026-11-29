# Bringing your own filesystem or network

The disk and network every simulated machine gets aren't special. They're
two **devices**, `device/simdisk` and `device/simnet`, built only on the
public `device` package, and you can use your own instead: in production,
in simulation, or both.

| You want | Use |
|---|---|
| Production code on your own filesystem or network | `realworld.Options{FS, Net}` |
| Ours, with something added (metrics, quotas, encryption) | wrap `dsttest.DefaultDisk(env)` |
| A different storage model in simulation (an object store, a network filesystem) | your own `device.Disk` |
| A different network model | your own `device.Network` |

The rest of the World (the scheduler, time, goroutines, channels, locks,
randomness) stays closed. Those are what make a run a function of its
seed, and nothing needs a different implementation of them.

## In production

```go
w := realworld.New(realworld.Options{FS: companyfs.New(), Net: myNet})
```

`w.FS()` and `w.Net()` are then exactly what you gave, and everything in
the library that touches files or sockets goes through them: the `dst`
helpers, `dsthttp`'s transport and listeners, `dstgrpc`'s clients. Leave a
field nil for the `os` or `net` package.

## In simulation: wrap ours

Most of the time you want our disk's crash model and faults, plus
something of yours on top. Wrap it:

```go
h.Machine("db", start, dsttest.WithDisk(func(env device.Env) device.Disk {
	return withQuota(dsttest.DefaultDisk(env), 10<<30)
}))
```

`DefaultDisk(env)` is the disk the machine would have had, with this
seed's draws. Your wrapper sees every call, and the crashes and faults
stay ours.

## In simulation: replace ours

When your storage really behaves differently, write a device. A disk is a
`dst.FS` plus two lifecycle calls:

```go
type Disk interface {
	dst.FS
	Crash(kind CrashKind) // the machine went down: PowerLoss or Kill. You decide what survives.
	StopFaults()          // the fault phase ended: stop injecting
}
```

and it gets an `Env` from the simulation:

| From `Env` | For |
|---|---|
| `Rand(label)`, `ConfigRand(label)` | randomness from the seed, in streams named per device so two machines' disks never correlate. `Rand` follows the run; `ConfigRand` is for per-seed properties (is this disk slow?) and doesn't change at a fork |
| `Faults()` | which fault classes the test enabled. Inject a fault only when its class is on: a test with no faults gets none |
| `Now`, `Sleep`, `Yield`, `At`, `NewWaiter` | true time, latency, scheduling points, timers, and wait queues |
| `PowerLoss()` | power failing *inside* one of your calls |
| `Self()` | the machine: its name, whether it's up, its clock |
| `Logf`, `Mark` | the event log, and coverage markers, which also steer guided exploration |

Optional interfaces let the nemesis and the report reach your device:
`Filler` (a full disk), `Staller` (a disk that stops answering),
`Corrupter` (silent corruption), `OpenFileLister`, `Mounter` (a root disk
that holds mounts), and `Describer`, which puts the seed's draws for your
device on the failure report's line. A device without one simply never
gets that fault.

### A worked example: an object store as a filesystem

`examples/blobfs` is a filesystem kept in an object store, the kind a
FUSE mount of a bucket gives. Its rules aren't a disk's:

- Names are durable at once, because each create or rename is a request
  to the store.
- A file's data is durable at `Sync`, which uploads the whole file. Until
  then a power loss loses it; a kill doesn't, because the page cache is
  the host's.
- A failed upload leaves the data dirty, so the next `Sync` retries it.

Its crash is a few lines:

```go
func (f *FS) Crash(kind device.CrashKind) {
	f.gen++ // every open handle is stale now
	if kind == device.Kill {
		return // the page cache is the host's
	}
	for name, ino := range f.bucket {
		ino.data = slices.Clone(ino.durable) // each file is what its last upload left
	}
}
```

and its faults follow the test's classes and the seed:

```go
on := f.env.Faults()
if on.Has("DiskErrors") {
	f.errProb = 0.001 + 0.004*f.env.ConfigRand("rates").Float64()
}
```

With faults off it injects nothing and draws nothing. Its planted bug, a
`Sync` that swallows a failed upload, is found by guided exploration
forking from its own marker "blobfs: an upload failed", in about 280
runs against about 670 for plain sweeps.

## The rules a device must keep

A device runs inside the simulation, so it must not make the simulation
lie:

- **Never block outside `Env`.** Wait with a `Waiter` or `Sleep`, schedule
  with `At`, and never start a goroutine or use a lock that can block.
  You don't need locks at all: only one simulated goroutine runs at a
  time.
- **Check, then park, with no scheduling point between.** Look at your
  condition and call `Park` immediately; anything in between can miss the
  wake-up.
- **Draw only from `Env`.** Randomness from anywhere else breaks replay.
- **Honour `Faults()`.**

The runner's determinism checks catch a device that breaks the first
three, the way they catch any other escape.

## Prove it behaves

A custom filesystem that doesn't behave like a filesystem makes every
simulation on it lie. `device/devicetest` runs the same contract our
built-ins pass:

```go
func TestMyDisk(t *testing.T) {
	devicetest.FS(t, func(env device.Env) device.Disk { return mydisk.New(env) })
}
```

`devicetest.Net` does the same for a network, and `RealFS` and `RealNet`
check production implementations against `os` and `net` semantics.
