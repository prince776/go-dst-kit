# Compatibility

This page says what go-dst-kit promises from v0.3.0, what it will promise
from v1.0.0, and what it doesn't promise.

## Before v1: the 0.x policy

v0.3.0 is the first release; earlier tags were unreleased and are
retracted. Until v1.0.0, every module (the root,
`integration/dstgrpc`, `dstlint`, `integration/x`) follows the same
policy:

- A minor release (v0.4.0) may break the API. A patch release (v0.3.1)
  doesn't.
- The CHANGELOG lists every breaking change, each removed or renamed
  name with what replaces it.
- The laws hold as described below, except that a minor release may
  retire or weaken one. The release notes say so when it does.

## The bar for v1

v1.0.0 comes when both of these hold:

- At least three projects outside this one have adopted the kit.
- A full minor release cycle has passed with no breaking change.

## Packages

From v1.0.0, each package promises this:

| Package | Status | Promise |
|---|---|---|
| `dst` | stable | no breaking change before v2 |
| `dsttest` | stable | no breaking change before v2 |
| `fault`, `fault/faults` | stable | no breaking change before v2 |
| `sim` | stable | no breaking change before v2 |
| `device`, `device/simdisk`, `device/simnet`, `device/devicetest` | stable | no breaking change before v2 |
| `realworld` | stable | no breaking change before v2 |
| `integration/dsthttp` | stable | no breaking change before v2 |
| `dst/dstbugs` | stable | no breaking change before v2 |
| `dsttest/check` | stable | no breaking change before v2 |
| `integration/dstgrpc` (module `.../integration/dstgrpc`) | stable from its v1.0.0 | no breaking change before its v2 |
| `dstlint` (module `.../dstlint`) | stable from its v1.0.0 | its rules' names (`escape`, `dst-current`, `context-watcher`, `real-clock`, `global-primitive`, `pooled-world-value`, `now-sub`, `unset-world`, `global-mutable`, `exit`, `iter-pull`, `cgo`, `gc-timing`, `process-state`, `map-order`, `hidden-order`, `setup-state`, `run-order`, `atomic`, `step-result`, `real-world`, `root-context`, `from-context`: the names reports end with, `//dst:ok rule: why` excuses and `-disable` takes), the `//dst:ok` syntax and the analyzer API; a new rule may flag code an older release passed |
| `integration/x/...` (module `.../integration/x`) | experimental | v0: may change in any minor release |
| `dsttest.ExploreOptions`' tuning (`Fresh`, `Strike`, `Budget`, `RootBudget`, `Batch`) | experimental | may change in any release (`Runs` and `By` are stable) |
| `dsttest.Options`' detectors (`Leaks`, `LeaksAtExit`, `UseAfterClose`, `Lockdep`, `LockdepExcuse`, `LockdepMaxOrders`, `Race`) and their `-dst.` flags, and `dst.Callback` ([Detectors](/guides/detectors)) | experimental | may change in any release |
| [Time-travel debugging](/guides/time-travel): `Harness.Watch`, moments, `dst explain DIR MOMENT`, `dst debug`'s session (`where`, `goto`, `into`, `watches`), `dst why`, call faults (`Result.CallLog`, `Path.DropCalls`, `~cN`, the moment `fault cN`), swap forks (`Path.Swaps`, `Swap`, `@S="G"`), `FaultEvent.Step`, and the test flags they use (`-dst.breakat` with a moment, `-dst.momentsfrom`, `-dst.from`, `-dst.at`, `-dst.athash`, `-dst.why`) | experimental | may change in any release, whatever the stability of the flags above |
| `dsttest/shrink` | experimental | may change or go away in any release |
| `cmd/dstbench` | experimental | its flags and output may change |
| `dstmigrate`'s flags | experimental | may change; the rewrites it makes are checked by its tests |
| `internal/...` | none | not importable |

"No breaking change" is the Go 1 sense: code that builds against v1.x
builds against v1.y for y > x, except where it relied on a bug, on
something documented as unspecified, or on unkeyed struct literals of
the kit's types.

## What you type and what gets written

Names that end up in your code, your scripts and your files are part of
the API. From v1.0.0:

| What | Promise |
|---|---|
| `-dst.*` flags (`go test -args -help` lists them) | stable: no flag is renamed or removed, and none changes meaning, before v2; new flags may be added |
| `-dst.json` records | stable within a schema (`"schema"` in every record): fields are only added, so a reader ignores the ones it doesn't know; a change of a field's meaning, or its removal, is a new schema, named in the release notes |
| Corpus entries (`testdata/dst`) | each carries `"version"`; a release reads every earlier version, and an entry from a newer one fails the test saying to update go-dst-kit or delete it. An entry may stop replaying exactly (see Determinism and replay), never stop loading |
| Failure bundles | experimental: the format (`"format": "dst-bundle/2.x"`) adds fields within a major; a new major is a new `dst`, which refuses the old bundles saying so. That a failing seed writes a bundle, and the bundle's replay command, are stable |
| `cmd/dst` | stable: its command names, flags and exit codes (0 done, 1 failed or different, 2 a usage error); its output's text is experimental, `explain -json`'s fields follow the `-dst.json` rule |
| Markers the kit reports (`host powered off`, `fault: NAME`, ...) | stable as names `h.Sometimes` can declare; a renamed one is in the release notes |
| `//dst:ok` comments, rule names, `-disable`, `-only` | stable with `dstlint` v1.0.0: `//dst:ok why`, `//dst:ok rule[,rule]: why` and `//dst:ok: why`, and the rule names listed above; a renamed rule is reported by its old name with the new one for a minor release |
| `//dst:simulated`, `//dst:real` | stable with `dstlint` v1.0.0 |
| `dstmigrate`'s flags | experimental (see Packages) |

Before v1, these follow the 0.x policy: a minor release may change them,
and the CHANGELOG lists each change.

## Behaviour: the laws

The package docs list each package's laws: the `Verified:` statements,
each with a test that fails if it stops holding. They are the behavioural
contract. From v1, a release can add laws. It doesn't retire or weaken
one, except
to fix a bug in the law itself, and the release notes say so when it
does.

Behaviour no law states (how many steps a scenario takes, which seed
finds a given bug, the order of log lines, the text of error messages)
can change in any release.

## Determinism and replay

A seed replays exactly — the same schedule, faults, fingerprint and
result — when everything below is the same:

- the code under test and the test;
- the go-dst-kit version;
- the Go release (the scheduler is the kit's, but its random streams are
  `math/rand/v2`'s PCG, whose derived methods Go may change, and map
  iteration and the standard library's behaviour are Go's);
- GOARCH, for code whose decisions depend on floating-point values.
  The kit's scheduling and draws are checked to give the same histories
  on linux/amd64 and darwin/arm64 (the determinism golden). But on arm64
  the compiler may fuse your code's `x*y + z` into one rounding where
  amd64 rounds twice, and `math.Pow`, `Exp` and `Log` (which some of the
  kit's draws use) can differ in their last bit. A seed that meets such a
  difference plays differently on a Mac and on a Linux machine
  ([details](/internals/determinism#what-replay-promises-and-what-it-doesn-t)).

Replay across kit versions, Go releases or architectures is not
promised, though across architectures it usually holds. After such a
change, a seed that found a bug is a starting point, not a regression
test. Run the sweep again.

The corpus (`testdata/dst`) records the Go release and kit version each
entry was saved with. When an entry drifts and either differs, the
report names it (`drifted: Go go1.25.0 -> go1.26.1 since it was saved
...`), so an upgrade isn't mistaken for a code change. `-dst.save`
refreshes the entries.

## Fidelity: how close the simulation is to the real thing

Each facility of a simulated World, and each device, sits in one of
three tiers. The real World is always the first: it *is* the standard
library.

- **API-equivalent**: the same calls, types and results as the standard
  library. Code can't tell the difference.
- **Behaviourally equivalent, for the documented cases**: it behaves as
  the real thing does in every case that a law or a contract suite
  states, and only those cases are promised. They are listed in the
  package docs and in [the fault model](/reference/fault-model).
- **Deliberately abstracted**: a model, chosen to reach bugs rather than
  to emulate. Its rules are documented, and production differs from them
  on purpose, usually by being kinder.

| Facility (simulated World) | Tier | What that means |
|---|---|---|
| Goroutines (`w.Go`) | behavioural | real goroutines, run one at a time; a switch only at World operations (dst's typed atomics' operations among them), so plain memory and `sync/atomic` accesses are never interleaved. `-race` alone can't find a race between simulated goroutines: the hand-off orders every step before the next, so it sees none (nor does a map ever report concurrent writes). [`-dst.race`](/guides/race) finds them, and so can the code's ordinary tests, in the real World, under `-race`; under a simulation plain `-race` still finds races between parallel seeds and with raw goroutines. `t.Fatal` or `runtime.Goexit` in a simulated goroutine ends only that goroutine, with no seed to replay: fail the run with `h.Fail` |
| Channels, `Select` | behavioural | checked against a brute-force enumeration of Go's channel and select semantics, both ways |
| `Mutex`, `RWMutex`, `WaitGroup`, `Once`, `Cond` | behavioural | Go's semantics; every `Lock` and `TryLock` is a scheduling point |
| `Pool` | behavioural | per process; `Get` returns a kept item three times in four and otherwise calls `New`, as `sync.Pool` may after a collection |
| Contexts | behavioural | Go's semantics on the World's clock |
| Time: `Now`, `Sleep`, timers, tickers, deadlines | behavioural | virtual time, advancing only when nothing can run; monotonic and wall readings as Go keeps them; wall-clock steps only from `clock.step`/`clock.boot-step`. The wall clock is UTC (production's is `time.Local`): code that computes day boundaries or compares `t.Location()` behaves as on a UTC host |
| Per-host clocks (offset, drift) | abstracted | drawn per seed within `Options.Clock` |
| `Rand`, `MathRand` | abstracted | `math/rand/v2`'s methods, on streams seeded from the run |
| `CryptoReader`, `CryptoText` | abstracted | deterministic, from the seed: not secret |
| `GOMAXPROCS`, `NumCPU` | abstracted | drawn per seed (1, 2, 4 or 8) |
| Signals (`NotifyContext`) | behavioural | SIGTERM from `process.terminate`, only through `dst.NotifyContext`; a process with no registration dies at once; other signals are never sent. A raw `signal.Notify`, `Ignore`, `Reset` or `Stop` isn't seen (dstlint reports them) |
| Fault points (`Call`, `Do`, `Inject`) | abstracted | each call: none, fail before, fail after (the lost reply), and latency |
| Package-level variables | not simulated | shared by every simulated process, and kept across restarts ([globals-outlive-processes]). So are a library's package-level raw `sync.Mutex`/`RWMutex`: one a killed process held stays locked, and the next to take it blocks outside the World (a stall warning, then the watchdog) |
| Process identity, environment, registries | not simulated | `os.Getpid`, `os.Hostname` and the environment are the test process's, the same for every host; `expvar`, `flag`, `http.DefaultServeMux` and Prometheus's default registry are one per test process, so registering at every boot panics on the second (dstlint reports them) |
| Process exit (`os.Exit`, `log.Fatal`) | not simulated | it ends the test process, every parallel seed with it, and names no seed; `os.Exit(0)` under `go test` panics instead, so defers run and a `recover` can pass the run. dstlint reports it |
| C code (cgo) | not simulated | its globals are one per test process (every simulated process and parallel seed, across restarts); its threads run in real time and survive kills; it reads the real clock and filesystem; a kill frees none of its memory; a blocking C call is classed as busy, not as an escape. dstlint reports `import "C"` in a simulated package |

| Device | Tier | What that means |
|---|---|---|
| `simdisk`: files, directories, renames, links, locks | behavioural | `devicetest.FS` runs the same suite against it and (`RealFS`) against `os` |
| `simdisk`: durability | abstracted | a page cache in front of durable storage: an fsync makes a file's data durable, a directory sync its names; a power loss keeps only what was made durable, and may tear an overwrite at a page boundary, write a file's pages back out of order, or apply directory changes out of order (each a fault, held to the [fault specification](/reference/fault-spec)). A completed fsync's data is never lost or changed. Not modelled: a failed fsync's pages being evicted |
| `simdisk`: errors and timing | abstracted | ENOSPC and EIO as Linux reports them, from faults; fsync latency drawn per seed |
| `simnet`: TCP and UDP sockets | behavioural | `devicetest.Net` against it and (`RealNet`) against `net`: streams, EOF, resets, deadlines, datagrams |
| `simnet`: latency, loss, partitions | abstracted | per-link latency drawn per seed; loss, resets, cuts and gray failure from faults. Not modelled: bandwidth limits |
| Host names and addresses | abstracted | a host is reached by its name (or an IP literal it is named by); no DNS |
| `dsthttp` | API-equivalent, for handlers and clients | `net/http`'s handlers, clients and types over the World's network; the server loop and transport are the kit's (one connection per request, a response buffered until the handler returns or flushes) |
| `dstgrpc` | behavioural, for the documented cases | a compact framing with one connection per call: unary and streaming calls, metadata, status codes, deadlines and interceptors (given with dstgrpc's options; grpc's own are refused) work as in grpc; status details aren't carried, transport options (credentials, message sizes, keepalive) don't apply, and a target must be `host:port` or use the `dns` or `passthrough` scheme |
| Your own devices | yours | a named device or a custom disk is exactly as faithful as its fake |

## Platforms

Sweeps run their seeds in worker processes on Linux, macOS and the other
Unixes. On Windows, where a child process can't be handed extra pipes,
they run in the test's own process. The results are the same, but a
seed that ends the process ends the test, and the goroutines that runs
leave parked accumulate until the test ends.

The core is tested on:

- Linux amd64, on Go 1.25.x and on the latest stable release (under
  `-race` on the latest), with the portable goroutine-identity path, and
  on 386;
- macOS arm64, on the latest stable release, without `-race`.

Windows is vetted (`GOOS=windows go vet`), not tested. What a production
binary links also builds for `js/wasm`, `wasip1/wasm`, the BSDs, Solaris,
illumos, AIX and Plan 9 (`dst.LockFile` is unsupported outside Unix, and
on Solaris and AIX).

## Go releases

The kit supports the current and the previous stable Go release, with Go
1.25 as the floor. It is tested on 1.25.x and on the latest stable
release. When a Go release ends a version's support, the next minor
release of the kit may raise the floor.

`dstlint` and `dstmigrate` (module `.../dstlint`) need Go 1.26 or later.
They read the go command's export data through x/tools, and the x/tools
versions that read Go 1.27's export data need Go 1.26 to build. They are
tested on 1.26.x and on the latest stable release, and they lint and
migrate code whose go.mod says 1.25.

The kit reads goroutine identity from the runtime's internals (the g
pointer by assembly on amd64 and arm64, `runtime.Stack` elsewhere). Both
paths are tested: the arm64 assembly on macOS on the latest release,
and amd64 and the portable path on every supported release. A Go
release that breaks either is therefore known before the kit claims
support for it.

## Modules and tags

The repository holds four modules: the root, `integration/dstgrpc`,
`integration/x` and `dstlint`. Each is versioned on its own (tags
`v0.3.0`, `integration/dstgrpc/v…`, `integration/x/v…`, `dstlint/v…`),
and all four start at v0.3.0. [`RELEASING.md`](https://github.com/prince776/go-dst-kit/blob/main/RELEASING.md) gives the order.

## Who maintains it

The project has a single maintainer for now: the owner of the
[repository](https://github.com/prince776/go-dst-kit). Only the owner
can merge changes to `main`, tag a release and publish its modules.
Issues and pull requests are welcome and answered on a best-effort
basis; no response time is promised.

Security problems go through GitHub's private vulnerability reporting
(the repository's **Security** tab, **Report a vulnerability**), as
[`SECURITY.md`](https://github.com/prince776/go-dst-kit/blob/main/SECURITY.md)
describes, not through a public issue. They are handled best-effort too.

If the maintainer is unavailable, a fork keeps working: the module is
plain Go with no dependencies, a tag is immutable once the proxy has it,
and the retract and version policy above holds for what was released. A
fork changes the module path in its `go.mod` and ships its own tags; the
original's versions stay fetchable and keep their guarantees.
