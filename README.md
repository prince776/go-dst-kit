# go-dst-kit

Deterministic simulation testing for ordinary Go.

Write your service as normal goroutine-and-channel Go, but take a
`*dst.World` and use it for everything that waits or is nondeterministic:
goroutines, channels, `select`, time, locks, contexts, randomness, files
and the network. In production the World is real and every call is the
plain Go one. In tests the World is simulated: a whole cluster runs in one
process, one seed decides every goroutine interleaving, delay and fault
that goes through the World, and a failing seed replays exactly on the
same code, kit and Go release ([compatibility](docs/compatibility.md)).

```go
func TestStore(t *testing.T) {
	dsttest.Run(t, dsttest.Options{Seeds: 500, Faults: dsttest.DefaultFaults()}, func(h *dsttest.Harness) {
		for _, name := range []string{"db1", "db2", "db3"} {
			h.Host(name, func(w *dst.World) { store.Serve(w, name) }) // rerun after each restart
		}
		h.Go(func(w *dst.World) { workload(w, h) })  // clients, on a host that never fails
		h.Always("one leader per term", checkLeaders) // after every scheduling step
		h.Final("converged", checkConverged)          // once faults stop and the workload is done
	})
}
```

```
--- FAIL: TestStore
    seed 2891 failed: final check "converged" failed: db2 is missing key k17
    faults: host.power-loss (every ~672ms, for ~480ms, any host); link.cut (every ~2.7s, ...); disk.torn (rate 22%); ...
    replay: go test -run '^TestStore$' -v example.com/store -dst.seed=2891 -dst.v
    bundle: /tmp/dst-bundles/example.com_store/TestStore/2891 (dst explain ...)
```

`dst explain` on the bundle says what failed, the faults around it, the
goroutines involved and where in your code to look; `index.html` in it
is the run's timeline ([When a seed fails](docs/writing-a-test.md#when-a-seed-fails)).

## Why

Distributed-systems bugs hide in rare interleavings: a crash between two
writes, a partition during a handover, a retry that arrives after a
timeout. Ordinary tests don't reach them, and when a flaky test does, you
can't reproduce it. Under simulation:

- **Everything is explored**: goroutine order (uniform and PCT), network
  latency, partitions, resets, datagram loss and duplication, process
  crashes and pauses, power loss that drops unsynced writes or tears
  them, full disks and I/O errors (a failed fsync losing its data, as on
  Linux), process kills that keep the page cache, clock skew between
  machines, and failures, timeouts and outages of the services you fake
  (`dst.Call`), and rare paths in your own code (`dst.Buggify`). Each seed
  draws its own mix of faults (swarm testing).
- **Everything replays**: same seed, same run, step for step, with an
  event log (`-dst.v`).
- **Time is free**: the simulator jumps to the next timer, so seconds of
  protocol time cost milliseconds (1,500–14,000× real time in the
  examples).
- **Bugs are named**: deadlocks and leaked goroutines are reported with
  what each goroutine waits for; panics with your stack; nondeterminism
  with the step where two runs diverged.

## Migrating

```
go get github.com/prince776/go-dst-kit   # Go 1.25 or later; no dependencies
```

The substitutions in your own code are mechanical, and can be done one
package at a time ([docs/migrating.md](docs/migrating.md)); libraries that
start goroutines or do I/O of their own need an adapter or a fake, which
the guide covers. `dstmigrate` makes the substitutions for you:

```
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstmigrate@latest -world 'Server=$.w' ./pkg
```

rewrites the package in place by this table (`-tests` does its tests
too; the flags are in migrating.md):

| Go | World |
|---|---|
| `go f()` | `w.Go(f)` |
| `make(chan T, n)`, `c <- v`, `<-c`, `range c` | `dst.MakeChan[T](w, n)`, `c.Send(v)`, `c.Recv()`, `c.All()` |
| `select { ... }` | `dst.Select(w, dst.OnRecv(c, fn), dst.OnSend(c, v, fn), dst.OnDone(ctx, fn), dst.Default(fn))` |
| `time.Now`, `time.Sleep`, `time.NewTimer`, `time.After`, `time.Tick` | `w.Now()`, `w.Sleep(d)`, `w.NewTimer(d)`, `w.After(d)`, `w.Tick(d)` |
| `sync.Mutex`, `RWMutex`, `WaitGroup`, `Once`, `Cond`, `Pool` | `dst.Mutex`, `RWMutex`, `WaitGroup`, `Once`, `Cond`, `Pool` (zero values work) |
| `sync.OnceFunc`, `OnceValue`, `OnceValues` | `dst.OnceFunc`, `OnceValue`, `OnceValues` |
| `context.WithTimeout`, `WithCancel`, their `Cause` variants, `AfterFunc` | `dst.WithTimeout(w, ctx, d)`, `dst.WithCancel(w, ctx)`, `dst.WithTimeoutCause`, ..., `dst.AfterDone` |
| `runtime.Gosched` | `w.Yield()` in a spin waiting for another goroutine, `w.Gosched()` in a loop that makes its own progress (`-gosched`) |
| `runtime.GOMAXPROCS(0)`, `runtime.NumCPU()` | `w.GOMAXPROCS()`, `w.NumCPU()` (drawn per seed in a simulation) |
| `math/rand/v2`, `math/rand` | `w.Rand()`, `w.MathRand()` (same names; `rand.N` is `dst.N(w.Rand(), n)`) |
| `crypto/rand.Read`, `Reader`, `Text` | `w.Rand().CryptoRead`, `dst.CryptoReader(w)`, `dst.CryptoText(w)` |
| `os.OpenFile`, `os.Rename`, ... | `w.FS().OpenFile`, `w.FS().Rename`, ... |
| `net.Listen`, `net.Dial` | `w.Net().Listen`, `w.Net().Dial` |
| `http.Serve`, `http.Client` | `dsthttp.Serve(w, ln, h)`, `dsthttp.Client(w)` |
| `io.Pipe`, `net.Pipe`, `net.DialTimeout` | `dst.Pipe(w)`, `dst.NetPipe(w)`, `dst.DialTimeout(w, ...)` |
| `grpc.NewServer`, `grpc.NewClient` | `dstgrpc.NewServerExact(w, opts...)`, `dstgrpc.NewClientExact(w, addr, opts...)` |

`dstlint` checks a package that says `//dst:simulated` for anything left
over:

```
go run github.com/prince776/go-dst-kit/dstlint/cmd/dstlint@latest ./...
wal/log.go:42:9: time.Now escapes the World; use w.Now() [escape]
```

## Documentation

- [Migrating](docs/migrating.md): threading the World through, the
  substitutions, what still escapes.
- [Writing a simulation test](docs/writing-a-test.md): the harness,
  phases, turning an end-to-end test into a simulation test, histories,
  faults in your own fakes, replaying a failure.
- [Your own devices](docs/custom-devices.md): named devices (an HSM, a
  second disk), their fakes, the lifecycle, wrappers.
- [Your own faults](docs/custom-faults.md): declaring a fault on your
  devices, choosers, undo, overlapping injections.
- [Services you don't run](docs/services.md): service hosts reached by
  dst.Call across the network, outages and cuts, idempotency.
- [Escapes](docs/escapes.md): what the run fails on, what it warns of,
  -dst.strict, and dstlint's net.
- [Fault model](docs/fault-model.md): exactly what is simulated, and what
  isn't.
- [Guided exploration](docs/guided-exploration.md): when forking from rare
  runs pays, what to steer by, strikes, and how to tell whether it worked.
- [Worked example](docs/worked-example.md): hashicorp/yamux adopted from
  these docs alone, step by step, with the bug it found.
- [Research](docs/research.md): how other approaches to deterministic
  simulation compare.
- [Using with coding agents](site/start/agents.md): skills for adopting,
  writing tests, faking services and debugging seeds (`skills/`, also a
  Claude Code plugin), the site as llms.txt, and `-dst.json` records.

## Packages

| Package | What |
|---|---|
| [`dst`](dst) | the World and everything code uses from it |
| [`realworld`](realworld) | the production World: plain goroutines, `os`, `net`; `realworld.Default()` for entry points (`dst.Or` for a World that may be nil) |
| [`dsttest`](dsttest) | the runner: seeds, machines, faults, phases, invariants, replay; `Plants` shows each check catches its planted bug |
| [`dstbugs`](dstbugs) | switches for planted bugs and candidate fixes: on only with the `dstbugs` build tag, constant false otherwise |
| [`check`](check) | oracles: a linearizability checker, a KV model, a history recorder, a recovered-prefix model and self-identifying values |
| [`dsthttp`](dsthttp) | `net/http` servers and clients over the World's network |
| [`dstgrpc`](dstgrpc) | gRPC servers and clients over it (own module: depends on grpc-go) |
| [`dstlint`](dstlint) | the analyzer (own module: depends on x/tools) |
| [`examples`](examples) | six systems, each with planted bugs the runner must catch (own module) |
| [`experimental/shrink`](experimental/shrink) | experimental, outside v1 and with no compatibility promise: shrinks a failing path (fault classes, forks, fault events, the fault phase) |

The library module has no dependencies and needs Go 1.25.

## What it finds

Each example is a small, correct system plus switches for the classic
mistakes in it. The test asserts the correct one passes its seeds and
every planted bug is caught, for the right reason.

| Example | Planted bugs, all caught |
|---|---|
| [wal](examples/wal): checksummed write-ahead log | no fsync, no directory fsync, appending after a torn tail, a checksum that doesn't cover the length (zeros read as records; found only with holes) |
| [dedupe](examples/dedupe): exactly-once over retries | dedupe set in memory, "seen" logged separately from the effect |
| [objstore](examples/objstore): a fake object store with fault points, and a log client on it | blind retry after a timeout (duplicates), timeout reported as failure (lost ack), writes without an ETag precondition (lost update) |
| [heartbeat](examples/heartbeat): UDP failure detector | no sequence numbers (found only with UDP faults), sequence numbers that restart with the process, a monitor that learns members from heartbeats |
| [lease](examples/lease): lock service with leases and fenced writes | lease timed from the reply, no step-down, restarted server forgets, no drift margin, trusting the server's timestamp, no fencing (found only with pauses) |
| [gcounter](examples/gcounter): gossiped CRDT counter | merge by sum, rename without fsync |
| [twophase](examples/twophase): two-phase commit | participant decides alone, decision sent before logged, prepare not logged |
| [workerpool](examples/workerpool): bounded parallel map | `wg.Add` in the worker, goroutine leak on error, channel closed early |

Building them also found bugs in this library's own adapters and
harnesses.

## Adopted on real systems

Each adoption migrates an existing project onto a World (mostly
mechanically, with `dstmigrate`), models the faults inside its contract,
writes workloads and checks (each shown to fail on a bug planted for it),
and sweeps seeds. Every bug below has a test that fails on the original
code and passes with the fix; the forks' own records hold the evidence and
replay commands. Nothing has been reported upstream yet.

| Project | What it is | Found |
|---|---|---|
| [hashicorp/raft](https://github.com/prince776/raft/tree/dst) ([DST.md](https://github.com/prince776/raft/blob/dst/DST.md)) | Raft consensus (Consul, Nomad, Vault) | 15 bugs: a live majority that can never elect a leader (a lagging voter rejects the only candidate that could win); a crash inside bootstrap that strands a new server; a follower that trips over its own snapshot, rolls its state machine back, livelocks and panics (overlaps Antithesis's [#697](https://github.com/hashicorp/raft/issues/697)); a demoted leader that shuts down (a question for upstream); an unreadable newest snapshot that makes startup panic; a heartbeat handled off the main loop that sets a node's term back, on disk too (Antithesis's [#695](https://github.com/hashicorp/raft/issues/695), reached in ordinary sweeps on about 5% of seeds); a leadership transfer stuck on a channel send, after which the re-elected leader refuses every write (Antithesis's [#696](https://github.com/hashicorp/raft/issues/696), with its mechanism traced); a rejected pipelined append that deadlocks replication to that follower for good while heartbeats go on (the root cause of open [#612](https://github.com/hashicorp/raft/issues/612)); a snapshot install that keeps a log conflicting with the snapshot (Figure 13 rule 7, the other half of #697); a leader that keeps a configuration its log never got; a snapshot directory never fsynced, so a power loss keeps the snapshot and drops its files (open [#744](https://github.com/hashicorp/raft/issues/744), found once the disk could reorder directory changes); a failed append after a log truncation that leaves the follower's last index naming deleted entries, then a panic (a TODO in raft since 2016, never filed); and two that only guided exploration reached: a voter that a pending change removes holds the only copy of it and won't run, so no leader is ever elected (the code open [#635](https://github.com/hashicorp/raft/issues/635) asks about), and a transient read error on a snapshot's metadata that makes raft forget the snapshot, so a node restarts empty and votes away committed entries; and a follower whose snapshot index goes backwards when an install lands during its own snapshot, so as leader it resends one snapshot forever. Every fix is a switch on the `dst` branch; 6.20–6.23 also have tests on raft's own test helpers, with no simulation, that fail on upstream main ([drafts](https://github.com/prince776/raft/blob/dst/UPSTREAM-DRAFTS-6.19-6.23.md)). |
| [rosedb](https://github.com/prince776/rosedb/tree/dst) ([DST.md](https://github.com/prince776/rosedb/blob/dst/DST.md)) | Bitcask key-value store and its WAL | 11 bugs, 7 not reported before, most of them losing acknowledged data: no directory fsync for new segments; merge output never fsynced; a torn tail that makes Open fail or panic; iterators racing a merge; a Close racing a merge that installs an empty merge (every key lost); `BytesPerSync` ignored; an unfinished merge installed on the next Open; a finished merge deleted unsafely; and, under disk errors, a failed merge that keeps serving a half-built index, writing on after a failed fsync (fsyncgate), and a re-run merge install that deletes its own segments. Four reproduced on unmodified upstream with plain tests, fixes on `fix/*` branches. |
| [go-diskqueue](https://github.com/prince776/go-diskqueue) ([README](https://github.com/prince776/go-diskqueue#bugs-found)) | NSQ's disk-backed queue | 5 bugs: no directory fsync after the metadata rename; Close persisting metadata before syncing the data; a crashed run's file reused in place, then read as corrupt (no power loss needed); reading past a rolled file (known upstream, [#38](https://github.com/nsqio/go-diskqueue/issues/38), found unprompted); a second path to overwriting a crashed run's file. |
| [LLM-Tor](https://github.com/prince776/LLM-Tor) ([DST.md](https://github.com/prince776/LLM-Tor/blob/dst/DST.md)) | A backend's payment and anonymous-token flows | 10 findings, 8 fixed: payments credited twice on webhook redelivery; lost updates handing out free tokens or erasing payments; retries charged twice; tokens left unspent after a failure; provider errors saved as answers; moderation that missed text across chunk boundaries; two open protocol decisions about token epochs. |
| [cockroachdb/pebble](https://github.com/prince776/pebble/tree/dst) ([DST.md](https://github.com/prince776/pebble/blob/dst/DST.md)) | LSM key-value store (CockroachDB's storage engine) | 38 findings, each behind a fix switch and most with a plain test that fails on upstream master: a compaction that succeeds with no output and deletes all its inputs after one read error; an Open that serves, and builds new durable writes on, a MANIFEST record whose sync failed (the sequence upstream [#984](https://github.com/cockroachdb/pebble/issues/984) closed as stale); a checkpoint whose remote-object catalog collides with itself by name, so it never opens again; one flipped bit in the WAL's last block silently dropping acknowledged synced writes; MANIFEST corruption read as a clean end (#4560); a checkpoint under WAL failover that keeps an ingest and loses an earlier write (a second path to #6255); a failed catalog marker move that deletes the catalog the marker names, so the DB never opens again; flushes and blob rewrites that retry a failure in a hot loop; and descriptor and goroutine leaks on a dozen error paths. A benchmark of 13 upstream fixes: 7 found (one in part), against 0 at the frozen baseline. Guided exploration alone found three (a catalog handle leak, the catalog deletion above, a checkpoint marker leak), and showed two bugs outside search: #6229's one-push window, which guidance can approach but not hit, and fde0deb1, whose near-miss marker the explorer never forked from (markers are diluted among about 100 features). |
| [hashicorp/memberlist](https://github.com/prince776/memberlist/tree/dst) ([DST.md](https://github.com/prince776/memberlist/blob/dst/DST.md)) | Gossip membership and failure detection (SWIM, Lifeguard) | 11 findings, each with a test that fails upstream and, for all but two, a fix switch: an ack meant for a restarted node's previous process completes its new process's probe, so a dead node looks alive; `SendReliable` returns success for messages the receiver drops, against its "delivery is guaranteed" doc; events after `Shutdown` that leave the node lock held, hanging later calls; a reliable message to a node's old address delivered to whoever holds it now; a probe's TCP fallback that dials with no timeout; a meta no gossip packet holds, which makes `UpdateNode` wait forever and, accepted at Create, leaves the node's refutations to spread by push-pull alone; a `Join` under way at `Shutdown` that pushes stale state; `Node.State` never maintained; refutations racing `UpdateNode` and `Leave`; a data race on `Members()` (#306); and, with push-pull off, peers keeping a restarted node's old metadata indefinitely (incarnations restart). A benchmark of 11 open issues: none found blind; targeted, 5 found (#132, #149, #217/#140, #306). Guided exploration alone reached #312's mechanism (a gone node revived through a third party's state after every peer had detected the loss) and the creation-path half of the meta bug. |

Guided exploration ([docs](docs/guided-exploration.md)) found what plain
sweeps never reached: raft's 6.21 and 6.22, and in memberlist a revival
of a detected-lost node (the mechanism of upstream #312) and an oversized
meta accepted at Create.

Each adoption also hardened this library: kills that keep the page cache,
file locks, gray failure, clock offsets and drift, a faster goroutine
identity check, and dstmigrate's `os` file I/O all came from what one of
them needed.

## How it works

Every simulated goroutine is a real goroutine, but only one runs at a
time: each World operation hands a baton back to the scheduler, which
picks the next runnable goroutine using the seed. Virtual time advances
only when every goroutine is blocked, straight to the next timer. Machines
group goroutines with a disk and a network host; crashing one kills its
goroutines without running defers and drops what its disk hadn't made
durable. At the end of the run every goroutine that hasn't returned stays
parked for good: no goroutine that doesn't return ever runs its defers,
as no killed process does.

Faults are named and declared with package `fault`'s public API:
scheduled ones (`host.crash`, `link.cut`, `process.terminate`,
`clock.step`), per-call ones a device asks about (`disk.errors.fsync`,
`link.udp-loss`) and properties (`link.slow`, `disk.slow`). A test
enables them in a `fault.Mix`, overrides their settings with `Set`,
bounds them with `Limit(fault.MaxDown(1))`, and declares its own with
the same API, which gets the same swarm draws, markers, timeline entries
and report lines. [docs/fault-model.md](docs/fault-model.md) says
exactly what can and can't happen.

Because the code under test is ordinary Go, the same package runs in
production on the real World, and the same contract suite runs against
both Worlds to keep them honest.

## Limits

- **Only what goes through the World is simulated.** A dependency that
  starts its own goroutines, sleeps or does I/O escapes. The simulator
  notices a goroutine that blocks outside it (a watchdog) and runs that
  differ (the determinism check), and `dstlint` flags escapes in your own
  code; libraries need an adapter like `dsthttp`.
- **Package-level variables aren't per process.** A simulation is one Go
  process: every simulated process shares them, and a restarted process
  sees what the dead one left. Keep state in instances the process
  makes; `dstlint` reports package-level variables written outside
  `init`.
- **Map iteration order** can't be controlled. If it decides behaviour,
  the determinism check reports the seed; sort the keys.
- **Exploration is random**, not exhaustive: rare interleavings need many
  seeds. Run a long sweep nightly (`-dst.seeds=20000`).
- **Not modelled yet:** bandwidth limits; a failed fsync's pages being
  evicted.
- **Goroutine identity reads the runtime's internals.** To tell
  goroutines apart, the kit reads a goroutine's g pointer with two
  instructions of assembly on amd64 and arm64, and parses
  `runtime.Stack`'s first line elsewhere (about 2µs, under the runtime's
  print lock). A Go release that changes either breaks the simulation's
  identity checks; both paths are tested in CI on Go 1.25 and the latest
  stable (`internal/goid`), so the day it happens is known.
- **Overhead in production** is std plus one branch: each primitive is
  its std counterpart behind one inlined flag check, allocating what std
  does (uncontended Mutex, RWMutex, WaitGroup and Once within noise of
  sync's; a channel round trip about 268ns against 247ns raw). The
  exceptions are measured and tested: a Timer or Ticker is one small
  allocation more, Cond.Signal and `dst.Call` one call frame more (about
  1.3ns), and `dst.Select` uses reflection (about 290ns against 53ns
  native), where `dst.Select2` and `dst.Select3` are native (about 61ns;
  a callback that captures variables costs one allocation). Every number,
  with the machine, the Go release and how to rerun it, is in
  [docs/perf.md](docs/perf.md); `scripts/perf.sh -ref` fails if a
  release makes the real World slower.

## Status

Pre-release: v0.3.0 will be the first public release. Until v1.0.0 a
minor release may break the API, and the [changelog](CHANGELOG.md) lists
every breaking change ([compatibility](docs/compatibility.md)).
Apache-2.0.
