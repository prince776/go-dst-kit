# Changelog

## Unreleased: v0.3.0, the first release

v0.3.0 is the first release of go-dst-kit. Earlier tags (v0.1.0 and
v0.2.x) were unreleased and are retracted.

### What it is

go-dst-kit is deterministic simulation testing for ordinary Go. Code
takes a `*dst.World` — real in production, simulated in tests — for
everything that waits or is nondeterministic: goroutines, channels,
select, time, locks, contexts, randomness, files and the network. A
test runs a whole cluster in one process under crashes, power loss,
partitions and disk errors. One seed decides every choice, so a failing
seed replays step for step.

### The modules

| Module | What it holds |
|---|---|
| `github.com/prince776/go-dst-kit` | the kit: `dst`, `dsttest`, `fault`, `sim`, `device`, `realworld`, `dsttest/check`, `dst/dstbugs` |
| `.../integration/dstgrpc` | gRPC over the World |
| `.../integration/x` | World versions of `errgroup`, `semaphore`, `rate` and a `slog` handler (experimental) |
| `.../dstlint` | the linter and `dstmigrate`, the migration tool |

The core module has no dependencies and needs Go 1.25. `dstlint` and
`dstmigrate` need Go 1.26 (they read the go command's export data
through x/tools).

### What a test looks like

A test is hosts, processes and services, declared with the runner
(`dsttest`). Each host boots its processes; the workload drives them;
checks (`Always`, `Final`, `Sometimes`, `Failf`) judge what happens.
Assertions and existing test helpers run inside the simulation through
`h.T(check)`, a `testing.TB` for one seed: testify's `require` and
`assert`, `t.Fatalf`, a helper's `t.Helper` and `t.Cleanup` fail the
seed under the check's name, and `FailNow` ends the simulated goroutine
that called it. Simulated code that misuses the test function's own `t`
fails the seed rather than passing: a `runtime.Goexit` (`t.FailNow`,
`require.*`) from a goroutine of the run, including an `Always` check,
which used to hang the run, and a `t.Errorf`, which a worker process
used to drop.
Faults are declared in package `fault` and enabled by name
(`fault.Enable("host.power-loss", "link.cut")`, or groups such as
`faults.PowerLossEffects()`). Every seed runs in a worker process and
draws its own fault mix, its own schedule and its own timings.

A call to a service (`dst.Call`) goes to a host that stands for
something outside the cluster — a payment provider, a cloud API — with
a fake standing in for it. The operation is
`func(ctx context.Context) (T, error)`: the context `Call` hands it
carries the service host's World, with no cancellation from the caller,
so a request the service received is finished even when the caller
gives up (the caller still gives up at its own deadline). The work is
the service host's: a crash, power loss or kill of the service host
ends the in-flight work and its effect never lands; a crash of the
caller's host doesn't. Faults on the call decide whether it fails
before or after acting, or slows down.

### Workers and memory

The default number of workers is GOMAXPROCS, but no more than a quarter
of the machine's memory holds at 512 MiB each (at least 1): an 8-core
16 GB laptop runs 8, a 4 GB box 2. On Linux the memory counted is the
least of the machine's and the process's cgroup limit (v2 `memory.max`,
else v1), so a 4 GB container on a 64 GB host counts as 4 GB. A sweep
the memory capped says so in its summary line; `-dst.parallel` sets the
count. A worker is replaced when it has used up its budget
(`-dst.budget`: runs, parked goroutines, heap), and a seed whose memory
grows past the worker's heap budget while it runs fails as a
`LimitError` starting `heap:`, with its size and the limit and the usual
replay line, instead of taking the worker down. That failure depends on
the machine: it is not rerun for determinism, has no bundle, may not
reproduce on replay, and never enters a fingerprint. `-dst.budget=heap:0`
turns the limit off.

### Finding bugs

- **Faults** for hosts (power loss, kills, pauses, mass restarts, loss),
  disks (torn writes, holes, lost unsynced data, errors, full disks),
  the network (cuts, resets, slow and lossy links, UDP loss), clocks
  (offsets, drift, steps) and the services you fake. The built-in disk
  faults model what real file systems do, checked against ext4, XFS and
  Btrfs by a crash oracle; `faults.StrictPOSIX()` adds what POSIX also
  allows.
- **Detectors** that fail a seed with no test code: deadlocks, stuck
  work, panics, nondeterminism, escapes (code waiting outside the
  World), misuse, data races under `-race`.
- **Guided exploration** (`-dst.explore=N`) forks runs at rare states —
  danger-shaped markers, states and progress quantities you declare —
  finding bugs a plain sweep needs thousands of seeds for. It works
  from day one on the runner's built-in fault and crash-loss markers.
- **Planted bugs** (`dsttest.Plants`) prove each check fails when its
  bug is in.
- **Oracles** (`dsttest/check`): linearizability, crash-recovery
  prefixes, self-identifying values.

### When a seed fails

A failing seed prints its replay command
(`go test -run '^Test$' -v -dst.seed=N`) and writes a *bundle*: the
run's events, stacks and fault timeline. `dst explain` says what failed
and where to look first; `dst trace`, `dst diff` and `dst replay` read
the bundle; `-dst.breakat` stops a replay at a step under a debugger.
The corpus (`testdata/dst`) pins a bug's seed; a nondeterministic
seed's reruns locate the first diverging step. Shrinking
(`dsttest/shrink`, experimental) cuts a failing path to the faults it
needs.

### Adopting it

`dstmigrate` rewrites a package onto the World (goroutines, channels,
select, time, locks, contexts, files, the network) and `dstlint`
reports what's left. `integration/dsthttp` puts `net/http` handlers and
clients over the World's network; `integration/dstgrpc` does the same
for gRPC. Your own filesystems, networks and devices plug in through
public interfaces, checked by contract suites (`device/devicetest`).
Your own faults plug into the same machinery as the built-ins.

### Bazel

A new guide, [Using Bazel](/guides/bazel), covers dstlint as a nogo
analyzer, the `dstbugs` tag with Gazelle (`# gazelle:build_tags
dstbugs`), and what follows. `dsttest` now reads Bazel's test
environment:

- `TEST_TOTAL_SHARDS` and `TEST_SHARD_INDEX`: `Run` takes the seeds whose
  offset from the first is the index modulo the total (an exploring `Run`
  its share of the runs) and touches `TEST_SHARD_STATUS_FILE`, unless the
  runner already sharded by test function (rules_go's test main, which
  has touched the status file): then `Run` stays whole. New flag
  `-dst.shard=auto|seeds|off`. A replay with `-dst.seed` ignores shards.
- `TEST_TIMEOUT` and `-test.timeout` (`t.Deadline`): a sweep stops
  starting seeds a margin before the deadline and **fails the test**,
  naming how many seeds ran (new `Report.NotRun`). It used to be killed
  at the deadline with no report: a sweep that would have been killed by
  the test timeout now reports what it did.
- `TEST_UNDECLARED_OUTPUTS_DIR`: failure bundles go under its
  `dst-bundles/` when `-dst.bundle` is unset, so Bazel keeps them under
  `test.outputs/` (`outputs.zip` with `--zip_undeclared_test_outputs`).
- With `TEST_TARGET` set, the failure's `replay:` line is a `bazel test`
  command, not a `go test` line (it named a package path Bazel can't run).

### Compatibility

Until v1.0.0 a minor release may break the API; the CHANGELOG lists
every breaking change. The site's compatibility page states what is
promised from v1: the packages, the flags, the JSON records, the corpus
format, and the laws (each `Verified:` statement in the package docs,
with a test that fails if it stops holding). A seed replays exactly
with the same code, kit version, Go release and architecture; the
determinism golden pins 32 seeds' histories across platforms. Each seed
starts from emptied process-wide pools (`sync.Pool`s such as
`encoding/json/v2`'s encoders), so earlier seeds in a worker can't
change its schedule: two GCs per seed, a few milliseconds
(`-dst.keeppools` skips them). The determinism check reruns a seed in a
worker that has run nothing else.

Seed histories changed on 2026-12-09, before the release: a disk Sync
now covers only what was issued before it started (a write made while
it is in flight is no longer made durable by it), and `OpenFile` with
`O_TRUNC` is a power-loss point, as `Truncate` is. 3 of the golden's 32
seeds run differently, and a seed recorded before then may not replay.
