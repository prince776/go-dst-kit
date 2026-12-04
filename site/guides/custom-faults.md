# Your own faults

The built-in faults (package `faults`) cover hosts, processes, links,
disks, clocks and services. A test declares its own with the same API,
for a component of its own: an HSM that goes busy, a queue that drops a
message. First, how faults work; then how to write one.

## How faults work

### What a fault is

A **fault** is a named thing that can go wrong, declared with package
`fault`. Who decides it happens depends on its kind:

| Kind | Declared with | Who decides it happens | How it reaches the component | Built-in examples |
|---|---|---|---|---|
| **Scheduled** | `fault.Scheduled` | the runner, at times drawn per seed, on a target it picks | the runner calls the fault's action on the target | `host.power-loss`, `link.cut`, `disk.full` |
| **Per call** | `fault.PerCall` | the component, inside one of its own calls, at a rate drawn per seed | the component asks `env.Happens(f)` | `disk.errors.fsync`, `link.reset` |
| **Property** | `fault.Property` | the seed, once per target, for the whole run | the component asks `env.Has(f, key)` | `link.slow`, `disk.slow` |

The test decides which faults may happen (`Options.Faults`); each seed
decides whether each one is on and how often (the swarm). Every fault
gets the same treatment, built-in or yours: it fires only in the fault
phase, each firing is a marker (`fault: NAME`) in the coverage table,
and the failure report and timeline name it.

### Up and down: the simulation and a component

A component (a disk, the network, a named device like an HSM fake) and
the simulation talk both ways, through package `sim`:

```text
              ┌────────────────────────────────────────────┐
              │ the simulation: runner, fault injector,    │
              │ scheduler                                  │
              └───────┬───────────────────────────▲────────┘
  down: the simulation│calls the component        │up: the component asks
                      │                           │the simulation (sim.Env)
  lifecycle events:   │ Crash, Restart,           │ Happens(f), Has(f, key), On(f)
  sim.Crasher, ...    │ ProcessGone, Pause/Resume │ Rand, ConfigRand, After
  scheduled faults:   │ act(target, injection)    │ CrashSelf, Mark, Logf
              ┌───────▼───────────────────────────┴────────┐
              │ a component: your device, its fake, a disk │
              └────────────────────────────────────────────┘
```

- **Down.** The simulation calls the component when something happens
  to its host, through optional interfaces it may implement:
  `sim.Crasher` (power loss), `sim.Restarter` (power on),
  `sim.ProcessWatcher` (a process died) and `sim.Pauser` (the host froze
  or thawed). A scheduled fault also comes down: the runner calls your
  fault's action with the component as its target.
- **Up.** The component gets a `sim.Env` when it is made
  (`dsttest.Device(name, func(env sim.Env) T)`). Through it the component
  asks whether a per-call fault happens now (`Happens`), whether a
  property holds for it (`Has`), or whether a fault is on at all this run
  (`On`, to skip work). It also draws from the seed (`Rand`,
  `ConfigRand`), cuts its host's power from inside a call (`CrashSelf`),
  and reports (`Mark`, `Logf`).

A callback that comes down runs within the simulation's step, so it
must not block: it changes the component's state and may wake its
waiters. [Your own devices](/guides/custom-devices#_3-make-it-hear-its-host-the-lifecycle)
lists the lifecycle in order.

## A scheduled fault

`examples/systems/hsm`'s `hsm.fail` makes an HSM busy for a while, in 12
lines (`fault_test.go`):

<<< @/../examples/systems/hsm/fault_test.go#fail

Add it to the Mix:

<<< @/snippets/customdevices/devices_test.go#enable

Its parts:

| Part | Here | Choices |
|---|---|---|
| **Schedule** | `fault.Every(500ms, 2s)`: how often on average, drawn per seed | `fault.AtBoot()` fires as a host restarts |
| **Target** | `fault.Devices[*Fake]("")`: any device of that type (or one by name) | `fault.DevicesAtRest[T](name)` (also on down hosts, for faults such as corruption), `fault.AnyHost()`, `fault.AnyProcess()`, `fault.AnyService()`, links; `.Where(pred)` narrows any of them; `d.Host().Spared()` is true for a `NeverCrash` host |
| **Action** | sets `busy`, returns how to undo it | `inj.For(undo)` undoes after a duration from `fault.Lasting(lo, hi)`; `fault.Undo{}` for an instant fault such as corruption |
| **Strength** | none | `fault.Size(lo, hi)` gives each injection a size (`inj.Size()`): a grace period, a clock step, a delay |

Reach your component through `fault.As[T](d.Value())`, not a type
assertion: the device may be wrapped.

### Overlapping injections

One injection's undo must not end the effect of a second that hit the
same target meanwhile. The built-ins make the second a no-op with no
undo (a link already cut, a host already off). Do the same, or count
the effect:

<<< @/snippets/customdevices/devices_test.go#overlap

## A fault inside a call, or a property

Errors, lost packets and torn writes strike within a call. Declare them
with `fault.PerCall(name, fault.Chance(lo, hi))`, and in the component's
code ask `env.Happens(f)`: true at the drawn rate, during the fault
phase, in seeds where the fault is on. A property of the world (is this
link slow?) is `fault.Property`, asked with `env.Has(f, key)`.

## Proving it does something

A fault that never reaches the code proves nothing. Plant the bug it
should expose and check a sweep catches it, as the HSM example does,
and that coverage shows it firing (`fault: hsm.fail` in N seeds).
