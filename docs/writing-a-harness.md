# Writing a harness

A harness is a `dstkit.RunFunc`: build a simulated world from a seed, run
it, judge it, and return a `dstkit.Outcome`. `examples/raftkv/clustersim`
is a complete one, and `examples/workerpool/pool_test.go` a small one.

## Shape

```go
func run(seed uint64) dstkit.Outcome {
	r := sim.NewRand(seed)
	opts := swarm(r.Fork())                 // 1. parameters from the seed
	loop := sim.NewLoop()
	net := simnet.New(loop, r.Fork(), n, opts.Net, deliver)
	disks := ...simfs.New(r.Fork()) per node // 2. the world, one fork per subsystem
	start nodes; schedule faults and the workload as events
	loop.RunUntil(opts.Safety, failed)       // 3. faults on
	heal; restart everything; stop faults
	loop.RunUntil(opts.Safety+opts.Liveness, failed) // 4. faults off: must converge
	check the history and convergence        // 5. oracles
	return dstkit.Outcome{Seed: seed, Err: ..., Fingerprint: loop.Fingerprint(),
		Checkpoints: loop.Checkpoints(), Steps: loop.Steps(), SimTime: loop.Now(), Coverage: cov}
}
```

Then `dstkit.Sweep(run, dstkit.SweepOptions{Count: 1000, CheckDeterminism: true})`.

## Rules that matter

**Fork randomness per subsystem.** One `sim.Rand` per node, network, disk
and workload, all forked from the seed. Changing how much randomness one
part draws then doesn't reshuffle the others. Add new knobs at the end of
your swarm function, and prefer `Chance(0)` (which draws nothing) as the
"off" value, so existing seeds keep their meaning.

**Swarm the fault rates.** Pick rates per seed, and switch whole fault
classes off for some seeds (`clustersim.Swarm`). Uniform chaos everywhere
hides behaviours that only appear when one kind of fault dominates.

**Trace what matters.** Call `loop.Trace` for every message, apply, reply
and fault. The fingerprint is how `CheckDeterminism` notices
nondeterminism, and checkpoints localize it.

**Turn panics into failures.** Recover around every call into the
component and report the panic with the seed. Assertions in the component
then become failing seeds instead of crashed test binaries.

**Treat `simfs.ErrPowerLoss` as a crash, not a failure.** Recover it, call
`Crash` on the node's disk, drop the node, and restart it later.

**Copy, don't share.** Nodes talk only through `simnet`, which copies
payloads. Never hand one node a pointer into another.

## Oracles

- **From inside (protocol-aware):** invariants checked on every step with
  full visibility, for example at most one leader per term and the same
  entry at each index (`clustersim` invariants).
- **From outside:** record every client operation in a `check.History`,
  with timeouts as `Abandon` (unknown outcome), and check
  `check.Linearizable` at the end. Give writes unique values so stale reads
  are detectable.
- **Liveness:** after the faults stop, clients must succeed and replicas
  must converge to the same state.
- **Coverage:** `Coverage.Hit` at every interesting path (a torn write
  recovered, a snapshot installed, a leader elected). Report it after a
  sweep, with `!` for sites never reached; an unreached site is untested.

## Test the harness

A green sweep means nothing until the harness has caught a planted bug.
Keep known-bad behaviours behind flags in the component (`raftkv.Bugs`)
and require that a band of seeds catches each one
(`TestLaw_CatchesPlantedBugs`). This is how the raftkv harness found that
it couldn't crash a node in the middle of handling an event, which hid
every send-before-persist bug, and gained `IOCrashProb`.

When a seed finds a real bug, fix it and pin the fix with a unit test, so
the fix doesn't depend on the simulator happening to reach that seed
again (`examples/raftkv/node_test.go`).
