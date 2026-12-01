# Your own faults

The built-in faults (package `faults`) cover hosts, processes, links,
disks, clocks and services. A test adds its own the same way they are
declared: a name, a schedule, a choice of target, and what to do. The
example is `examples/hsm`'s `hsm.fail`: an HSM busy for a while, in 12
lines of code (`fault_test.go`).

```go
var Fail = fault.Scheduled("hsm.fail", fault.Every(500*time.Millisecond, 2*time.Second),
	fault.Devices[*Fake](""),
	func(d fault.Device, inj *fault.Injection) fault.Undo {
		f, _ := fault.As[*Fake](d.Value())
		f.busy = true
		return inj.For(func() { f.busy = false })
	}, fault.Lasting(10*time.Millisecond, 500*time.Millisecond))
```

Turn it on with the built-ins, by adding it to the Mix:

```go
Faults: fault.Enable("process.terminate", "host.power-loss", "link.cut").With(Fail)
```

Like a built-in, it is off in some seeds and its settings are drawn per
seed from the ranges given (swarm testing), and the report's timeline and
coverage name it.

## The parts

- **Schedule.** `fault.Every(lo, hi)` draws, per seed, how often it
  strikes (on average) within the fault phase; `fault.AtBoot()` strikes
  as a host restarts.
- **Target.** A chooser picks what it strikes each time:
  `fault.Devices[T](name)` (devices that are a `T`, by name or `""` for
  any), `fault.DevicesAtRest[T](name)` (the same, on hosts that are down
  too: for faults on what a device holds at rest, such as corruption),
  `fault.AnyHost()`, `fault.AnyProcess()`, `fault.AnyService()`, and links.
  `.Where(pred)` narrows any of them; `d.Host().Spared()` is true for a
  host the test marked `NeverCrash`.
- **Action.** The function does it and returns how to undo it.
  `inj.For(undo)` undoes it after a duration drawn from
  `fault.Lasting(lo, hi)`; `fault.Undo{}` is a fault with no lasting
  effect (an instant: a corruption).
- **Strength.** `fault.Size(lo, hi)` gives each injection a size
  (`inj.Size()`): a grace period, a clock step, a delay.

Reach your fake through `fault.As[T](d.Value())`, as here, not a type
assertion: the device may be behind a wrapper.

## Overlapping injections

Two injections may pick the same target while the first still lasts.
The first one's undo must not end the second's effect. The built-ins
refuse the second: an action on a target already in that state does
nothing and returns no undo (a link already cut, a host already off, a
process already paused). Do the same in yours, or count the effect:

```go
func(d fault.Device, inj *fault.Injection) fault.Undo {
	f, _ := fault.As[*Fake](d.Value())
	if f.busy {
		return fault.Undo{} // already failing: this one does nothing
	}
	f.busy = true
	return inj.For(func() { f.busy = false })
}
```

## Faults inside a call

Some faults strike within a call rather than on a schedule: an error, a
lost packet, a torn write. Declare them with `fault.PerCall(name,
fault.Chance(lo, hi))` and ask in the device's code:
`env.Happens(f)` is true at the drawn rate, while the fault phase lasts
and only in seeds where the fault is on. Properties of the world (is
this link slow?) are `fault.Property`, asked with `env.Has(f, key)`.

## Proving it does something

A fault that never reaches the code under test passes every seed for the
wrong reason. Plant the bug it should expose and check a sweep catches
it, as the HSM example does for its other faults, and check the coverage
table shows the fault firing (`hsm.fail` in N seeds).
