---
name: write-device-or-fault
description: Give a go-dst-kit simulation a component of your own - a disk (device.Disk), a network (device.Network and its per-host device.HostNet), a named device such as an HSM, or a wrapper of the built-ins - that keeps the lifecycle, passes the contract suites and stays reachable through wrappers; and declare a fault of your own through package fault and prove it does something.
---

# Write a device or a fault

A simulation is only as true as its components. A disk that forgets
fsync semantics, or a network that keeps a dead process's sockets, makes
every test on it lie, so a component of your own must keep the same
contract as the built-ins (`device/simdisk`, `device/simnet`), which use
nothing you can't. Pages named below are under `$KIT/site/`, where
`KIT=$(go list -m -f '{{.Dir}}' github.com/prince776/go-dst-kit)`.
Read `go doc github.com/prince776/go-dst-kit/sim` first: its lifecycle
table is the contract.

## Choose what you need

| You want | Write | Plug it in |
|---|---|---|
| more behaviour on our disk (quota, encryption, logging) | a wrapper of `dsttest.DefaultDisk(env)` with `Unwrap` | `dsttest.RootDisk(mk)`, or `dsttest.Mount(dir, dsttest.Disk(mk))` |
| storage that behaves differently (an object store as a filesystem) | a `device.Disk` | the same |
| a different network (one switch, no datagrams) | a `device.Network` whose `Attach` returns a `device.HostNet` per host | `Options.Network` |
| hardware or a service on the host (an HSM, a GPU) | a named device: any type, with the `sim` interfaces it needs | `dsttest.Device(name, mk)`; production: `realworld.Options.Devices` |
| a new way things go wrong | a fault: `fault.Scheduled`, `fault.PerCall` or `fault.Property` | `fault.Enable(...).With(yourFault)` |

Worked examples, each a few hundred lines: `examples/systems/blobfs`
(a disk kept in an object store), `examples/systems/hubnet` (a network of
one switch, without datagrams), `examples/systems/hsm` (a named device
with a fault of its own, a second process and a service).

## A component, step by step

1. **Take only what `sim.Env` gives.** The constructor gets a `sim.Env`:
   wait with `env.World()` (its `Sleep`, `dst.Cond`, channels) or
   `env.After`; draw from `env.Rand(label)` (per run) and
   `env.ConfigRand(label)` (per-run properties); ask about faults with
   `env.Happens`, `env.Has`, `env.On`; report with `env.Mark`,
   `env.Logf`, and `env.Misuse` for what the real thing can't do. No `go`
   statements, no lock that can block, no other randomness: one simulated
   goroutine runs at a time, and anything else breaks replay. The
   escape detectors and the determinism check catch breaches.

2. **Keep the lifecycle.** A host's components hear, in name order, its
   network attachment last:

   | Event | Call | Disk | HostNet | Named device |
   |---|---|---|---|---|
   | power loss | `Crash()` | required | required | if it holds state |
   | power on | `Restart()` (`sim.Restarter`) | optional | optional | optional |
   | process death, host up | `ProcessGone(p)` | required | required | if it holds per-process state |
   | whole-host freeze / thaw | `Pause()` / `Resume()` (`sim.Pauser`) | optional | optional | optional |

   - `Crash`: keep only what your rules made durable; sockets vanish
     sending nothing; nothing of this boot reaches the next. No
     `ProcessGone` follows a power loss: `Crash` covers it.
   - `ProcessGone`: release the process's handles and locks; its sockets
     close as a kernel closes them (what was written is sent, then a FIN).
   - A freeze stops the kernel too: a frozen host answers nothing until
     it resumes. A paused *process* (`process.pause`) is no event: its
     kernel still answers. A fabric that needs to know reads
     `sim.Host`'s `Paused()` when something arrives.
   - Each call runs once per event, inside the simulation's step: change
     state and wake waiters, never block.
   - `StopFaults()` (a Disk and a Network): the fault phase ended; inject
     nothing more, but what is broken stays broken.

3. **Let go at the run's end.** Goroutines still blocked when a run ends
   stay parked for good and keep whatever they reach. Implement
   `device.Releaser`: `Release()` empties the device in place (tables
   and what a held handle reaches), needs no lock, and must leave it safe
   to hold.

4. **Wrap with `Unwrap`.** The runner and the dst helpers find optional
   interfaces (`sim.Restarter`, `sim.Pauser`, `device.Staller`, file
   locks) with `dst.As`, which follows `Unwrap`. A struct that embeds an
   interface (`device.HostNet`, `device.Disk`) promotes only that
   interface's methods: the wrapped value's `Restart`, `Pause` or `Stall`
   are hidden, and the fault or lifecycle call silently never arrives.
   Give every wrapper `Unwrap() any` (a disk may use `Unwrap() dst.FS`).
   The outermost implementation wins: a wrapper with its own `Crash`
   must pass it inward.

5. **Prove it behaves.** Run the contract suites, which hold a component
   to the `os` and `net` packages' semantics and the runner's side of its
   contract:

   ```go complete
   package lognet_test

   import (
   	"net"
   	"testing"

   	"github.com/prince776/go-dst-kit/device"
   	"github.com/prince776/go-dst-kit/device/devicetest"
   	"github.com/prince776/go-dst-kit/dsttest"
   	"github.com/prince776/go-dst-kit/sim"
   )

   // network is ours with every dial counted.
   type network struct {
   	device.Network
   	env sim.Env
   }

   func (n network) Attach(h sim.Host) device.HostNet {
   	return hostNet{HostNet: n.Network.Attach(h), env: n.env}
   }
   func (n network) Unwrap() any { return n.Network }

   type hostNet struct {
   	device.HostNet // promotes dst.Net, Crash, ProcessGone: not Restart, Pause
   	env            sim.Env
   }

   func (h hostNet) Dial(network, addr string) (net.Conn, error) {
   	h.env.Mark("dial")
   	return h.HostNet.Dial(network, addr)
   }

   // Unwrap lets the runner reach the wrapped attachment's Restart and Pause.
   func (h hostNet) Unwrap() any { return h.HostNet }

   func TestNetwork(t *testing.T) {
   	mk := func(env sim.Env) device.Network { return network{dsttest.DefaultNetwork(env), env} }
   	devicetest.Net(t, mk)
   	devicetest.NetLifecycle(t, mk)
   }
   ```

   A disk runs `devicetest.FS`; production implementations run
   `devicetest.RealFS` and `devicetest.RealNet`. A network without
   datagrams says so with an error that `errors.Is(err,
   errors.ErrUnsupported)` from `ListenPacket` and `Dial("udp", ...)`:
   the `udp/` checks then skip, each logged once. Assert the skip count
   in your test (zero if you do have datagrams). Streams are not
   optional. What a crash may lose is your own rule, which no suite can
   know: test it with a simulation (blobfs's `TestSyncedSurvives`).

6. **Reach it from a test.** `dst.Device[T](w, name)` finds a World's
   device as a `T`, through its wrappers. Besides named devices, every
   simulated World has `"root"` (its host's root disk) and `"net"` (the
   run's network), as your factory returned them: from a check,
   `dst.Device[*mydisk.FS](m.World(), "root")`. Code under test keeps
   using `w.FS()` and `w.Net()`. A fault targets them as `"HOST/disk"`
   and `"HOST/net"`.

## A fault, step by step

1. **Pick its kind.** `fault.Scheduled` strikes now and then (a busy HSM,
   a stall): `fault.Every(lo, hi)` how often, `fault.Lasting(lo, hi)` how
   long, a chooser for what (`fault.Devices[T](name)`, `fault.AnyHost()`,
   ...). `fault.PerCall` strikes inside a call: the device asks
   `env.Happens(f)`. `fault.Property` is a per-run property (this link is
   slow): `env.Has(f, key)`.
2. **Act through `fault.As`.** Reach your device with
   `fault.As[T](d.Value())`, never a type assertion: it may be wrapped.
   Return how to undo it (`inj.For(undo)`), or `fault.Undo{}` for an
   instant fault.
3. **Handle overlaps.** A second injection on a target already faulted
   must not have its undo end the first's effect: make it a no-op with
   no undo, or count the effect.
4. **Enable it** with `fault.Enable(...).With(yourFault)`. Like a
   built-in it is off in some seeds, its settings are drawn per seed, and
   the report names it.
5. **Prove it does something.** Coverage must show `fault: NAME` firing,
   and a plant of the bug it exists to expose must fail a sweep with it
   on and pass with it off (skill `write-plant`). A fault no sweep feels
   is noise.

## Read when

- Writing a disk or network, wrapping ours, the contract suites: `$KIT/site/guides/devices.md` (/guides/devices)
- Named devices, `sim.Env`, the lifecycle, wrappers: `$KIT/site/guides/custom-devices.md` (/guides/custom-devices)
- Declaring a fault, targets, overlaps, proving it: `$KIT/site/guides/custom-faults.md` (/guides/custom-faults)
- What the built-in disk and network promise: `$KIT/site/internals/disk.md` (/internals/disk) and `$KIT/site/internals/network.md` (/internals/network)
- How the built-ins are checked against reality: `$KIT/site/internals/models.md` (/internals/models)
