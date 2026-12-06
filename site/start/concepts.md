# The mental model

**TL;DR:** A simulation runs your program like a small data centre.
**Hosts** run **processes**, and each host has **devices** such as a
disk. Your program may call **services** that you don't run.
**Faults** break a subset of these in specific ways, such as a power
loss on one host or a cut link between two. A **seed** decides every
choice, and **checks** say whether the program kept its promises.

## The World

Your code reaches goroutines, time, locks, files and the network through
a `*dst.World` instead of calling the standard library directly. There
are two kinds of World that your code uses through `*dst.World`, and the
code can't tell which one it has:

- **The real World** is what production uses. Each World call translates
  to the standard library call it replaces: `w.Go(f)` translates to
  `go f()`, and `w.FS()` translates to the `os` package. It costs about
  one branch per call ([Performance](/reference/performance)). Your
  `main` creates it like this:

  <<< @/snippets/concepts/concepts_test.go#real

- **A simulated World** is what a test uses. It runs goroutines one at a
  time on a virtual clock, with a simulated disk and network, and takes
  every choice from the seed.

The same goes for the `dst` types your code uses, such as `dst.Mutex`,
`dst.WaitGroup`, `dst.Timer` or `dst.File`. Each is the World's
replacement for a standard type. With the real World, a `dst.Mutex` is
a `sync.Mutex`. With a simulated World, the scheduler decides which
goroutine gets the lock. The [substitutions table](/reference/substitutions)
lists every replacement.

The scheduler, the clock and the sync primitives are fixed, so that runs
replay. Disks, networks and other devices are pluggable.

## Hosts

A **host** is a simulated machine with a clock, disks, devices and an
address. You declare it in the test with a function that is its main
process. The function runs at boot and again after every restart:

<<< @/snippets/concepts/concepts_test.go#host

The workload plays your clients. It runs in goroutines you start with
`h.Go`, on the test's own host, which never fails.

## Processes

A host can run several **processes**. They share the host's clock, disks
and address and talk over loopback, but each can fail on its own. If
your database host also runs a separate compactor process, you declare
it like this:

<<< @/snippets/concepts/concepts_test.go#process

### How common faults affect processes, hosts and disks

| Fault | What stops | What the disk keeps |
|---|---|---|
| Kill (`process.kill`) | one process, as with `kill -9` or the OOM killer | everything written |
| Termination (`process.terminate`) | one process, after SIGTERM and a grace period | everything written |
| Power loss (`host.power-loss`) | every process on the host | only what was synced |
| Pause (`host.pause`, `process.pause`) | nothing, but the goroutines don't run for a while | everything |

No deferred function runs on a kill or a power loss.

## Devices

Each host has a **disk**, a **network** (links with latency, loss and
cuts), and any **named devices** you give it, such as a hardware
security module (HSM). In the test, you attach a fake HSM to a host:

<<< @/snippets/concepts/concepts_test.go#device

The program asks the World for the device by name. It gets the fake in a
test and the real client in production:

<<< @/snippets/concepts/app.go#device-use

You can also [write your own disks and networks](/guides/custom-devices).

## Services

A **service** is something your program calls but you don't run, such
as a bank's API. In production, your program calls it with the real
client, which `main` passes in. In a test, the program is given a fake
instead: an ordinary Go type that you write and that keeps its state in
memory. The program's code does not change:

<<< @/snippets/concepts/app.go#call

The faults live in the test. A small wrapper has the client's interface,
and each of its methods is one `dst.Call` around the plain fake's
method. In a simulation, the call is a fault point: the test can make
it fail before the function runs (the caller gets the `Before` error) or
lose the reply after it ran.

<<< @/snippets/concepts/concepts_test.go#wrapper

(A program could also wrap its client in `dst.Call` itself, to name
fault points in production, but that isn't needed and isn't the
recommended pattern.)

The test creates the fake, passes the wrapped fake to the program, and
gives the service a **service host**:

<<< @/snippets/concepts/concepts_test.go#service

The service host is the network endpoint that `bank.*` calls cross. Its
process does nothing but stay up. Every call named `bank.*` now crosses
the simulated network to it. A cut link can hold the request, or hold
the reply to an operation that already happened. A `service.outage`
powers the host off, so calls are refused. See [Services you don't
run](/guides/services) and [Faking the services you call](/guides/fakes).

## Faults

A test enables faults by name. A prefix enables a family:
`disk.errors` enables every `disk.errors.*` fault.
`dsttest.DefaultFaults()` is a broad default.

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

Each fault is turned off in some seeds, and its rate is drawn per seed.
This is called **swarm testing**, and it matters because some bugs need
a quiet system or one fault on its own. The recovery phase catches
liveness bugs, where the system never recovers.

[The fault model](/reference/fault-model) lists every built-in fault.
You can also [define your own faults](/guides/custom-faults).

## Seeds and steps

A **seed** decides every choice in a run: which goroutine runs next, how
long each packet takes, when power fails, and what `w.Rand()` returns.
The same seed, code, kit version and Go release give the same run
([Compatibility](/reference/compatibility)).

A **step** is one turn of one goroutine. The scheduler lets a single
goroutine run until it next calls the World (to lock, send, sleep, read
a file and so on). It then picks, from the seed, which goroutine runs
next. Run reports count steps.

A **sweep** runs many seeds. It samples histories, so a pass covers only
the histories it ran. **Guided exploration** continues runs from rare
states, to reach bugs that fresh seeds almost never do; use it next to
your sweeps from the start ([Finding rare
bugs](/guides/guided-exploration)). [Limits](/limits) says what is never
explored.

Any code change, including a fix, gives a seed a different history. To
keep a bug fixed, also write an ordinary test of its scenario.

## Checks

A test states what must hold, and the runner reports the seed when it
doesn't. A failing check fails the run, and the test reports the seed
with its faults and a command that replays it.

<<< @/snippets/concepts/concepts_test.go#checks

- **`h.Always(name, fn)`** is an invariant. It runs after every step,
  while no goroutine of the system is running, so it can read the
  system's state even in the middle of an operation. Use it for
  something that must hold at every instant, such as "at most one leader
  per term". It must not use the World, and it should be cheap.
- **`h.Final(name, fn)`** runs once, after the fault and recovery phases
  end. It may use the World to query the system. Use it for the end
  state, such as "every replica has the same data" or "the history of
  operations is linearizable".
- **`h.Fail(err)`** and **`h.Failf(format, ...)`** fail the run where
  they are called, much like `t.Fatalf` in an ordinary test. The run
  stops at its next step, and its seed is reported. Use them for checks the workload makes
  inline, for example when a read returns a value no write produced.
- **`h.Sometimes(name)`** checks coverage, not correctness. You call it
  in the test's setup, as in `elected := h.Sometimes("leader elected")`,
  to declare that something must happen in at least one seed of the
  sweep. You then call `elected()` in the code where it happens. If no
  seed of the sweep ever calls it, the sweep fails. This catches a test
  that passes only because it never reached the interesting case, such
  as a leader election that never happened.

The runner also reports deadlocks, leaked goroutines, panics, blocking
outside the World ([Escapes](/guides/escapes)) and nondeterminism. See
[Checks that mean something](/guides/checks) for more.

## Planting bugs

To trust a check, you need to see it fail on the bug it is for. You
plant that bug in your code behind a switch that is off unless a test
turns it on:

<<< @/snippets/concepts/app.go#plant

`dsttest.Plants` first sweeps with no bug turned on, and that sweep must
pass. It then sweeps once per planted bug, and each of those sweeps must
fail, by the check meant to catch it. See [Proving your checks
work](/guides/proving-checks).

## Putting it together

```text
your code ──takes──▶ *dst.World ◀── real in main, simulated in tests
                          │
dsttest.Run ── per seed ──▶ hosts ─ processes ─ devices      services (fakes)
                          │      ▲ faults: power, kills, cuts, disk errors, outages
                          │      └ workload: your clients, on the test's host
                          ▼
                 checks: Always / Final / Failf / Sometimes / the runner's own
                          │
              pass ◀──────┴──────▶ fail: seed, faults, replay command
```

Next, [the tutorial](/tutorial/1-a-store-on-a-host) builds a real test,
and [How it works](/internals/) explains how one seed decides everything.
