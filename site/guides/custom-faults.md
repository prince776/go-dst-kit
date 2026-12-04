# Your own faults

The built-in faults (package `faults`) cover hosts, processes, links,
disks, clocks and services. Declare your own the same way. `examples/systems/hsm`'s `hsm.fail` makes an HSM busy for a while, in
12 lines (`fault_test.go`):

<<< @/../examples/systems/hsm/fault_test.go#fail

Add it to the Mix:

<<< @/snippets/customdevices/devices_test.go#enable

Like a built-in, it's off in some seeds, its settings are drawn per seed
(swarm testing), and the report's timeline and coverage name it.

## The parts

- **Schedule.** `fault.Every(lo, hi)` draws per seed how often, on
  average, it strikes in the fault phase; `fault.AtBoot()` strikes as a
  host restarts.
- **Target.** `fault.Devices[T](name)` (by name, or `""` for any),
  `fault.DevicesAtRest[T](name)` (also on down hosts, for faults such as
  corruption), `fault.AnyHost()`, `fault.AnyProcess()`,
  `fault.AnyService()`, and links. `.Where(pred)` narrows any of them;
  `d.Host().Spared()` is true for a `NeverCrash` host.
- **Action.** Returns how to undo it: `inj.For(undo)` after a duration
  from `fault.Lasting(lo, hi)`, or `fault.Undo{}` for an instant fault
  such as corruption.
- **Strength.** `fault.Size(lo, hi)` gives each injection a size
  (`inj.Size()`): a grace period, a clock step, a delay.

Reach your fake through `fault.As[T](d.Value())`, not a type assertion:
the device may be wrapped.

## Overlapping injections

One injection's undo must not end the effect of a second that hit the
same target meanwhile. The built-ins make the second a no-op with no
undo (a link already cut, a host already off). Do the same, or count
the effect:

<<< @/snippets/customdevices/devices_test.go#overlap

## Faults inside a call

Errors, lost packets and torn writes strike within a call. Declare them
with `fault.PerCall(name, fault.Chance(lo, hi))`; in the device's code,
`env.Happens(f)` is true at the drawn rate, during the fault phase, in
seeds where the fault is on. Properties of the world (is this link
slow?) are `fault.Property`, asked with `env.Has(f, key)`.

## Proving it does something

A fault that never reaches the code proves nothing. Plant the bug it
should expose and check a sweep catches it, as the HSM example does,
and that coverage shows it firing (`hsm.fail` in N seeds).
