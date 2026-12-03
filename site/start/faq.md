# FAQ

What newcomers ask first. Each answer links to the page with the detail.

## Do I have to change my code?

Yes. Everything that waits or is nondeterministic (goroutines, channels,
`select`, locks, time, randomness, files, the network) goes through a
`*dst.World` you pass in, like a logger. Your goroutines and channels
keep their shape.

`dstmigrate` does the substitutions; you give it the World's place in
each type, and do what it lists. On upstream
[go-diskqueue](https://github.com/nsqio/go-diskqueue) (726 lines) it
made 57 changes to the queue and 166 to its tests, leaving the
constructor's World (one struct literal; we added a `NewWorld`
constructor by hand) and two `sync/atomic` counters in the tests that
`dstlint` then flagged. The upstream tests gave the same result before
and after. The harness, its workload and its checks are yours to write.
[Migrating your code](/guides/migrating)

## How is this different from…

**Go's `testing/synctest`?** synctest fakes time inside a bubble, so
timeout tests run instantly and without flakes. It doesn't seed or
control the goroutine schedule, crash anything, or simulate a disk or a
network. go-dst-kit controls all of these, so a failing seed replays.
Use synctest for timeout tests that need no code change.

**gosim?** gosim translates unchanged code and the standard library onto
a deterministic scheduler with simulated machines, network and
filesystem. Nothing to migrate, but it is experimental and its last
release targets Go 1.23. go-dst-kit asks you to migrate and in return
runs on the current Go releases with nothing but the standard library.

**Antithesis?** Antithesis runs your containers, unchanged, on a
deterministic hypervisor, as a commercial service. It sees everything,
including code go-dst-kit can't reach. go-dst-kit runs in `go test` on
your laptop and in CI, only for Go code on the World, and costs nothing.

**Jepsen?** Jepsen tests a real deployment from outside: real nodes,
real network faults, a checker over the client's history. It finds bugs
in the real stack, kernel and disks included, but a failure doesn't
replay. go-dst-kit runs a simulation of your code, replays any seed
exactly, and checks every replica's state on every step. It borrows
Jepsen's history checking (`check.Linearizable`).

**The race detector?** `-race` finds unsynchronized memory accesses in
the schedules that happened to run. go-dst-kit explores schedules,
crashes and faults to find logic bugs. Under the simulation, `-race`
can't see races between simulated goroutines, so run your ordinary tests
under `-race` too. [Limits](/limits#atomics-and-data-races)

More in [Related work](/related-work).

## What can't it test?

- **Code that bypasses the World:** a raw `go`, `time.Now`, a library's
  own goroutines or I/O. `dstlint` flags it in your code; the watchdog
  and the determinism check catch much of the rest.
  [Escapes](/guides/escapes)
- **cgo,** and anything else outside Go the World can't reach. Fake it
  at its boundary.
- **Package-level state.** Every simulated host runs in the same Go
  process, so a package variable is shared by all hosts and survives a
  restart. Keep state per instance.
- **Plain `sync/atomic` interleavings** (dst's typed atomics are
  explored), map order (reported, not controlled), throughput, and the
  real platform's disk. [Limits](/limits)

## Does it work with gRPC, database drivers, third-party libraries?

- **gRPC:** yes, `dstgrpc` runs clients and servers over the simulated
  network; handlers and stubs don't change.
- **`net/http`:** yes, `dsthttp`.
- **Database drivers:** they do their own network I/O, so they escape.
  Fake the database at your code's boundary with `dst.Call` and a
  service host. [Services you don't run](/guides/services)
- **Other libraries:** pure computation works as is. A library that
  starts goroutines or does I/O needs a World option, an adapter or a
  fake. [Migrating: how hard will it be?](/guides/migrating#how-hard-will-it-be)

## What does it cost in production?

Almost nothing. The real World is the standard library behind one
branch. Uncontended `Mutex`, `WaitGroup`, `Once`, file reads, `fsync`,
TCP and HTTP measure within noise of std; a channel round trip is 268ns
against 247ns. The exceptions: a `Timer` allocates once more, and
`dst.Select` uses reflection (289ns against 53ns; use `dst.Select2` or
`Select3` on hot paths, about 61ns). [Performance](/reference/performance)

## How long does adoption take?

We didn't record hours. What we have is the shape: a self-contained
package (go-diskqueue) is a `dstmigrate` run and a small harness; a
library with its own I/O interfaces (raft, rosedb) needs fakes and
several hosts; one with its own I/O layer (pebble, memberlist) needs
adapters and determinism work. yamux took one `dstmigrate` command and
two hand edits. [How hard will it be?](/guides/migrating#how-hard-will-it-be),
[case studies](/case-studies/)

## Is the simulated disk and network trustworthy?

They model what a disk and a network are allowed to do, not what ext4
or your NIC does. The [fault model](/reference/fault-model) lists each
fault and what it may break, and each model rule is a law with a test
that fails if it stops holding. The checks: a reference file system held
to the real OS on Linux and macOS; the simulated disk and network
compared with it, and with real loopback sockets, on random sequences
and under concurrency; contract suites run against both the simulation
and the real `os` and `net`; and each fault held to a written
[specification](/reference/fault-spec). They found eleven model bugs,
all fixed; what isn't compared yet is listed. A pass is evidence about
the behaviours modelled, not about your hardware.
[How the models are checked](/internals/models)

## Which platforms and Go versions?

The current and previous stable Go releases, with a floor of Go 1.25.
`dstlint` and `dstmigrate` need Go 1.26 or later. CI tests Linux amd64
(Go 1.25 and stable, `-race` on stable; also 386 and the portable
goroutine-identity path) and macOS arm64 (stable). Windows is vetted,
not tested. [Compatibility](/reference/compatibility)

## Is the API stable?

Not yet. Before v1.0.0, a minor release (v0.4.0) may break the API and
a patch release doesn't; the CHANGELOG lists every break with its
replacement. v1 comes after three outside adoptions and a minor release
cycle with no break. [Compatibility](/reference/compatibility)
