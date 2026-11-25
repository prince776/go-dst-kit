# go-dst-kit: project plan

Status: `[x]` done, `[~]` in progress, `[ ]` not started. Updated at every
checkpoint. The newest checkpoint note is at the bottom.

## Goal

A production-quality Go library for deterministic simulation testing (DST)
in the TigerBeetle/FoundationDB style:

- application cores are sans-IO state machines;
- the outside world reaches them only through `platform` interfaces;
- a seeded, single-threaded simulator drives them under adversarial faults;
- oracles check them, and failures replay exactly from a seed.

It is built and documented with the PAP methodology. Contracts live in doc
comments, laws are verified by tests shown to fail, and the System view is
kept in `.sys/`.

## Decisions (owner: Prince, 2026-11-25)

| Topic | Decision |
|---|---|
| Approach | interface injection / sans-IO (TigerBeetle style), not runtime control |
| Name / module | `go-dst-kit`, `github.com/prince776/go-dst-kit`, root package `dstkit` |
| License | Apache-2.0 |
| Go version | library: Go 1.25, zero dependencies; examples: separate module, Go 1.26 |
| Linearizability | own checker in `check` (no porcupine), verified against brute force |
| etcd raft | examples use v3.7.0 plus a local one-function patch (`Config.Rand`); no upstream PR |
| Publishing | nothing is pushed to GitHub until Prince asks |
| `sys` | runs are OK; incremental and cached, never `--fresh`, `--plan` first. Refresh the view after each substantial chunk of work, not after every small edit (the code is early and unstable) |
| PAP / `sys` | fix bugs and add tooling in PAP freely when this project needs it |

## Architecture (target)

```
go-dst-kit/                       module github.com/prince776/go-dst-kit (Go 1.25, no deps)
  dstkit (root)    seed runner: Sweep, Replay, CheckDeterminism, reports
  platform/        the interfaces apps depend on: FS, File, Transport, Clock, Rand
  platform/platformtest/  contract tests every FS implementation must pass (fake and real)
  osplatform/      real implementations: OS files (fsync, dir sync), clock, rand
  sim/             kernel: seeded PRNG with Fork, event loop (time+seq order), timers,
                   trace fingerprint and checkpoints
  simfs/           crash-prone disk: unsynced loss, torn appends, dir-sync semantics,
                   power loss inside I/O calls
  simnet/          packet network: latency, loss, duplication, reordering, partitions
  check/           oracles: linearizability checker, KV model, history recorder,
                   coverage ("sometimes") counters
  docs/            guides
  examples/        module .../examples (Go 1.26)
    workerpool/    goroutine worker pool converted to a state machine: sim + real executors
    raftkv/        etcd raftexample adopted: node, WAL, snapshots
      clustersim/  cluster harness: swarm options, nemesis, workload, oracles
      server/      production driver: real files, HTTP between peers
      cmd/         raftkv-sim (sweep/replay), raftkv-server
      upstream/    the original raftexample, for diffing
    third_party/raft/  etcd raft v3.7.0 plus the patch
```

## Phases

### 0. Research and prototype
- [x] Industry research (TigerBeetle, FDB, Antithesis, Polar Signals, S2, gosim, Go proposals, Zig)
- [x] Prototype: raftexample adopted plus a VOPR-style simulator (`go-dst`)
- [x] Found 3 real bugs (duplicate apply, commit < snapshot on restart, WAL gap after snapshot install), plus raftexample's own non-linearizability
- [x] 4 planted bugs caught; harness gap (no crash mid-I/O) found and fixed

### 1. Restructure into the library
- [x] Layout: two modules, packages as above, LICENSE
- [x] `platform` (+ Clock), `osplatform`
- [x] `sim` (loop with cancellable timers, rand), `simfs`, `simnet` (endpoint as `platform.Transport`)
- [x] `check`: own linearizability checker, KV model, history, coverage
- [x] `dstkit`: Sweep / Replay / CheckDeterminism
- [x] Port raftkv to the library and raft v3.7.0; remove porcupine
- [x] Library builds and tests on Go 1.25.0; examples on 1.26
- [x] Full sweep green and deterministic (5000 seeds × 2 runs, 90 simulated hours)
- [x] Unit tests pin the simulator's fixes: WAL gap (seed 2891), commit-to-snapshot (seed 1547), exactly-once apply, log-hole refusal

### 2. Day-0 harness
- [x] `git init`, commit per step (local only)
- [x] `CLAUDE.md`: the repo map and rules (no goroutines/clock/os/net in deterministic code; verify on change; `sys check --since`)
- [x] CI workflow: vet, tests on 1.25 and stable, examples, 300-seed sweep with determinism, mutants, `sys check`, nightly 20k sweep
- [x] `.sys/watch` (Prince owns all, depth product)
- [ ] `dstlint`: analyzer banning nondeterministic calls in marked packages (stretch)

### 3. Contracts and docs
- [x] PAP doc comments on every package and core type (What, Verified, Assumes, Children, Depends on)
- [x] README (what, why, quick start, the approach, comparison with other approaches)
- [x] `docs/goroutines-to-state-machines.md` (incl. the worker pool, 8 workers, executors)
- [x] `docs/adopting-incrementally.md`
- [x] `docs/fault-model.md` (what simfs/simnet do and deliberately don't model)
- [x] `docs/writing-a-harness.md` (oracles, swarm, liveness phase, planted bugs, coverage)
- [x] `docs/research.md` (state of the industry, from phase 0)
- [x] Runnable `Example` functions (`ExampleSweep`)
- [x] `examples/workerpool`: goroutine pool as a state machine (8 laws, 9/9 mutants)

### 4. Verification by return
- [x] `simfs` (first: a fake disk more forgiving than a real one makes every test lie). Laws over every short op sequence; contract tests shared with `osplatform`
- [x] `sim` loop and rand
- [x] `simnet`
- [x] `check` linearizability: agrees with brute force on 20k random small histories
- [x] `dstkit` runner: detects planted nondeterminism
- [x] raftkv top layer: the existing oracles, linked as evidence
- [ ] Mutation pass below the verified layers (`Covered:` notes)
- [ ] Independent bug hunt by a separate agent (ask Prince first)

### 5. View and audit
- [x] `sys view` / `explain` / `group` / `graph` and `.sys/view.json` committed ($2.90; 71 Systems, 61 verified + 212 inferred laws)
- [ ] `sys decisions --plan`, then a run; short audit for Prince in `sys ui`
- [x] Show the current architecture and laws in `sys ui`

### 6. PAP
- [ ] Log as a PAP experiment (first greenfield library under the method)
- [~] Fix any `sys` problems found: `dir/...` in laws/check, markdown shows why a law fails (done, pushed to private PAP)
- [ ] Commit to PAP (never the public systems-viewer mirror)

### Later
- [ ] Async disk I/O model (completions as events, reordering of in-flight writes)
- [ ] Bit rot, misdirected writes (storage fault atlas)
- [ ] Generic real transport in `osplatform`
- [ ] raftkv: membership changes, ReadIndex reads
- [ ] Try it on one of Prince's own Go projects

## Checkpoints

- **2026-11-25 (1):** plan written. Repo renamed to `go-dst-kit` and split into library + examples; etcd raft v3.7.0 vendored with the patch. Writing the library packages next.
- **2026-11-25 (2):** library restructured and building on Go 1.25.0 with zero deps; examples on raft v3.7.0; porcupine replaced by our own checker. Sweep of 5000 seeds, each run twice: 0 failures, 0 nondeterminism, 3 inconclusive linearizability checks (search budget), 90 simulated hours in 11.5 min (474x). Verified with tests shown to fail: `sim` 10 laws (17/17 mutants killed), `simfs` 9 laws (12/12), `simnet` 5 laws (6/6); `check` tests pass, mutants running. Mutation runner rewritten in Go (`internal/tools/mutate`). Two survivors sharpened laws (`[seeds-differ]`, fingerprint label/value collision); new law `[crash-is-deterministic]`.
- **2026-11-25 (3):** library verified: 53 laws in `sys check`, 75 mutants killed across library and examples (`go run ./internal/tools/mutate`). The simulator's raftkv fixes are pinned by unit tests. Harness (CLAUDE.md, CI, watch file), README and five guides written; `examples/workerpool` added. Two `sys` fixes pushed to private PAP. Generating the first `sys view` (estimate $5–7.50 + explain).
- **2026-11-25 (4):** first System view committed ($1.87 view + $0.99 explain + $0.04 group). `sys ui` running locally. Next: Prince reviews the view; `sys decisions --plan`; PAP experiment log; mutation pass below the verified layers; independent bug hunt (needs Prince's OK).
- **2026-11-25 (5):** per Prince: `sys` out of CI (local step only). `simfs.Ordered` (ext4 data=ordered-like global prefix) with an independent model checked both ways; clustersim picks a disk mode per seed; 1000-seed sweep clean (ordered loss hit 1081 times). Worker pool redesigned the TigerBeetle way: one `Capacity` bound over everything in flight (incl. retries and untaken results), full = asserted precondition, blocking `Runner.Submit(ctx, job)` for callers. Pending Prince: which small bug-finding examples to build (wal, lease, dedupe, gcounter, twophase); the 3 inconclusive seeds.
- **2026-11-25 (6):** Prince: build bug-finding examples in order wal, dedupe, lease, then gcounter and twophase. Deferred by Prince (later): the 3 inconclusive seeds (list them in the sweep; more keys when many clients; not a CI failure) and the independent bug hunt.
