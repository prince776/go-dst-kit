# go-dst-kit

Deterministic simulation testing for Go, in the style of FoundationDB and
TigerBeetle. Run your whole distributed system (every node, the network,
the disks and the clock) in one process on one thread, where a single seed
decides every delay, crash and random choice. Sweep thousands of seeds;
when one fails, replay it exactly.

```
go get github.com/prince776/go-dst-kit
```

Go 1.25 or later. No dependencies.

## How it works

Your component is written as a **state machine**: no goroutines, no clock,
no direct I/O. It is driven by method calls (a tick, a message, a request)
and acts on the world only through the interfaces in `platform`:

```go
type FS interface        { Create, OpenAppend, ReadFile, Rename, Remove, SyncDir, ... }
type Transport interface { Send(to uint64, p []byte) }
type Clock interface     { Now() time.Time }
type Rand interface      { Intn(n int) int; Uint64() uint64 }
```

In production, `osplatform` implements them and a small driver goroutine
feeds the state machine. In tests, the simulator does:

| Package | What it is |
|---|---|
| `sim` | a single-threaded event loop with a virtual clock, a seeded random generator, and a fingerprint of the run |
| `simfs` | a crash-prone disk: unsynced writes lost, torn appends, directory changes lost without a directory fsync, power loss in the middle of any I/O call |
| `simnet` | an unreliable network: latency, loss, duplication, reordering, symmetric and one-way partitions |
| `check` | oracles: a linearizability checker, a key-value model, a history recorder for client operations with unknown outcomes, coverage counters |
| `dstkit` | the runner: `Sweep` seeds in parallel, `Replay` one, `CheckDeterminism` |
| `platform/platformtest` | contract tests that fakes and real implementations must both pass |

If your logic lives in goroutines today, `docs/goroutines-to-state-machines.md`
shows how to convert it (including a worker pool with N real workers) without
losing any parallelism in production.

## Quick start

A harness is one function: build a world from a seed, run it, check it.

```go
func run(seed uint64) dstkit.Outcome {
	r := sim.NewRand(seed)
	loop := sim.NewLoop()
	net := simnet.New(loop, r.Fork(), 2, simnet.Options{
		MinLatency: time.Millisecond, MeanLatency: 20 * time.Millisecond,
		LossProb: 0.1, DupProb: 0.2,
	}, func(from, to uint64, p []byte) { nodes[to].Receive(from, p) })
	// ... start nodes, schedule the workload and faults as loop events ...
	loop.RunUntil(time.Minute, nil)

	out := dstkit.Outcome{Seed: seed, Fingerprint: loop.Fingerprint(),
		Checkpoints: loop.Checkpoints(), Steps: loop.Steps(), SimTime: loop.Now()}
	if !invariantHolds() {
		out.Err = fmt.Errorf("...")
	}
	return out
}

rep := dstkit.Sweep(run, dstkit.SweepOptions{Count: 1000, CheckDeterminism: true})
```

The complete version is `example_test.go`. A real one is
`examples/raftkv/clustersim`.

## Examples

`examples/` is a separate module (Go 1.26), so the library stays
dependency-free.

- **`raftkv`**: etcd's raftexample, a replicated key-value store on the
  production etcd raft library, adopted for simulation. Its harness swarms
  fault rates per seed, crashes nodes (including mid-I/O), partitions the
  network, checks one leader per term and identical logs on every step,
  checks the client history for linearizability, and requires convergence
  after the faults stop.
  ```
  cd examples
  go run ./raftkv/cmd/raftkv-sim -seeds 1000            # sweep
  go run ./raftkv/cmd/raftkv-sim -seed 42 -v            # replay one seed with a full event log
  go run ./raftkv/cmd/raftkv-sim -bug send-before-persist  # plant a bug; watch it get caught
  ```
  The same node runs for real with `raftkv-server`, over HTTP and real files.
  The simulator found three bugs in the port (a duplicated proposal applied
  twice, a restart failure after a snapshot install, a WAL replay crash) and
  showed that raftexample's original read and write semantics aren't
  linearizable.
- **`workerpool`**: a goroutine worker pool rewritten as a state machine,
  with a real 8-goroutine executor and a simulated one.

## Documentation

| Guide | |
|---|---|
| `docs/goroutines-to-state-machines.md` | the core transformation, with the worker pool |
| `docs/adopting-incrementally.md` | bringing DST into an existing codebase step by step |
| `docs/writing-a-harness.md` | harness structure, oracles, swarm testing, testing the harness |
| `docs/fault-model.md` | what the simulated disk and network do, and don't |
| `docs/research.md` | how FoundationDB, TigerBeetle, Antithesis, S2, gosim and others do it, and why this approach |

## How it's tested

The contracts live in doc comments (`Verified:` sections). Each law has a
test, and each test is shown to fail when the code it protects is broken:
`scripts/mutants.txt` lists the mutations and `go run ./internal/tools/mutate`
checks that every one is caught. `simfs` is checked against an independent
model of what POSIX allows after a crash, in both directions (nothing
illegal happens, and everything legal does). The linearizability checker
is checked against brute force.

## License

Apache License 2.0. See `LICENSE`.
