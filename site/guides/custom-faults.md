# Your own faults

The built-in faults (package `faults`) cover hosts, processes, links,
disks, clocks and services. A test can declare its own faults with the
same API, for a component of its own. For example:

- an HSM that goes busy for a while;
- a queue that drops a message.

This page first explains how faults work, then shows how to write one.

## How faults work

### What a fault is

A **fault** is a named thing that can go wrong, declared with package
`fault`. There are three kinds, and they differ in who decides that the
fault happens:

| Kind | Declared with | Who decides it happens | How it reaches the component | Built-in examples |
|---|---|---|---|---|
| **Scheduled** | `fault.Scheduled` | the runner, at times drawn per seed, on a target it picks | the runner calls the fault's action on the target | `host.power-loss`, `link.cut`, `disk.full` |
| **Per call** | `fault.PerCall` | the component, inside one of its own calls, at a rate drawn per seed | the component asks `env.Happens(f)` | `disk.errors.fsync`, `link.reset` |
| **Property** | `fault.Property` | the seed, once per target, for the whole run | the component asks `env.Has(f, key)` | `link.slow`, `disk.slow` |

The test decides which faults may happen (`Options.Faults`). Each seed
then decides whether each fault is on, and how often it fires (this is
the swarm). Built-in faults and yours are treated the same way:

- A scheduled or per-call fault fires only in the fault phase. A
  property holds for the whole run, recovery included.
- Each firing is counted as a marker, `fault: NAME`, in the coverage
  table.
- The failure report and the timeline name it.

### Up and down: the simulation and a component

A *component* is anything the simulation drives on a host: a disk, the
network, or a named device such as a fake HSM. A component and the
simulation talk to each other in both directions, through package
`sim`:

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

A callback that comes down runs inside the simulation's current step,
so it must not block. It should only change the component's state, and
it may wake goroutines waiting on the component. [Your own
devices](/guides/custom-devices#_3-make-it-hear-its-host-the-lifecycle)
lists the lifecycle in order.

## A scheduled fault

The HSM example declares a scheduled fault, `hsm.fail`, that makes its
fake HSM busy for a while. It takes nine lines, in the example's test file
`examples/systems/hsm/fault_test.go`:

<<< @/../examples/systems/hsm/fault_test.go#fail

The test then enables it next to the built-in faults, in its
`Options.Faults` mix:

<<< @/snippets/customdevices/devices_test.go#enable

A scheduled fault has these parts:

| Part | Here | Choices |
|---|---|---|
| **Schedule** | `fault.Every(500ms, 2s)`: how often on average, drawn per seed | `fault.AtBoot()` fires as a host restarts |
| **Target** | `fault.Devices[*Fake]("")`: any device of that type (or one by name) | `fault.DevicesAtRest[T](name)` (also on down hosts, for faults such as corruption), `fault.AnyHost()`, `fault.AnyProcess()`, `fault.AnyService()`, links; `.Where(pred)` narrows any of them; `d.Host().Spared()` is true for a `NeverCrash` host |
| **Action** | sets `busy`, returns how to undo it | `inj.For(undo)` undoes after a duration from `fault.Lasting(lo, hi)`; `fault.Undo{}` for an instant fault such as corruption |
| **Strength** | none | `fault.Size(lo, hi)` gives each injection a size (`inj.Size()`): a grace period, a clock step, a delay |

In the action, reach your component through `fault.As[T](d.Value())`
rather than a type assertion, because the device may be wrapped.

### Overlapping injections

Two injections can hit the same target at overlapping times. The first
one's undo must not end the effect of the second. The built-in faults
make the second injection do nothing and return no undo, for example
when a link is already cut or a host is already off. Do the same, as
this fault does, or count how many injections are active:

<<< @/snippets/customdevices/devices_test.go#overlap

## A fault inside a call, or a property

Errors, lost packets and torn writes happen inside a call. Declare such
a fault with `fault.PerCall(name, fault.Chance(lo, hi))`. In the
component's code, ask `env.Happens(f)`. It returns true at the rate the
seed drew, during the fault phase, in seeds where the fault is on.

A fault that is a lasting property, such as "this link is slow", is
declared with `fault.Property` and asked with `env.Has(f, key)`.

## Proving it does something

A new fault is only useful if it actually reaches your code and exposes
the bugs it is meant for. To check this:

- Plant the bug the fault should expose, and check that a sweep catches
  it, as the HSM example does.
- Check the coverage table, which shows how many seeds the fault fired
  in (`fault: hsm.fail` in N seeds).
