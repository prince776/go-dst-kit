# Renames from v0.2.x to v0.3.0

Internal: the record `dstupgrade` works from, for the kit's own forks
and pre-release users of v0.2.x. It was moved here verbatim from the
CHANGELOG, whose v0.3.0 entry describes the first public release. The
CHANGELOG's "Package `dst`" and "Package `dsttest`" sections hold the
other tables `dstupgrade` rewrites. The upgrading guide the section
mentions, `site/guides/upgrading.md`, was removed from the site; it is
in the git history.

### Renamed and removed in v0.3.0

From the pre-release API review: old name, then what replaces it. To
upgrade code written against v0.2.x, follow the site's guide,
`site/guides/upgrading.md` (/guides/upgrading): the order to work in,
the renames grouped, and what has no one-for-one replacement. Each moved
package's row has a `sed` for its import lines.

| Was | Now |
|---|---|
| `dsttest.Result` fields `Checkpoints`, `Expect`, `Forked`, `ForkSteps`, `FirstMarks`, `FirstPairs`, `FirstStates`, `FirstProgress`, `Via`; type `dsttest.ProgressLevel` | unexported: exploration's and the determinism check's own |
| dstlint rules `current`, `ctx-watcher`, `shared-primitive`, `mutable-global` | `dst-current`, `context-watcher`, `global-primitive`, `global-mutable` (a `//dst:ok` naming an old one excuses nothing and is reported with the new name) |
| `dstlint.Rules` (a mutable slice) | `dstlint.Rules()` |
| `//dst:ok Note: why` (any capitalised word and a colon) excused every rule | it reads as rules, as `note: why` always did: the unknown one is reported. `//dst:ok: why` excuses every rule with a reason read as is |
| `-dst.explore.by` | `-dst.exploreby` |
| `dst open BUNDLE` | `dst timeline BUNDLE` (writes the page, prints its URL; it never opened a browser) |
| `dst diff -context N` | `dst diff -around N`, as `trace` spells it |
| `dst` exit codes: every error 1 | usage errors 2; `diff` exits 1 when the bundles differ (it exited 0), 2 when it can't read one; `dst help`, `-h` |
| `dst.Locker` | `dst.FileLocker` (not a sync.Locker) |
| `sim.Env.Now()` | `sim.Env.Elapsed()` (time since the run's start, not a wall time) |
| `faults.Disk()` | `faults.PowerLossEffects()`, but the v0.2 mix also enabled `disk.dirs-unordered` (v0.3's defaults follow real file systems, which keep directory changes ordered): to keep it add `fault.Enable("disk.dirs-unordered")`, or use `faults.StrictPOSIX()` |
| `device.Network`'s `Attach(h) dst.Net`, `HostDown(host)`, `ProcessGone(p)` | `Attach(h) device.HostNet`: the host's attachment is a `dst.Net` with `Crash()` and `ProcessGone(p)`, the lifecycle a `device.Disk` has, and `Restart()` if it is a `sim.Restarter`. A network of your own moves the body of `HostDown(host)` to its per-host type's `Crash()` and `ProcessGone` beside it; a wrapper's `Attach` returns a type that embeds the inner `device.HostNet`. The calls come when they did: after the host's other components |
| `simdisk.FS` | `simdisk.Disk` (it implements `device.Disk`, as `simnet.Network` implements `device.Network`) |
| a network's `Latency()` and a disk's `Full()`, found by bare method sets | `device.LatencyReporter` and `device.FullReporter`; the runner finds both through `dst.As`, so a wrapper that Unwraps keeps them |
| `Harness.On(name)` (a query) | `Harness.FaultOn(name)`: `On*` names only register callbacks |
| `Harness.Summary(name)` | `Harness.FaultSummary(name)` |
| `Harness.Expect(names...)` | `Harness.Sometimes(name)` for each name, in setup (`dstupgrade` rewrites it and leaves each returned marker, the call for the behaviour's site, to wire: the code doesn't compile until it is used or dropped) |
| a behaviour-site `Harness.Sometimes(name)` (v0.2's counting call, its marker dropped) | `Harness.Mark(name)`: in v0.3 `Sometimes` is setup-only and panics called after setup returns. `dstupgrade` rewrites the call, and where the name isn't declared in the setup func's own body it says to add `h.Sometimes(name)` there if a seed must reach it (v0.2 only counted it, so the requirement is the user's call) |
| `Harness.Rate(name)` | removed: `Harness.FaultSettings(name).Rate` |
| `FaultState.Settings` (a string) | `FaultState.Summary`; `Settings` now means only the run's non-fault settings (`Harness.Settings`, `Result.Settings`) |
| `dsttest.Report.Escapes`, type `dsttest.Escape` | `Report.Stalls`, type `Stall` (they are stall warnings; `EscapeError` is unchanged) |
| `dsttest.Host.Crash`, `Host.Restart` | `Host.PowerOff`, `Host.PowerOn` (as `fault.Host` says it); "kill" stays a process's word |
| `fault.Host.Freeze`, `Thaw` | `Pause`, `Resume` |
| marker `host crashed` | `host powered off` (`h.Sometimes` names it) |
| event log `inject: freeze NAME`, `inject: thaw NAME` | `inject: pause NAME`, `inject: resume NAME` |
| `link.cut`'s summary "a split of the nodes" | "a split of the hosts" |
| `-dst.json` field `trace`; `"schema": 1` | `fingerprint`; `"schema": 2` (a reader of schema 1 must be updated) |
| bundle format `dst-bundle/1.0`: manifest `sim_time_ns`, `failure.error`, `failure.time_ns`; events' `t_ns` | `dst-bundle/2.0`: `sim_ns` for each, `failure.message`. `dst` reads 2.x only; a 1.x bundle fails saying to use the dst that wrote it (rerun the seed to write a new one) |
| `dst explain -json` field `error` | `message` |
| `internal/bundle.Failure.Error` (Go) | `Message` |
| corpus entries (`testdata/dst/...`): `trace`, no version | `fingerprint` and `"version": 2`. Unnumbered entries still read (their `trace` is the fingerprint); `-dst.save` rewrites a drifted one in the new form. An entry from a newer kit, or that doesn't parse, fails the test naming the file and what to do |
| `simdisk.FS` fields `OnCrashLoss`, `OnCrashLost`, `OnHoles`, `OnDirsUnordered` | unexported (the package's tests'); a crash's markers report the same |
| `simdisk.FS` fields `OnCorrupt`, `OnError` | removed (nothing set them; `Harness.OnCorrupt` and the error markers report the same) |
| `simdisk.Mux`, `simdisk.NewMux` | unexported: `dsttest.Mount` (a `Host` option) mounts a disk |
| `simnet.ErrTimeout` | removed: `errors.Is(err, os.ErrDeadlineExceeded)` |
| `simnet.Network.Partition`, `Partitioned` | unexported: `Harness.Partition` |
| `simnet.Host` | unexported (it collided with `sim.Host`) |
| `devicetest.FSChecks`, `NetChecks`, `NetLifecycleChecks` | unexported: `devicetest.FS`, `Net`, `RealFS`, `RealNet`, `NetLifecycle` run them |
| `Options.Explore` (an int), `ExploreBy` (a comma-separated string), `ExploreFresh`, `ExploreStrike`, `ExploreBudget`, `ExploreRootBudget`, `ExploreBatch` | `Options.Explore`, an `ExploreOptions`: `Runs`, `By` (a `[]string`), `Fresh`, `Strike`, `Budget`, `RootBudget`, `Batch`; the tuning is marked experimental. A `Sweep` given `Explore.Runs` or `-dst.explore` says in the log that it doesn't explore |
| `dsttest.Runner`, `dsttest.NewRunner`, `dsttest.Variant` | unexported; what they said about worker processes is the package doc's "Worker processes" |
| `docs/` (Markdown guides in the repository) | the site, `site/` (`site/guides/`, `site/reference/`, `site/internals/`): what only `docs/` said was ported first. Tools' messages that named `docs/compatibility.md`, `docs/migrating.md` or `docs/fault-model.md` name the site's pages |
| `third_party/go/LICENSE` | the end of `NOTICE`, which lists the files adapted from Go; their headers point there |
| package `github.com/prince776/go-dst-kit/dsthttp` | `github.com/prince776/go-dst-kit/integration/dsthttp`, still in the core module (the package name stays `dsthttp`); dstmigrate imports the new path: `sed -i 's#go-dst-kit/dsthttp"#go-dst-kit/integration/dsthttp"#' $(grep -rl go-dst-kit/dsthttp --include=*.go .)` |
| `dsthttp.Serve(w, ln, h)` | `dsthttp.Serve(w, &http.Server{Handler: h}, ln)`: the adapter takes the library's own server, kept untouched in the real World. Likewise `ListenAndServe(w, addr, h)` is `ListenAndServe(w, &http.Server{Addr: addr, Handler: h})`, `Transport(w)` is `Transport(w, nil)` and `Client(w)` is `Client(w, nil)` (dstupgrade rewrites all four) |
| dstgrpc `NewServerExact`, `NewClientExact` | `NewServer`, `NewClient` (dstupgrade rewrites them); the old `NewServer`/`NewClient`, with dstgrpc's own option types, are gone: `dstgrpc.UnaryInterceptor(i)` is `dstgrpc.UnaryInterceptorOption(i)` (`StreamInterceptor`, `WithUnaryInterceptor`, `WithStreamInterceptor` the same), `ServerOption`/`DialOption` are grpc's, `RealServerOptions`/`RealDialOptions` are the grpc options themselves, and a client that used the insecure default gets an explicit `grpc.WithTransportCredentials(insecure.NewCredentials())` — production now uses whatever credentials the caller passes (dstupgrade rewrites all of it and reports the credentials change at each site) |
| module `github.com/prince776/go-dst-kit/dstgrpc` (tags `dstgrpc/v…`) | module `github.com/prince776/go-dst-kit/integration/dstgrpc` (tags `integration/dstgrpc/v…`), the package still named `dstgrpc`. The old path's last version, `dstgrpc/v0.2.1`, is deprecated and retracts every version of it; dstmigrate imports the new path: `sed -i 's#go-dst-kit/dstgrpc"#go-dst-kit/integration/dstgrpc"#' $(grep -rl go-dst-kit/dstgrpc --include=*.go .)`, then `go get github.com/prince776/go-dst-kit/integration/dstgrpc` |
| module `github.com/prince776/go-dst-kit/contrib` (packages `contrib/errgroup`, `contrib/rate`, `contrib/dstslog`; never tagged) | module `github.com/prince776/go-dst-kit/integration/x` (`integration/x/errgroup`, `integration/x/rate`, `integration/x/dstslog`), still experimental, tags `integration/x/vX.Y.Z`; dstlint's advice for `x/time/rate` names `integration/x/rate`: `sed -i 's#go-dst-kit/contrib/#go-dst-kit/integration/x/#' $(grep -rl go-dst-kit/contrib/ --include=*.go .)`, then `go get github.com/prince776/go-dst-kit/integration/x` |
| `examples/wal`, `dedupe`, `objstore`, `heartbeat`, `lease`, `gcounter`, `twophase`, `workerpool`, `escapes`; `examples/payments`, `hsm`, `blobfs`, `hubnet`, `sidecar`, `consumer`; `examples/quickstart` | `examples/mistakes/...` (each with planted classic mistakes), `examples/systems/...`, `examples/tutorial/quickstart` (beside the tutorial's chapters); the examples module isn't published, so only paths change |
| package `github.com/prince776/go-dst-kit/faults` | `github.com/prince776/go-dst-kit/fault/faults`, beside `fault`. The package name stays `faults`, so only the import line changes: `sed -i 's#go-dst-kit/faults"#go-dst-kit/fault/faults"#' $(grep -rl go-dst-kit/faults --include=*.go .)` |
| package `github.com/prince776/go-dst-kit/dstbugs` | `github.com/prince776/go-dst-kit/dst/dstbugs`, beside the World it ships with in production builds. The package name stays `dstbugs`: `sed -i 's#go-dst-kit/dstbugs"#go-dst-kit/dst/dstbugs"#' $(grep -rl go-dst-kit/dstbugs --include=*.go .)` |
| package `github.com/prince776/go-dst-kit/check` | `github.com/prince776/go-dst-kit/dsttest/check`: oracles for simulation tests, beside the runner. The package name stays `check`: `sed -i 's#go-dst-kit/check"#go-dst-kit/dsttest/check"#' $(grep -rl go-dst-kit/check --include=*.go .)` |
| `scripts/` (the gate, test-fast, nightly, perf, release-smoke, the laws and skills checks, demo) and `oracle/crash` | `tools/` and `tools/oracle/crash`: repository tooling, not packages; `scripts/X` is `tools/X` |

The compatibility page gains "What you type and what gets written": the
promise for `-dst.*` flags, `-dst.json`, corpus entries, bundles,
`cmd/dst`, markers and dstlint's comments and rules. Its fidelity table
no longer calls `dstgrpc` API-equivalent: `dsthttp` is, for handlers and
clients; `dstgrpc` is behavioural for the documented cases. The site's
page, `site/reference/compatibility.md`, is the one copy.
