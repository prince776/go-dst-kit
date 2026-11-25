# go-dst-kit

A Go library for deterministic simulation testing (DST), TigerBeetle and
FoundationDB style. The plan and status: `PLAN.md`. The method: `docs/`.

## Map

| Path | What |
|---|---|
| `dstkit.go` | seed runner: `Sweep`, `Replay`, `CheckDeterminism` |
| `platform/` | the interfaces a simulatable component may use (FS, Transport, Clock, Rand) |
| `platform/platformtest/` | contract tests every FS implementation must pass |
| `osplatform/` | real implementations |
| `sim/` | event loop, seeded rand, fingerprint |
| `simfs/`, `simnet/` | crash-prone disk, unreliable network |
| `check/` | linearizability checker, KV model, history, coverage |
| `internal/tools/mutate/` | mutation runner for law tests (`scripts/mutants.txt`) |
| `examples/` | separate module (Go 1.26): raftkv (etcd raftexample adopted), workerpool |

Two modules: the library (`go.mod`, Go 1.25, **no dependencies**, keep it
that way) and `examples/` (Go 1.26, etcd raft v3.7.0 + `examples/third_party/raft-determinism.patch`).

## Rules

- **Deterministic code** (everything a simulation drives: `sim`, `simfs`,
  `simnet`, `check`, and components under test) never starts a goroutine,
  reads the wall clock, uses `math/rand`/`crypto/rand`, touches `os`/`net`,
  or lets map iteration order reach anything observable (sort keys). Only
  `dstkit.Sweep`, `osplatform` and production drivers may.
- **Laws (PAP).** Contracts live in doc comments: `Verified:` laws each have
  a `TestLaw_<Id>` test (or a `Verifies: [id]` line) **and a mutant in
  `scripts/mutants.txt` that the test kills**. `Laws:` and `Decisions:`
  are Prince's; never add, reword or move them without his OK. A law's
  first sentence is the law, at most 20 words; the rest is detail.
- **On every change:** new or changed caller-facing behaviour gets a
  verified law, a test and a mutant in the same change. Before committing:
  ```sh
  go vet ./... && go test ./...                         # library, on Go 1.25 (GOTOOLCHAIN=go1.25.0)
  (cd examples && go vet ./... && go test ./...)        # examples, Go 1.26
  go run ./internal/tools/mutate <path prefix>          # mutants of what you touched
  sys check ./...                                       # laws linked to passing tests
  sys check --since <base> ./...                        # written laws changed or removed
  ```
- **The System view** (`.sys/view.json`) is refreshed incrementally after
  each substantial chunk of work, not after every small edit (the code is
  young). Never `--fresh`; `--plan` first, report the cost. Don't hand-edit
  it.
- **Simulator findings:** a bug a seed finds gets fixed *and* pinned by a
  unit test with a mutant (see `examples/raftkv/node_test.go`).
- **Commits** are local; nothing is pushed until Prince asks.
