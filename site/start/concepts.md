# The mental model

A simulation runs your program like a small data centre: **hosts** run
**processes**, each host has **devices**, programs call **services** you
don't run, and **faults** break all of them. A seed decides every
choice, and **checks** say whether the program kept its promises.

## The World

Your code uses a `*dst.World` for anything that waits or is
nondeterministic, from goroutines and locks to the clock, files and the
network. It can't tell which of two kinds it has.

- **The real World** is the standard library: `w.Go(f)` is `go f()`,
  `w.FS()` is `os`. It costs about one branch per call
  ([Performance](/reference/performance)).

  <<< @/snippets/concepts/concepts_test.go#real

- **A simulated World** runs goroutines one at a time on a virtual
  clock, with a simulated disk and network, and every choice from the
  seed.

The scheduler, clock and sync primitives are fixed so runs replay;
disks, network and devices are pluggable.

## Hosts

A **host** is a machine: a clock, disks, devices and an address. Its
function is its main process, run at boot and after every restart.

<<< @/snippets/concepts/concepts_test.go#host

The workload (`h.Go`) plays your clients on the test's own host, which
never fails.

## Processes

A host can run several **processes**. They share its clock, disks and
address and talk over loopback, but fail separately.

<<< @/snippets/concepts/concepts_test.go#process

| Fault | What stops | What the disk keeps |
|---|---|---|
| Kill (`process.kill`) | one process (`kill -9`, OOM) | everything written |
| Termination (`process.terminate`) | one process, after SIGTERM and a grace period | everything written |
| Power loss (`host.power-loss`) | every process on the host | only what was synced |
| Pause (`host.pause`, `process.pause`) | nothing; goroutines just don't run for a while | everything |

No deferred function runs on a kill or a power loss.

## Devices

Each host has a **disk** (only synced data survives power loss), a
**network** (links with latency, loss and cuts), and any **named
devices** you give it, such as an HSM.

<<< @/snippets/concepts/concepts_test.go#device

The program asks for a device by name and gets a fake in tests, the
real client in production.

<<< @/snippets/concepts/app.go#device-use

You can also [write your own](/guides/custom-devices).

## Services

A **service** is something you call but don't run, like a bank's API.
In a test it's a fake behind `dst.Call`, a fault point:

<<< @/snippets/concepts/app.go#call

On a **service host**, calls cross the simulated network, so a cut can
hold a request, or the reply to an operation that happened. An outage
refuses calls.

<<< @/snippets/concepts/concepts_test.go#service

See [Services you don't run](/guides/services).

## Faults

A test enables faults by name; `disk.errors` enables every
`disk.errors.*`, and `dsttest.DefaultFaults()` is a broad default.

<<< @/snippets/concepts/concepts_test.go#faults

Each run has two phases of simulated time:

```text
 ┌──────────── fault phase ────────────┐┌────────── recovery phase ──────────┐
   power loss, kills, cuts, torn writes,   every host up, network whole,
   disk errors, pauses, slow links         no faults: the system must make
                                           progress and finish its work
 └─────────────────────────────────────┘└────────────────────────────────────┘
                                                                  final checks ▲
```

Each fault is off in some seeds, with rates drawn per seed (**swarm
testing**), because some bugs need a quiet system or one fault alone.
The recovery phase catches liveness bugs.

[The fault model](/reference/fault-model) lists every fault.

## Seeds

A **seed** decides every choice: which goroutine runs, packet delays,
power failures, `w.Rand()`. Same seed, code, kit and Go release: same
run ([Compatibility](/reference/compatibility)).

A **sweep** runs many seeds. It samples histories, so a pass covers only
those. Run long sweeps nightly; [Limits](/limits) says what is never
explored.

Any code change, the fix included, gives a seed a different history. To
keep a bug fixed, write an ordinary test of the scenario.

## Checks

A test states what must hold, and the runner reports the seed when it
doesn't.

<<< @/snippets/concepts/concepts_test.go#checks

| Check | Runs | For |
|---|---|---|
| `h.Always(name, fn)` | after every step | safety invariants, even mid-operation |
| `h.Final(name, fn)` | once, after the workload and faults end | end state: replicas converged, history linearizable |
| `h.Failf(...)` | anywhere | checks the workload makes inline |
| `h.Sometimes(name)` + `h.Expect(names...)` | counted across the sweep | coverage: fail if something never happened |

The runner also reports deadlocks, leaks, panics, blocking outside the
World ([Escapes](/guides/escapes)) and nondeterminism.

**A check that never fails proves nothing.** Plant its bug behind a
test-only switch and show the check catches it:

<<< @/snippets/concepts/app.go#plant

`dsttest.Plants` sweeps with no bug (must pass), then once per bug (each
must fail by its check). See [Proving your checks
work](/guides/proving-checks).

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

Next, [the tutorial](/tutorial/1-a-store-on-a-host) builds a real test,
and [How it works](/internals/) explains how one seed decides everything.
