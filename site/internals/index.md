# How it works

These pages explain how one seed decides every choice the World makes.
[Limits](/limits) covers what bypasses the World. You don't need them to
use the kit, but they explain what the failure reports say.

## The layers

```text
 ┌──────────────────────────────────────────────────────────────────────┐
 │ your code: goroutines, channels, files, sockets, through *dst.World  │
 └──────────────────────────────┬───────────────────────────────────────┘
                                │ the dst API: World (closed), FS and Net (interfaces)
              ┌─────────────────┴──────────────────┐
              ▼                                    ▼
   ┌──────────────────────┐          ┌──────────────────────────────────┐
   │ realworld            │          │ simulated World                  │
   │  the standard library│          │  internal/sched: one goroutine   │
   │  behind one branch   │          │  at a time, seeded, virtual time,│
   │  FS: os, or yours    │          │  hosts and processes             │
   │  Net: net, or yours  │          │                                  │
   └──────────────────────┘          │  devices (package device):       │
        production                   │   simdisk  ─┐ built in, only     │
                                     │   simnet   ─┘ on the public API; │
                                     │   or yours  : wrap or replace    │
                                     └───────────────┬──────────────────┘
                                                     │ driven by
                                     ┌───────────────┴──────────────────┐
                                     │ dsttest: the runner              │
                                     │  swarm   : per-seed fault draws  │
                                     │  faults  : injected on schedule  │
                                     │  harness : hosts, checks         │
                                     │  explorer: guided exploration    │
                                     └──────────────────────────────────┘
```

## One World, two implementations

`dst.World` is a concrete type, not an interface. Each operation
branches once. In the real World it calls the standard library, and in a
simulated World it hands control to the scheduler. That branch is the
whole production cost. Allocations match the standard library's, and
uncontended locks are within noise of `sync`'s.

A **contract suite** (`internal/worldtest`) holds the simulated disk
and network to `os` and `net` for every operation they support. The two
Worlds differ only where reality itself may differ: what survives a
crash, timing, and which goroutine runs first.

## What's closed, and what's pluggable

The scheduler, time, goroutines, channels, locks and randomness are
closed. They are what make a run a function of its seed, and an
interface call on these hot paths would cost production time.

`dst.FS` and `dst.Net` are interfaces. Each host's disk and network are
**devices**: `device/simdisk` and `device/simnet`, built only on the
public `device` and `sim` packages (a test enforces this). Tests can wrap
or replace them, and production can plug in its own through
`realworld.Options` ([Bringing your own filesystem or
network](/guides/devices)).

## A run, start to finish

1. **The swarm draws** the seed's settings: which of the enabled faults
   are on, the power-loss rate, the disk's write ordering, link loss,
   and uniform or PCT scheduling. Each fault draws from its own random
   stream, so enabling one fault doesn't change the draws of the
   others.
2. **Setup** declares hosts, processes, services, workload and checks.
3. **The scheduler** runs one goroutine at a time and runs the `Always`
   checks after every step. When all goroutines are blocked, it
   advances virtual time.
4. **Scheduled faults** strike at drawn times during the fault phase:
   power losses, kills, cuts, pauses, outages and lost hosts. The disk,
   the network and the fault points inject their own faults inline.
5. **Recovery:** faults stop, every host is up, and the system must
   finish its work.
6. **Final checks** run. The result carries the seed, the draws, a
   fingerprint of every decision, and coverage counts.

## The pages

- [The scheduler](/internals/scheduler): the baton, virtual time, hosts
  and crashes.
- [The simulated disk](/internals/disk): the page cache and what a crash
  keeps.
- [The simulated network](/internals/network): streams, datagrams, gray
  failure.
- [How the models are checked](/internals/models): the disk and network
  against the operating system, a reference model, and real systems.
- [Faults and the swarm](/internals/faults): each seed's fault mix.
- [Determinism and replay](/internals/determinism): fingerprints, paths,
  catching nondeterminism.
- [Runs and worker processes](/internals/execution): where seeds run, why
  in processes, budgets and what a test must not do.
- [Guided exploration](/internals/explorer): features, forks, strikes.
- [Shrinking](/internals/shrinking): reducing a failing run to the faults
  it needs (experimental).
