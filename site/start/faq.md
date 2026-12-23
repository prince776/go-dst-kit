# FAQ

The questions newcomers ask first. Each answer links to the page with
the details.

## Do I have to change my code?

Yes. Everything that waits or is nondeterministic should go through a
`*dst.World` that you pass in, much like a logger. That covers
goroutines, channels, `select`, locks, time, randomness, files and the
network. Your goroutines and channels keep their shape.

`dstmigrate` makes the substitutions for you. You tell it where each
type keeps its World, and then fix the places it lists where it found no
World to use. Your existing tests should then pass unchanged on the real
World. You still write the test harness, its workload and its checks
yourself. See [Migrating your code](/guides/migrating).

The repository also ships skills and tools for coding agents, which
make the migration and the first test much easier to get through. See
[Using with coding agents](/start/agents).

## How is this different from…

**Go's `testing/synctest`?** synctest fakes time inside a bubble, so
timeout tests run instantly and without flakes.

- Pro: it is built into Go and needs no code change.
- Con: it doesn't seed or control the goroutine schedule, crash
  anything, or simulate a disk or a network, so a failure doesn't
  replay from a seed.

Use synctest for timeout tests, and go-dst-kit for systems that must
survive faults.

**[gosim](https://github.com/jellevandenhooff/gosim)?** gosim
translates your unchanged code and the standard library to run on a
deterministic scheduler, with simulated machines, network and
filesystem.

- Pro: there is nothing to migrate.
- Con: its own README calls it experimental and says its simulated APIs
  are still limited (for example, no UDP, and no file permissions or
  links). Its hooks are tied to one Go release (its `go.mod` targets Go
  1.23). It offers a fixed set of faults (crashes, disconnects, link
  latency, lost writes), and it doesn't document a way to plug in your
  own devices, service fakes or faults, which go-dst-kit supports.

**[Antithesis](https://antithesis.com)?** Antithesis is a commercial
service. It runs your containers, unchanged, in a deterministic
simulation of a whole system.

- Pro: it needs no code change, and it finds bugs anywhere in the
  system, including in third-party processes and in code go-dst-kit
  can't reach.
- Con: it costs money, and it runs on Antithesis's infrastructure, so
  you don't get a result from `go test` in seconds on your laptop.
  Checks are assertions made through its SDK inside each process, or
  observations from outside. go-dst-kit runs every host in one Go
  process, so a single check can read the state of every replica after
  every step.

**[Jepsen](https://jepsen.io)?** Jepsen tests a real deployment from
outside, with real nodes, real network faults and a checker over the
clients' history.

- Pro: it finds bugs in the real stack, including the kernel and disks.
- Con: a failure doesn't replay, and runs take real time. go-dst-kit
  replays any seed exactly and runs much faster than real time. It
  borrows Jepsen's history checking (`check.Linearizable`).

**The race detector?** `-race` finds unsynchronized memory accesses in
the schedules that happened to run. go-dst-kit explores schedules,
crashes and faults to find logic bugs. Under the simulation, `-race`
alone can't see races between simulated goroutines; with `-dst.race` it
can ([Race detection](/guides/race), experimental). Keep running your
ordinary tests under `-race` too. The kit's other
[detectors](/guides/detectors) find leaked handles and lock-order
cycles.

More in [Related work](/related-work).

## What can't it test?

- **Code that bypasses the World,** such as a raw `go` statement, a call
  to `time.Now`, or a library's own goroutines or I/O. `dstlint` flags
  these in your code, and the watchdog and the determinism check catch
  much of the rest. See [Escapes](/guides/escapes).
- **cgo,** and anything else outside Go that the World can't reach. Fake
  it at its boundary.
- **Package-level state.** Every simulated host runs in the same Go
  process, so a package variable is shared by all hosts and survives a
  restart. Keep state per instance.
- **Interleavings of plain `sync/atomic` operations.** dst's typed
  atomics are explored. Map iteration order is reported, not
  controlled. Throughput and the real platform's disk are out of scope.
  See [Limits](/limits).

## Does it work with gRPC, database drivers, third-party libraries?

- **gRPC:** yes. `dstgrpc` runs clients and servers over the simulated
  network, and handlers and stubs don't change.
- **`net/http`:** yes, with `dsthttp`.
- **Other libraries:** pure computation works as it is. A library that
  starts goroutines or does I/O needs a World option, an adapter or a
  fake. See [Migrating: how hard will it be?](/guides/migrating#how-hard-will-it-be)
- **Databases:** see the next question.

## Can I use testify, `require` and my existing test helpers?

Yes. `h.T("check")` is a `testing.TB` for one seed: hand it to
`require.NoError`, `assert.Equal` or your own helpers, from any
goroutine of the simulation. A failure fails the seed under that check
name; `require` ends the simulated goroutine that called it. Don't
capture the test function's own `t` in simulated code. See
[Assertions and your test helpers](/guides/assertions).

## How do I test code that uses a database such as Postgres?

A real Postgres can't run inside the simulation. It is another process,
with its own threads, clock and disk, so the seed can't control it. You
have three options:

1. **Fake the database at your code's boundary.** Put your data access
   behind an interface, pass the client in, and in the test hand over a
   fake wrapped in `dst.Call` with a service host. This is the cheapest
   option and fully deterministic. Calls can fail, time out, or lose their replies, and cut links hold
   them. See [Services you don't run](/guides/services).
2. **Run a server that speaks the database's wire protocol on a
   simulated host, and let the real driver dial it through the World.**
   This tests your code down to the connection: partitions, resets and
   timeouts between your code and the database are simulated, and the
   real driver handles them. It needs two things:
   - A driver that runs on the World. A custom dialer is the first
     step: pass `w.Net().Dial` as pgx's `pgconn.Config.DialFunc` or
     go-sql-driver/mysql's `Config.DialFunc` (with `mysql.NewConnector`
     and `sql.OpenDB`), and the driver's bytes cross the simulated
     network. A dialer alone is not enough, though. Most drivers also
     start goroutines and timers of their own (pgx's `pgconn`, for
     example, has a goroutine that watches the context and a background
     reader), and those still run on the real runtime and escape the
     simulation. So you also migrate the driver itself: fork it, point
     your module at the fork with a `replace` directive, and run
     `dstmigrate` on it. Only a driver with no concurrency or timing of
     its own works with the dialer alone. [Escapes](/guides/escapes)
     shows how to find what still escapes.
   - A server written in Go that runs on the World. For MySQL,
     [go-mysql-server](https://github.com/dolthub/go-mysql-server) is a
     Go SQL engine that speaks the MySQL wire protocol and has an
     in-memory database. Like any library that starts its own goroutines
     and listener, it has to be migrated onto the World first.
3. **A real database outside the simulation** is not supported. Its
   timing would leak into every run, and seeds would no longer replay.

The database's own crashes and disk faults are not tested by any of
these. You test your side of the connection.

## What does it cost in production?

Almost nothing. The real World is the standard library behind one
branch. Uncontended `Mutex`, `WaitGroup` and `Once`, file reads,
`fsync`, TCP and HTTP measure within noise of the standard library. A
channel round trip takes 268ns, against 247ns with a plain channel.

There are two exceptions. A `Timer` makes one more allocation. And
`dst.Select` uses reflection, so it takes 289ns against 53ns for a plain
`select`. On hot paths, use `dst.Select2` or `dst.Select3`, which take
about 61ns. [Performance](/reference/performance)

## How long does adoption take?

It depends on the shape of the code more than its size:

- A self-contained package needs a `dstmigrate` run and a small test
  harness.
- A library with its own I/O interfaces needs fakes and several hosts.
- A library with its own I/O layer needs adapters and some determinism
  work.

[How hard will it be?](/guides/migrating#how-hard-will-it-be)

## Is the simulated disk and network trustworthy?

They model what a real disk and a real network can do. What each one is
allowed to do is decided by the [fault
specification](/reference/fault-spec). Each rule in it cites its
evidence: the POSIX and Linux documentation, published studies of file
systems, and crash and network tests run on real Linux kernels. The
simulated disk and network are tested against that specification, and
against the real `os` and `net` packages, on random sequences of
operations. [How the models are checked](/internals/models) explains
the method.

A pass is evidence about the behaviours that are modelled, not about
your hardware. The specification lists what the simulation doesn't
model yet.

## Which platforms and Go versions?

The current and previous stable Go releases, with a floor of Go 1.25.
`dstlint` and `dstmigrate` need Go 1.26 or later. The kit is tested on
Linux (amd64 and 386) and on macOS arm64. On Windows it builds and
passes `go vet`, but it is not tested. [Compatibility](/reference/compatibility)

## Is the API stable?

Not yet. Before v1.0.0, a minor release (such as v0.5.0) may break the
API, and a patch release doesn't. The CHANGELOG lists every break with
its replacement. v1 comes after three outside adoptions and one minor
release cycle with no break. [Compatibility](/reference/compatibility)
