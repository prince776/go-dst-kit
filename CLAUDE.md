# go-dst-kit

Deterministic simulation testing for ordinary Go: code takes a
`*dst.World` (real in production, simulated in tests) for everything that
waits or is nondeterministic. User docs: the site (`site/`), `README.md`,
`docs/`. Changes: `CHANGELOG.md`; releasing: `RELEASING.md`. (The old
`PLAN.md`/`PROPOSAL.md` are in git history.)

## Map

| Path | What |
|---|---|
| `dst/` | the World API: goroutines, Chan, Select, time, sync, context, rand, FS, Net |
| `realworld/` | the production World |
| `internal/sched/` | the baton scheduler: one goroutine at a time, seeded choices, virtual time, machines |
| `sim/` | what the simulation and a component tell each other: `Env` up (World, Rand, Happens/Has, After, CrashSelf, Mark); `Crasher`, `ProcessWatcher`, `Restarter`, `Describer` down; `Host`; the lifecycle order |
| `device/` | the shapes of a disk and the network fabric, and the optional interfaces the runner looks for (Staller, Filler, Corrupter) |
| `device/simdisk/`, `device/simnet/` | the built-in devices, on the public API only: crash-prone disk; network with TCP-like streams and UDP |
| `device/devicetest/` | contract suites for any FS or Net, simulated or real |
| `internal/devenv/` | implements `sim.Env` over the scheduler |
| `internal/simworld/` | wires devices into simulated Worlds and machines |
| `internal/worldtest/` | the contract suite run against both Worlds |
| `internal/points/` | fault-point registry behind `dst.Inject` and `dst.Buggify` |
| `fault/` | the fault API: `Fault`/`Injector`, `Scheduled`/`PerCall`/`Property`, params (`Every`, `Lasting`, `Size`, `Level`, `Chance`), `Mix` (`Enable`/`With`/`Set`/`Off`/`Limit`), `Either`/`Together`/`Then`, `Group`, targets and choosers |
| `faults/` | the built-in faults (`host.*`, `process.*`, `link.*`, `disk.*`, `clock.*`, `service.outage`), declared on `fault`'s public API only |
| `internal/injector/` | runs a run's faults: resolving a `Mix` (per-fault streams, groups, limits, per-call and property answers) and the scheduled-fault loop (turns, numbering, strikes, triggers, Undos) |
| `dsttest/` | the runner: hosts, processes, named devices, services (`h.Host`, `h.Process`, `h.Service`); seeds, the fault phase, phases, invariants, the timeline, replay |
| `check/` | linearizability checker, KV model, World-timed History |
| `dsthttp/` | net/http over the World |
| `dstgrpc/` | gRPC over the World (own module: grpc v1.84.0, the last for Go 1.25) |
| `dstlint/` | analyzer for `//dst:simulated` packages (own module: x/tools) |
| `examples/` | own module: wal, dedupe, lease, heartbeat, objstore, gcounter, twophase, workerpool, consumer, sidecar, hsm (a full custom device, fault and service), payments, quickstart, blobfs (a third-party disk), hubnet (a third-party network) |

The library module (`go.mod`, Go 1.25) has **no dependencies**; keep it
that way. Public APIs must not expose `internal/` types.

## Rules

- **Simulated code** (the examples, and anything marked `//dst:simulated`)
  uses the World for goroutines, channels, select, time, locks that wait,
  contexts with timers, randomness, files and the network, and never lets
  map iteration order reach anything observable (sort keys). `dstlint`
  checks the World substitutions, map order included (its map-order rule).
- **Library internals** that the simulation drives (`internal/sched`,
  `device/simdisk`, `device/simnet`) must be deterministic given the seed: no wall clock,
  no global rand, sorted iteration.
- **Laws (PAP).** Contracts live in doc comments. Each `Verified:` law has
  a test marked `// Verifies: [id]` with a `// Fails if:` line, and the
  test must be able to fail: a negative case in the same test, or an
  independent model checked in both directions. No mutants file. When
  in doubt, break the code by hand once and watch the test fail. `Laws:`
  and `Decisions:` are Prince's; never add, reword or move them without
  his OK.
- **Before committing:**
  ```sh
  GOTOOLCHAIN=go1.25.0 go vet ./... && go test ./...      # library
  (cd dstgrpc && go test ./...) ; (cd dstlint && go test ./...)
  (cd examples && go test ./...)
  go test -race ./...                                      # for scheduler or adapter changes
  ```
- **Examples** pair a correct system with `Bugs` switches for classic
  mistakes; the test asserts the correct one passes and each bug is caught
  for the right reason.
- **The System view** (`.sys/view.json`) is refreshed incrementally after
  substantial work. Never `--fresh`; `--plan` first and report the cost.
  Don't hand-edit it. sys is not part of CI.
- **Propose before building**: a new milestone's architecture and
  verification goals are agreed with Prince first.
- **Commits** are local; nothing is pushed until Prince asks.
