# Bringing your own filesystem or network

You need this to run on, or simulate, a different filesystem or network.
A host's disk and network are ordinary **devices**, `device/simdisk` and
`device/simnet`, built only on the public `device` and `sim` packages.
Yours can replace them in production, simulation or both.

| You want | Use |
|---|---|
| Production code on your own filesystem or network | `realworld.Options{FS, Net}` |
| Ours, plus something (metrics, quotas, encryption) | wrap `dsttest.DefaultDisk(env)` |
| A different storage model in simulation (object store, network filesystem) | your own `device.Disk` |
| A different network model | your own `device.Network` |
| Something else on the host (an HSM, a sensor) | a named device: [Your own devices](/guides/custom-devices) |

The rest of the World (scheduler, time, goroutines, channels, locks,
randomness) stays closed: it makes a run a function of its seed.

## In production

<<< @/snippets/devices/disk.go#production

`w.FS()` and `w.Net()` are then exactly what you gave, and so is every
file or socket the library touches: `dst` helpers, `dsthttp`'s
transport and listeners, `dstgrpc`'s clients. A nil field means plain
`os` or `net`.

## In simulation: wrap ours

To add to our disk's crash model and faults:

<<< @/snippets/devices/devices_test.go#wrap

`DefaultDisk(env)` is the host's usual disk, with this run's draws and
faults. Your wrapper sees every call; crashes and faults stay ours. Give
it an `Unwrap`:

<<< @/snippets/devices/disk.go#quota

The dst helpers (`LockFile`, `Link`, `Fdatasync`) and faults
(`disk.full`, `disk.stall`) find the inner disk through it. The contract
test below catches a missing one.

## In simulation: replace ours

For storage that behaves differently, write a device: a `dst.FS` plus
three lifecycle calls.

<<< @/snippets/devices/disk.go#skeleton

It gets a `sim.Env`:

| From `Env` | For |
|---|---|
| `World()` | waiting, on the host's simulated World |
| `After(d, fn)` | a cheap timer, run inside the simulation's step |
| `Rand(label)`, `ConfigRand(label)` | seeded per-device streams, so two hosts' disks never correlate. `Rand` follows the run; `ConfigRand` is per-run properties (is this disk slow?) |
| `Happens(f)`, `Has(f, key)`, `On(f)` | faults: a per-call fault now, a property, a fault on this run. Never true for a fault the test didn't enable |
| `CrashSelf()` | power failing *inside* your call |
| `Caller()` | the calling process ("db1/sidecar") |
| `Logf`, `Mark`, `Misuse` | the event log; coverage markers (which also steer guided exploration); a hard failure when a caller does what the real system can't |

Optional interfaces let faults and the report reach it: `Filler` (full
disk), `Staller` (stops answering), `Corrupter` (silent corruption),
`OpenFileLister`, `Mounter` (a root disk holding mounts), `Describer`
(its draws on the failure report), `Releaser` (empties it when the run
ends, below). Without one, it never gets that fault.

### A worked example: an object store as a filesystem

`examples/systems/blobfs` is a FUSE-mounted bucket. Its rules aren't a disk's:

- Names are durable at once: each create or rename is a store request.
- Data is durable at `Sync`, which uploads the whole file. Before that, a
  power loss loses it; a kill doesn't (the page cache is the host's).
- A failed upload stays dirty, so the next `Sync` retries.


<<< @/../examples/systems/blobfs/blobfs.go#lifecycle

<<< @/../examples/systems/blobfs/blobfs.go#faults

The upload asks for them (`IgnoreFaults` and `SwallowUploadError` are
planted bugs):

<<< @/../examples/systems/blobfs/blobfs.go#inject

A test enables them with `Options.Faults.With(blobfs.Faults...)`
([Your own faults](/guides/custom-faults)); otherwise none happen.

### A worked example: a network of your own

`examples/systems/hubnet` replaces simnet: every host on one switch, connections
that are byte streams and nothing else. It imports only `dst`, `device`,
`sim` and `fault`. Its rules are its own:

- A `Write` never blocks, and arrives whole after the run's one latency.
- There are no datagrams: `ListenPacket` says `errors.ErrUnsupported`.
- A port can flap, resetting a connection at both ends (its own fault).

A network is two types. The `device.Network` is the fabric: hosts
attach, links are cut and healed, the run ends. What `Attach` returns
for a host is a `device.HostNet`: the host's `dst.Net`, and a component
of the host like its disk, with a disk's lifecycle. It hears `Crash`
when the host loses power and `ProcessGone` when one of its processes
dies, after the host's other components. Two more are optional: a
`Restart` method (`sim.Restarter`) hears power-ons, and `Pause` and
`Resume` (`sim.Pauser`) a freeze of the whole host. What `Attach` got,
the `sim.Host`, answers the same questions on demand (`Up`, `Boots`,
`Paused`), for a network that only needs them when something arrives:
hubnet reads `Paused` when a dial or a segment reaches a host, and has a
`Resume` to deliver what waited.

A wrapper around an attachment must have `Unwrap() any` (or forward the
optional methods itself): the runner finds them with `dst.As`, and a
wrapper that hides them cuts the inner attachment off from power-ons
and freezes. The two required methods can't be forgotten: the wrapper
wouldn't compile.

<<< @/../examples/systems/hubnet/hubnet.go#lifecycle

Its fault is declared as the built-in ones are, and asked about where it
would happen:

<<< @/../examples/systems/hubnet/hubnet.go#faults

<<< @/../examples/systems/hubnet/hubnet.go#inject

The runner drives `link.cut` itself, through `Block` and `Heal`. The
other built-in link faults (`link.reset`, `link.slow`, `link.lossy` and
the rest) are questions simnet asks. Your network honours one by asking
the same question (`env.Happens(faults.LinkReset())`), and a fault it
never asks about never happens on it, though the test enabled it.

Its connections are no `*net.TCPConn`. Code under test reaches their
extra methods through the `dst` helpers, which find a method by name on
any connection:

<<< @/../examples/systems/hubnet/hubnet.go#helpers

A test puts it in place of simnet with `Options.Network`, and enables
its fault with `Options.Faults.With(hubnet.Faults...)`:

<<< @/../examples/systems/hubnet/hubnet_test.go#mount

### Reaching your device from a test

A check often needs the device itself: its counters, its state. Every
host's World has two devices the test didn't name: `root`, the host's
root disk, and `net`, the run's network, each as its factory returned
it. `dst.Device` finds them as it finds a named device, through
wrappers too:

<<< @/../examples/systems/hubnet/hubnet_test.go#reach

The harness's own World (what a `Final` check gets) has `net` as well.
Don't keep the device in a variable the factory sets: `Options.Network`'s
function isn't the run's own, and with seeds running at once in one
process (Windows, `-dst.inprocess`) runs would share it. A host can't
have a device of its own named `root` or `net`.

A fault of your own chooses among them with `fault.Devices[T]`: the
network at each host is `HOST/net`, the root disk `HOST/disk`.

## The rules a device must keep

A device runs inside the simulation:

- **Never block outside the simulation.** Wait with `env.World()` (its
  `Sleep`, `Cond`, channels) or `env.After`. No `go` statements, and no
  lock that can block: one simulated goroutine runs at a time.
- **Draw only from `Env`.** Other randomness breaks replay.
- **Inject only through `Env`.** `Happens`, `Has` and `On` say no when
  the test didn't enable the fault, or the fault phase is over.

Escape detectors and determinism checks catch breaches of the first two.

## When a run ends

Goroutines still blocked when a run ends stay parked for good: Go can't
stop a goroutine. One that holds your device, or a file or socket of
it, keeps everything the device reaches. Implement `device.Releaser`:
`Release()` empties the device in place. blobfs's is in its lifecycle
above. Clear what a held handle reaches, too, not only your tables.

The runner calls `Release` once, when the run's result is complete, on
every device of every host and on the network. No simulated goroutine
runs again, so it needs no lock. Leave the device safe to hold: nothing
calls it afterwards. A run the watchdog aborted isn't released.
simdisk and simnet release through the same interface.

## Prove it behaves

A misbehaving filesystem makes every simulation on it lie.
`device/devicetest` runs the contract our built-ins pass:

<<< @/snippets/devices/devices_test.go#contract

`devicetest.Net` does the same for a network, and `NetLifecycle` holds
it to what the runner tells it (partitions, power losses, kills);
`RealFS` and `RealNet` check production implementations against `os` and
`net` semantics.

A network may leave datagrams out. It says so by returning an error
that is `errors.ErrUnsupported` from `ListenPacket` and `Dial("udp")`.
The suite then skips each `udp/` check and logs `NAME: skipped, why`
with `t.Logf`; any other error fails them. Streams aren't optional. In
the test of a network that does have datagrams, assert that nothing was
skipped. hubnet's test asserts the opposite: exactly the six datagram
checks.
