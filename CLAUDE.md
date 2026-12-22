# go-dst-kit

Deterministic simulation testing for ordinary Go: code takes a
`*dst.World` (real in production, simulated in tests) for everything that
waits or is nondeterministic. User docs: the site (`site/`, the only copy) and
`README.md`. Changes: `CHANGELOG.md`; releasing: `RELEASING.md`;
day-to-day testing: `CONTRIBUTING.md`.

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
| `internal/simworld/` | wires devices into simulated Worlds, hosts and processes; mounts several disks into one tree |
| `internal/worldtest/` | the contract suite run against both Worlds |
| `internal/points/` | fault-point registry behind `dst.Inject` and `dst.Buggify`, and `dst.Work`'s times |
| `internal/execution/` | worker processes: the parent hands seeds to a pool, budgets, the wire format |
| `internal/bundle/` | the failure bundle's format and its timeline page |
| `internal/determinism/` | the golden: 32 seeds' histories pinned across platforms and Go versions |
| `internal/fsmodel/` | an independent POSIX reference model the disk is checked against |
| `internal/goid/`, `internal/cthread/` | goroutine identity; a C-thread helper for the scheduler's tests |
| `internal/worldhook/`, `internal/runhook/`, `internal/plantcount/` | small hooks that keep a constructor, the runner and plant counters out of the public API |
| `fault/` | the fault API: `Fault`/`Injector`, `Scheduled`/`PerCall`/`Property`, params (`Every`, `Lasting`, `Size`, `Level`, `Chance`), `Mix` (`Enable`/`With`/`Set`/`Off`/`Limit`), `Either`/`Together`/`Then`, `Group`, targets and choosers |
| `fault/faults/` | the built-in faults (`host.*`, `process.*`, `link.*`, `disk.*`, `clock.*`, `service.outage`), declared on `fault`'s public API only |
| `internal/injector/` | runs a run's faults: resolving a `Mix` (per-fault streams, groups, limits, per-call and property answers) and the scheduled-fault loop (turns, numbering, strikes, triggers, Undos) |
| `dsttest/` | the runner: hosts, processes, named devices, services (`h.Host`, `h.Process`, `h.Service`); seeds, the fault phase, phases, invariants, the timeline, replay |
| `dsttest/shrink/` | looks for a smaller failing run (experimental) |
| `dst/dstbugs/` | switches for planted bugs, importable from production code |
| `dsttest/check/` | linearizability checker, KV model, World-timed History |
| `integration/dsthttp/` | net/http over the World (core module) |
| `integration/dstgrpc/` | gRPC over the World (own module: grpc v1.84.0, the last for Go 1.25) |
| `integration/x/` | errgroup, semaphore, rate, dstslog (own module: x/sync, x/time; experimental, outside the stability promise) |
| `dstlint/` | the linter and `dstmigrate` (own module: x/tools, Go 1.26); one substitution table in `dstlint/internal/subst` drives both and the site's table |
| `cmd/dst/`, `cmd/dstbench/` | the CLI for bundles (explain, trace, diff, replay, timeline); the benchmark tool |
| `tools/oracle/crash/` | a manually run job that crashes real file systems and records what they can do |
| `tools/` | `testfast` (after every edit), `ci-gate.sh` (CI's lanes locally), `checklaws`, nightly and release scripts |
| `skills/` | procedures for coding agents; CI checks what they name exists |
| `examples/` | own module: the tutorial's chapters, small examples of classic mistakes, larger systems, and user-written devices (`blobfs` a disk, `hubnet` a network, `hsm`); see `examples/README.md` |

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
  in doubt, break the code by hand once and watch the test fail.
  `checklaws` must pass. A law that guards a boundary (`[public-face]`,
  the real World as a passthrough, zero dependencies) is never weakened
  or given an exception. `Decisions:` are the maintainer's.
- **The built-in disk and network are only the default devices.** Nothing
  in the kit reaches `device/simdisk` or `device/simnet` through anything
  a user-written device couldn't implement: no internal hooks, no type
  assertions on their types. What they need goes through a public
  interface (`device.Releaser`, a `dst` helper asserting a small
  interface).
- **Built-ins get no special treatment, ever.** Every kit feature
  (faults, detectors such as lockdep and race detection, coverage,
  explain, the timeline) must work the same for a user-written device,
  service fake or named device as for the built-in ones. A feature never
  relies on code, hooks or annotations inside the built-in devices that a
  user's device would have to copy. It sits at the boundary every device
  goes through (the World layer). A design that is correct only for
  simdisk and simnet is wrong. Prove it with a user-style device in the
  feature's tests.
- **Testing** (details in `CONTRIBUTING.md`): after every edit,
  `testfast`; before pushing, `testfast --race`.
  The gate for a branch is its own CI run. `tools/ci-gate.sh` runs
  CI's lanes locally when needed. A change that moves seed histories
  fails `internal/determinism`; re-record its golden only on purpose,
  with a CHANGELOG line.
- **Examples** pair a correct system with `Bugs` switches for classic
  mistakes; the test asserts the correct one passes and each bug is caught
  for the right reason.
- **Propose before building**: changes to public API or architecture
  start as an issue or design note agreed with the maintainer.
- **Branches and releases.** Work on a branch and push it early; `main`
  moves only by a reviewed merge of a branch whose CI is green. Never
  force-push a shared branch. No tags, GitHub releases, Pages deploys or
  repository settings changes without the maintainer's explicit yes.
- **Commit messages** carry no AI co-author or session trailers.
