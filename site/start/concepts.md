# The mental model

A simulation test runs your program the way a small data centre would:
**hosts** running **processes**, each host with its own **devices**,
talking to **services** you don't run, while **faults** break each of
them. Your code sees all of it through one value, the World. Then a
seed decides every choice the simulation makes, and **checks** say
whether the program kept its promises.

## The World

A `*dst.World` is what your code uses to wait or to be nondeterministic:
goroutines, channels, `select`, locks, timers, the clock, randomness,
files, the network and named devices.

There are two kinds, and code doesn't know which it has:

- **The real World** is the standard library. `w.Go(f)` is `go f()`,
  `w.FS()` is the `os` package, `w.Now()` is `time.Now()`. Production
  runs on it, and pays about one branch per call
  ([Performance](/reference/performance)).

  <<< @/snippets/concepts/concepts_test.go#real

- **A simulated World** belongs to a process in a simulation. Its
  goroutines run one at a time under a scheduler, its clock is virtual,
  its disk and network are simulated, and every choice it makes comes
  from the seed.

The scheduler, clock, goroutines, channels, locks and randomness are
fixed, because they're what makes a run replay. Everything a host is
attached to (disks, network, devices) is pluggable.

## Hosts

A **host** is a machine: a clock, disks, named devices, a network
address. Its function is the host's main process. It runs at boot, and
again after every restart, on whatever the disk kept.

<<< @/snippets/concepts/concepts_test.go#host

The workload (`h.Go`) runs on the test's own host, which never fails.
It plays your clients, and keeps the test's records of what the system
promised.

## Processes

A host runs one or more **processes**. They share the host's clock,
disks and address, and talk over loopback, but they fail apart.

<<< @/snippets/concepts/concepts_test.go#process

| Fault | What stops | What the disk keeps |
|---|---|---|
| Kill (`process.kill`) | one process, like `kill -9` or an OOM kill | everything written, synced or not |
| Termination (`process.terminate`) | one process, after SIGTERM and a grace period | everything written |
| Power loss (`host.power-loss`) | every process on the host, at once | only what was synced |
| Pause (`host.pause`, `process.pause`) | nothing ends: the goroutines just don't run for a while | everything |

No deferred function runs on a kill or a power loss, just as in
production.

## Devices

Each host has a **disk** (simulated: a page cache in front of durable
storage, which keeps only synced data across a power loss), a
**network** (simulated links between hosts, with latency, loss and
cuts), and any **named devices** you give it: an HSM, a second disk, a
sensor.

<<< @/snippets/concepts/concepts_test.go#device

The program reaches a device by name, and gets the fake in a test and the
real client in production:

<<< @/snippets/concepts/app.go#device-use

The disk and the network are devices too, and you can bring your own
([Your own devices](/guides/custom-devices)).

## Services

A **service** is something the program calls but you don't run: a
bank's API, a cloud table. In a test it's a fake, and each call goes
through `dst.Call`, a fault point:

<<< @/snippets/concepts/app.go#call

Give the fake a **service host**, and every call crosses the simulated
network to it and back. A cut then holds the request, or, worse, the
reply to an operation that already happened. An outage refuses calls.

<<< @/snippets/concepts/concepts_test.go#service

See [Services you don't run](/guides/services).

## Faults

A test enables faults by name:

<<< @/snippets/concepts/concepts_test.go#faults

Faults target the pieces above. A host loses power or pauses, a process
is killed, a link is cut or slowed, a disk tears a write or fails an
fsync, a service has an outage, and a fault point returns an error. A
name enables a family: `disk.errors` is every `disk.errors.*`.
`dsttest.DefaultFaults()` is a broad default.

Each run has two phases, in simulated time:

```text
 ┌──────────── fault phase ────────────┐┌────────── recovery phase ──────────┐
   power loss, kills, cuts, torn writes,   every host up, network whole,
   disk errors, pauses, slow links         no faults: the system must make
                                           progress and finish its work
 └─────────────────────────────────────┘└────────────────────────────────────┘
                                                                  final checks ▲
```

Each enabled fault is off in some seeds, and its rates are drawn per
seed. Some seeds take power away every few hundred milliseconds, others
never. This is **swarm testing**. It matters because some bugs need a
quiet system, or one kind of fault alone. The recovery phase catches
liveness bugs: once faults stop, a correct system makes progress.

The full list of faults, and what each promises not to do, is in [The
fault model](/reference/fault-model).

## Seeds

A **seed** decides every choice the simulation makes in a run: which
goroutine runs at each step, how long each packet takes, when power is
lost, which unsynced writes survive, what `w.Rand()` returns. Same seed,
same code, same kit and Go release: same run, step for step
([Compatibility](/reference/compatibility)).

A **sweep** runs many seeds. Each one is a different history of your
system, and a sample: a sweep explores many schedules, not all of them.
A pass means none of the sampled histories broke a check, so run long
sweeps nightly, and see [Limits](/limits) for what is never explored.

A seed is entropy, not a meaningful input. Change the code, and the same
seed explores a different history. A seed reproduces a bug only until
the next change, the fix included. To keep a fixed bug fixed, write an
ordinary test of the scenario the trace showed.

## Checks

A test says what must hold. The runner checks it, and tells you the
seed when it doesn't.

<<< @/snippets/concepts/concepts_test.go#checks

| Check | When it runs | For |
|---|---|---|
| `h.Always(name, fn)` | after every scheduling step | safety invariants that hold even mid-operation |
| `h.Final(name, fn)` | once, after the workload finishes and faults have stopped | end-state properties: replicas converged, the history is linearizable |
| `h.Failf(...)` | anywhere, as the workload goes | checks the workload makes inline |
| `h.Sometimes(name)` + `h.Expect(names...)` | counted across the sweep | coverage: fail the sweep if something it's meant to exercise never happened |

The runner adds its own checks. It catches deadlocks, goroutine leaks,
panics, code that blocks outside the World ([Escapes](/guides/escapes)),
and nondeterminism.

**A check that never fails proves nothing.** Plant the bug a check is
for, behind a switch that only a test build can turn on, and show that
the check catches it:

<<< @/snippets/concepts/app.go#plant

`dsttest.Plants` sweeps once with no bug (it must pass), then once per
planted bug (each must fail, by the check named for it). See [Proving
your checks work](/guides/proving-checks).

## Putting it together

```text
your code ──takes──▶ *dst.World ◀── real in main, simulated in tests
                          │
dsttest.Run ── per seed ──▶ hosts ─ processes ─ devices      services (fakes)
                          │      ▲ faults: power, kills, cuts, disk errors, outages
                          │      └ workload: your clients, on the test's host
                          ▼
                 checks: Always / Final / Expect / the runner's own
                          │
              pass ◀──────┴──────▶ fail: seed, faults, replay command
```

Next: [the tutorial](/tutorial/1-a-store-on-a-host) builds a real test
from these pieces, and [How it works](/internals/) explains how a
single seed can decide every choice in a run.
