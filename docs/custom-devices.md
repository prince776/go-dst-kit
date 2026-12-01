# Your own devices

A host in a simulation has a clock, disks, a network address and its
processes. Anything else the program talks to on that machine (a
hardware security module, a second disk, a GPU, a sensor) is a **named
device**: you give the simulation a fake of it, production gives the real
client, and the program finds it by name.

The worked example is `examples/hsm`: a signing service whose HSM is a
fake of about 40 lines of code (`fake_test.go`).

## Declaring one

In the test, give the host the device with `dsttest.Device`:

```go
db1 := h.Host("db1", start,
	dsttest.Device("hsm-a", func(env sim.Env) *Fake { return NewFake(env) }),
	dsttest.Mount("wal", dsttest.Disk(func(env sim.Env) device.Disk {
		return logged{dsttest.DefaultDisk(env), env}
	}), dsttest.Named("wal")))
```

In production, hand the real client to the real World:

```go
w := realworld.New(realworld.Options{Devices: realworld.Named{"hsm-a": hsmClient}})
```

The program reaches it the same way in both:

```go
m := dst.Device[hsm.Module](w, "hsm-a") // panics, naming it, if missing or not a Module
m, ok := dst.LookupDevice[hsm.Module](w, "hsm-a") // or: ok false
all := dst.Devices[hsm.Module](w) // every device that is a Module, in name order
```

Use `LookupDevice` on a production path where the device is optional: a
`realworld.Named` that lacks it would make `Device` panic at run time.
A host's processes all see the host's devices.

A disk mounted with `dsttest.Mount(dir, dsttest.Disk(mk),
dsttest.Named(name))` is a named device too: the host's files under
`dir` go to it. `dsttest.DefaultDisk(env)` is the disk the
simulation would have made (with this run's disk faults), for a wrapper
to wrap.

## The fake: `sim.Env`

The constructor gets a `sim.Env`, the device's view of the simulation:

| Method | For |
|---|---|
| `World()` | the device's own goroutines and timers, if it needs any |
| `Caller()` | the process calling into it now ("db1", "db1/sidecar"): who owns a session or a lock |
| `After(d, fn)` | a callback d from now on the World's clock, within the step (no goroutine; it may only change state and wake waiters) |
| `Now()` | true time since the run's start, for the device's reports only: it waits with `World()` |
| `Rand(label)`, `ConfigRand(label)` | randomness from the seed |
| `Happens`, `Has`, `On` | ask about the faults the run turned on |
| `CrashSelf()` | lose the host's power from inside a call (power failing mid-write) |
| `Mark`, `Logf`, `Verbose` | coverage markers and the event log |
| `Misuse(msg)` | fail the run when code does what the real device can't (a dead process's session used) |

The HSM fake keeps its sessions by `env.Caller()`, so it knows whose they
are:

```go
func (f *Fake) Open() (int, error) {
	if len(f.sessions) >= MaxSessions {
		return 0, hsm.ErrNoSessions
	}
	f.next++
	f.sessions[f.next] = f.env.Caller()
	return f.next, nil
}
```

## The lifecycle

A device hears of power losses and process deaths by implementing the
interfaces in package `sim`. The simulation calls each of a host's
components (its disks included) **in name order**, in this order:

| Event | What happens |
|---|---|
| power loss | every process stops; `Crash()` on each component; then the network hears of it. No `ProcessGone`. |
| power on | `Restart()` on each component; then the processes boot |
| kill (or the end of a termination) | `ProcessGone(p)` on each component; no `Crash` |

Each callback is called once per event, within the simulation's step: it
must not block. It changes the device's state and may wake waiters.

What a real device does on each is what the fake should do. The HSM
drops a dead process's sessions, and all of them at a power loss:

```go
func (f *Fake) ProcessGone(p string) {
	for id, owner := range f.sessions {
		if owner == p {
			delete(f.sessions, id)
		}
	}
}
func (f *Fake) Crash() { clear(f.sessions) }
```

That is what makes the example's planted bug (a service that keeps its
session ID across restarts) fail: after a kill, the ID it reuses belongs
to no one.

## Wrappers keep what they wrap

A wrapper (logging, metrics, encryption) around a disk or device keeps
the wrapped one's capabilities if it has an `Unwrap() any` method:
`dst.As[T]` finds a `T` through it, and the simulation's faults and
helpers use `As`. The example's wal disk is wrapped by a logger that
implements nothing but `OpenFile` and `Unwrap`, and keeps `LockFile` and
`disk.stall` working:

```go
type logged struct {
	device.Disk
	env sim.Env
}

func (l logged) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	l.env.Logf("open %s", name)
	return l.Disk.OpenFile(name, flag, perm)
}
func (l logged) Unwrap() any { return l.Disk }
```

The walk stops at the **outermost** implementation, as `errors.As` does:
a wrapper that implements an interface itself (a `Crash`, a `Stall`)
gets the call, and is responsible for passing it inward.

## Faults on your device

A fault can target a device by name or by type: see
[your own faults](custom-faults.md).
