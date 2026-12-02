# How it works

This section explains how a single number can decide every choice the
simulation makes in a cluster of real Go code (what goes through the
World: see [Limits](/limits) for what doesn't), and what the library does with
that power. You don't need any of it to use the library, but it makes the
failure reports and the limits make sense.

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
        production                   │   simdisk  ─┐ ours, built only   │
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

`dst.World` is a concrete type, not an interface. Every operation starts
with one branch: if the World is real, call the standard library and
return; otherwise hand the operation to the simulation. That branch is
the whole production cost. Primitives allocate what their standard
counterparts do, and uncontended locks measure within noise of `sync`'s.

The same **contract suite** (`internal/worldtest`) runs against both
Worlds, so the simulated disk behaves like `os` for every live operation,
and the simulated network like `net`. A simulation may only differ from
reality in ways reality also allows: what survives a crash, how long
things take, which goroutine runs first.

## What's closed, and what's pluggable

The scheduler, time, goroutines, channels, locks and randomness are
closed: they're what makes a run a function of its seed, and they're the
hot paths, where an interface call on every lock would cost production.

The filesystem and the network are not special. `dst.FS` and `dst.Net`
are interfaces, and the disk and network the simulation gives every
host are ordinary **devices**: `device/simdisk` and `device/simnet`,
built only on the public `device` and `sim` packages, which a test enforces. A test
can wrap them or replace them with its own, and production can use its
own filesystem or network through `realworld.Options`. See [Bringing
your own filesystem or network](/guides/devices).

## A run, start to finish

1. **The swarm draws.** The seed decides this run's fault settings:
   which enabled faults are on, how often hosts lose power, whether the
   disk keeps writes in order, how lossy each link is, whether the
   scheduler is uniform or PCT. Each fault draws from its own named
   random stream, so enabling one doesn't move the others.
2. **The setup function runs**, declaring hosts, processes, services,
   the workload and the checks.
3. **The scheduler runs everything**, one goroutine at a time, advancing
   virtual time when all are blocked. After every step it runs the
   `Always` checks.
4. **Scheduled faults** strike at the times the run drew during the
   fault phase: power losses, kills, cuts, pauses, outages, lost hosts.
   The disk, the network and fault points inject their own faults inline,
   at the rates the swarm drew.
5. **The recovery phase**: faults stop, every host is up, and the system
   has to finish its work.
6. **Final checks** run. The result carries the seed, the swarm's draws,
   a fingerprint of every decision, and coverage counts.

## The pages

- [The scheduler](/internals/scheduler): the baton, how the next goroutine
  is chosen, virtual time, hosts, processes and crashes.
- [The simulated disk](/internals/disk): the page cache, what survives a
  crash, and how disks fail.
- [The simulated network](/internals/network): streams, datagrams,
  partitions and gray failure.
- [Faults and the swarm](/internals/faults): how each seed gets its own
  mix of faults, and how they're declared and injected.
- [Determinism and replay](/internals/determinism): fingerprints,
  checkpoints, paths, and how nondeterminism is caught and located.
- [Guided exploration](/internals/explorer): generations, features, forks
  and strikes.
- [Shrinking](/internals/shrinking): reducing a failing run to the faults
  it needs (experimental).
