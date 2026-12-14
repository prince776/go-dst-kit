# Bringing your own filesystem or network

Read this page if your code runs on, or you want to simulate, a
different filesystem or network. A host's disk and network are ordinary
**devices**. The built-in ones, `device/simdisk` and `device/simnet`,
use only the public `device` and `sim` packages, so a device of yours
can replace them in production, in simulation, or in both.

| You want | Use |
|---|---|
| Production code on your own filesystem or network | `realworld.Options{FS, Net}` |
| The built-in disk, plus something (metrics, quotas, encryption) | wrap `dsttest.DefaultDisk(env)` |
| A different storage model in simulation (object store, network filesystem) | your own `device.Disk` |
| A different network model | your own `device.Network` |
| Something else on the host (an HSM, a sensor) | a named device: [Your own devices](/guides/custom-devices) |

The rest of the World (the scheduler, time, goroutines, channels, locks
and randomness) can't be replaced, because it is what makes a run a
function of its seed.

## In production

Your `main` passes your own filesystem or network when it creates the
real World:

<<< @/snippets/devices/cmd/production/main.go#production

`w.FS()` and `w.Net()` then return exactly what you gave. So does every
file or socket the kit itself touches, such as the `dst` helpers,
`dsthttp`'s transport and listeners, and `dstgrpc`'s clients. A nil
field means the plain `os` or `net` package.

## In simulation: wrap the built-in disk

To add behaviour to the built-in disk while keeping its crash model and
faults, wrap it in the test's host declaration:

<<< @/snippets/devices/devices_test.go#wrap

`DefaultDisk(env)` is the host's usual disk, with this run's draws and
faults. Your wrapper sees every call, and crashes and faults are still
handled by the built-in disk. Give the wrapper an `Unwrap` method, like
this quota wrapper's:

<<< @/snippets/devices/disk.go#quota

The `dst` helpers (`LockFile`, `Link`, `Fdatasync`) and faults
(`disk.full`, `disk.stall`) find the inner disk through `Unwrap`. The
contract test at the end of this page catches a missing one.

## In simulation: replace the built-in device

For storage or a network that behaves differently, write a device of
your own. This table lists what each kind implements:

| A device | Implements | Required lifecycle | Optional |
|---|---|---|---|
| a disk | `device.Disk`: a `dst.FS` plus `Crash`, `ProcessGone`, `StopFaults` | `Crash` (power loss), `ProcessGone` (a process died) | `Restart`, `Pause`/`Resume`; `Filler` (`disk.full`), `Staller` (`disk.stall`), `Corrupter` (`disk.corrupt`), `OpenFileLister`, `Mounter` (a root disk holding mounts), `TimelineReporter`, `sim.Describer` (its draws on the failure report), `Releaser`; the rest are in package `device` |
| a network | `device.Network` (the fabric: `Attach`, `Block`, `Heal`, `StopFaults`), whose `Attach` returns each host's `device.HostNet` (a `dst.Net` plus `Crash` and `ProcessGone`) | on the `HostNet`, as a disk's | `Restart`, `Pause`/`Resume` on the `HostNet`; `LinkReporter`, `TimelineReporter`, `sim.Describer`, `Releaser` |

A device without an optional interface never gets that fault or event.
This is the skeleton of a disk:

<<< @/snippets/devices/disk.go#skeleton

It gets a `sim.Env`, the same as a named device does ([what each method
is for](/guides/custom-devices#_2-write-the-fake)), and follows the same
rules:

- **Never block outside the simulation.** Wait with `env.World()` (its
  `Sleep`, `Cond` and channels) or with `env.After`. Don't use `go`
  statements or a lock that can block, because only one simulated
  goroutine runs at a time.
- **Draw randomness only from `Env`.** Other randomness breaks replay.
- **Inject faults only through `Env`.** `Happens`, `Has` and `On` say no
  when the test didn't enable the fault, and `Happens` also says no once
  the fault phase is over. (A property that `Has` reports, such as a
  slow link, lasts the whole run.)

The escape detectors and the determinism check catch breaches of the
first two rules.

## Worked examples

### Example: an object store as a filesystem

`examples/systems/blobfs` simulates an object-store bucket mounted as a
filesystem with FUSE. Its rules differ from a disk's:

- Names are durable at once, because each create or rename is a request
  to the store.
- Data is durable at `Sync`, which uploads the whole file. Before that,
  a power loss loses the data, but a kill doesn't, because the page
  cache belongs to the host.
- A failed upload stays dirty, so the next `Sync` retries it.

Its lifecycle methods and its faults:

<<< @/../examples/systems/blobfs/blobfs.go#lifecycle

<<< @/../examples/systems/blobfs/blobfs.go#faults

The upload asks whether each fault happens now (`IgnoreFaults` and
`SwallowUploadError` are planted bugs):

<<< @/../examples/systems/blobfs/blobfs.go#inject

A test enables these faults with `Options.Faults.With(blobfs.Faults...)`
([Your own faults](/guides/custom-faults)). Otherwise none of them
happen.

### Example: a network of your own

`examples/systems/hubnet` replaces simnet. Every host is on one switch,
and connections are byte streams and nothing else. It imports only
`dst`, `device`, `sim` and `fault`. Its rules are its own:

- A `Write` never blocks, and arrives whole after the run's single
  latency.
- There are no datagrams: `ListenPacket` returns `errors.ErrUnsupported`.
- A port can flap, which resets a connection at both ends. This is its
  own fault.

A network is made of two types:

- The `device.Network` is the fabric. Hosts attach to it, links are cut
  and healed, and the run ends.
- `Attach` returns a `device.HostNet` for each host. It is the host's
  `dst.Net`, and it is also a component of the host, with the same
  lifecycle as a disk. It hears `Crash` when the host loses power, and
  `ProcessGone` when one of its processes dies, after the host's other
  components.

Two more methods are optional. A `Restart` method (`sim.Restarter`)
hears the host power on, and `Pause` and `Resume` (`sim.Pauser`) hear a
freeze of the whole host. The `sim.Host` that `Attach` received answers
the same questions on demand (`Up`, `Boots`, `Paused`), for a network
that only needs them when something arrives. hubnet reads `Paused` when
a dial or a segment reaches a host, and has a `Resume` method that
delivers what waited.

A wrapper around an attachment must have `Unwrap() any`, or forward the
optional methods itself. The runner finds those methods with `dst.As`,
so a wrapper that hides them cuts the inner attachment off from
power-ons and freezes. The two required methods can't be forgotten,
because the wrapper wouldn't compile without them.

hubnet's lifecycle:

<<< @/../examples/systems/hubnet/hubnet.go#lifecycle

Its fault is declared the same way as the built-in ones, and the
network asks about it where it would happen:

<<< @/../examples/systems/hubnet/hubnet.go#faults

<<< @/../examples/systems/hubnet/hubnet.go#inject

The runner drives `link.cut` itself, through `Block` and `Heal`. The
other built-in link faults (`link.reset`, `link.slow`, `link.lossy` and
the rest) are questions that simnet asks. Your network supports one by
asking the same question, such as `env.Happens(faults.LinkReset())`. A
fault it never asks about never happens on it, even when the test
enabled it.

Its connections are not `*net.TCPConn` values. Code under test reaches
their extra methods through the `dst` helpers, which find a method by
name on any connection:

<<< @/../examples/systems/hubnet/hubnet.go#helpers

A test puts it in place of simnet with `Options.Network`, and enables
its fault with `Options.Faults.With(hubnet.Faults...)`:

<<< @/../examples/systems/hubnet/hubnet_test.go#mount

## Reaching your device from a test

A check often needs the device itself, to read its counters or its
state. Every host's World has two devices that the test didn't name:
`root`, the host's root disk, and `net`, the run's network, each as its
factory returned it. `dst.Device` finds them the same way it finds a
named device, through wrappers too:

<<< @/../examples/systems/hubnet/hubnet_test.go#reach

The harness's own World, which a `Final` check gets, has `net` as well.
Don't keep the device in a variable that the factory sets.
`Options.Network`'s function isn't specific to one run, and when seeds
run at the same time in one process (on Windows, or with
`-dst.inprocess`), the runs would share it. A host can't have a device
of its own named `root` or `net`.

A fault of your own picks among these devices with `fault.Devices[T]`.
The network at each host is named `HOST/net`, and the root disk
`HOST/disk`.

## When a run ends

Goroutines that are still blocked when a run ends stay parked for good,
because Go can't stop a goroutine. A parked goroutine that holds your
device, or one of its files or sockets, keeps alive everything the
device reaches. To avoid that, implement `device.Releaser`: its
`Release()` method empties the device in place. blobfs's is in its
lifecycle above. Clear what a held handle reaches too, not only your
tables.

The runner calls `Release` once, when the run's result is complete, on
every device of every host and on the network. No simulated goroutine
runs after that, so `Release` needs no lock. Leave the device safe to
hold, even though nothing calls it afterwards. A run that the watchdog
aborted isn't released. simdisk and simnet are released through the
same interface.

## Under race detection

[Race detection](/guides/race) judges your device exactly as it judges
the built-in disk and network. Your device's code is **device code**: a
race between two of its own accesses is its business and dropped, and a
race between it and the program is reported. The kit marks device code
at the World's boundary, so your device needs no annotations. It must
keep five rules, or races are missed or invented:

1. **Start goroutines and timers through the World you were given**
   (`env.World().Go`, `env.After`, or `dst.AfterDone` inside a call).
   The kit knows them as yours only that way.
2. **Hand the program finished results.** A `DirEntry` whose `Info`
   reads the device later, or a `DirFS` that touches the device's state
   after the call returned, runs your code where the kit sees the
   program's. That reports races that aren't there.
3. **In `ReadFrom` and `WriteTo`, use the reader or writer you were
   handed.** The kit hands you one that runs the program's code as the
   program's. Don't reach around it for the program's own.
4. **Don't order your callers with a lock of your own.** A lock taken in
   every call orders one task's call before the next. Real I/O has no
   such edge, so the lock hides the races of the program around the
   calls. A simulated device needs no lock for that: calls never run at
   the same time. `devicetest.FS` and `devicetest.Net` check this in a
   `-race` build (`fs/race-between-calls`, `net/race-between-calls`).
5. **Call the program back only on the program's goroutine.** Deliver a
   notification on a channel the program reads, never from your own
   timer or goroutine. A callback run there is judged as device code,
   and its races are missed ([limits](/limits#race-detection)).

The same rules hold for a fake behind `dst.Call`: its operation is device
code too. A fake that calls a function of the program's inside its
operation runs it through `dst.Callback`
([Faking the services you call](/guides/fakes#under-race-detection)).

A device does not copy the program's buffers, and neither does the kit.
A device that keeps a buffer after the call returned, or hands out a
slice of its own state, races with the program's later use of it. That
race is real, and it is reported.

## Prove it behaves

A filesystem that misbehaves makes every simulation on it report wrong
results. `device/devicetest` runs the same contract suite that the
built-in devices pass. Run it in your device's tests:

<<< @/snippets/devices/devices_test.go#contract

The other suites:

- `devicetest.Net` does the same for a network. Two of its checks matter to
  [time-travel debugging](/guides/time-travel#who-woke-it-wakers-across-hosts):
  `net/addrs-pair` (an accepted connection's `RemoteAddr` is its dialer's
  `LocalAddr` and the reverse, as on the real network) is what lets the kit
  name the write that woke a read, and `net/addr-getters-quiet` (the address
  getters take no scheduling step) is what lets it ask each connection for
  its addresses once, in the run that writes a bundle.
- `devicetest.NetLifecycle` checks that a network handles what the
  runner tells it: partitions, power losses and kills.
- `devicetest.RealFS` and `devicetest.RealNet` check production
  implementations against the semantics of `os` and `net`.

A network may leave datagrams out. It says so by returning an error
that is `errors.ErrUnsupported` from `ListenPacket` and `Dial("udp")`.
The suite then skips each `udp/` check and logs `NAME: skipped, why`
with `t.Logf`. Any other error fails those checks. Streams aren't
optional. In the test of a network that does support datagrams, assert
that nothing was skipped. hubnet's test asserts the opposite: that
exactly the six datagram checks were skipped.
