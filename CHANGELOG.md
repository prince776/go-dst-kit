# Changelog

## Unreleased: v0.3.0, the first public release

v0.3.0 is the first public release of go-dst-kit. Earlier tags (v0.1.0
and v0.2.x) were internal pre-releases, and v0.3.0 retracts them.

The release models a test as hosts, processes and services. Faults are
declared in package `fault` and enabled by name, every seed runs in a
worker process, and disks, networks and devices are pluggable. The
sections below record what changed since the last internal pre-release,
v0.2.0.

### Go releases

The core module needs Go 1.25. `dstlint` and `dstmigrate` (module
`.../dstlint`) now need Go 1.26, so they work on Go 1.27 (x/tools
v0.53). A run of either that loads nothing, or whose packages every one
fails to load because the tool's Go is older than the module's, exits
non-zero naming the cause and the fix (build the tool with the
project's toolchain): it used to exit 0 having changed nothing.

### Flags

| Flag | Change |
|---|---|
| `-dst.parallel=N` | now the number of **worker processes** running seeds (was: seeds run at once in the test's process) |
| `-dst.xprocess` | removed (it was added after v0.2.0): the determinism check's second run is always in another process. A script that passes it dies with `flag provided but not defined: -dst.xprocess` |

| `-dst.seeds`, `-dst.first`, `-dst.keepgoing` | now shape `dsttest.Run` alone. `Sweep`, `Explore` and `Plants` run the `Options` they were given, and say so once in `-v` output when one of these is set (was: every `Run` and `Sweep` in the package, so `go test ./... -dst.seeds=N` stretched planted-bug sweeps and measurements). A correctness sweep written with `Sweep` should be a `Run`, which returns the same `Report` |

`-dst.seed` and `-dst.v` are unchanged (they replay through `Run`; a
`Sweep` ignores them, as before). The new flags are in the site's flags
reference.

### Package `dst`

| Was | Now |
|---|---|
| `dst.Call(ctx, w, name, errs, op)` | `dst.Call(w, ctx, name, errs, op)`: the World first, as in every `dst` function |
| `dst.Call`'s `op` is `func() (T, error)` | `op` is `func(ctx context.Context) (T, error)`: the operation takes the context `Call` hands it (see "Behaviour that changed") |
| `dst.Inject` returns a `dst.Fault` | it returns a `dst.Decision` (`None`, `Fail`, `FailAfter`); `dst.Fault` is gone, clear of `fault.Fault` |
| `w.Buggify(name)` | `dst.Buggify(w, name)` |
| `w.Logf(format, ...)` | `dst.Logf(w, format, ...)` |
| `w.Simulated()` | `dst.Simulated(w)` |

A World's methods are now only what standard-library code does; the
kit's own helpers are `dst` functions.

New: `dst.Chdir(w.FS(), dir)`. Each simulated process has a working
directory of its own, as a real OS process does: the disk's root at
first, moved by `dst.Chdir`, and started (and restarted) where
`dsttest.Dir(dir)` put it, for `h.Host` and `h.Process`. Every relative
name the process's FS calls take resolves against it; `dst.Getwd`
returns it and `dst.Abs` joins against it. On the real World's
production filesystem `dst.Chdir` is `os.Chdir`, process-wide as os's
is; a filesystem a program supplies (`realworld.Options.FS`) may have a
`Chdir` of its own, and one without returns `errors.ErrUnsupported`.
`dstlint` and `dstmigrate` substitute `os.Chdir` (was: reported, with no
World form). `dsttest.HostOption` and the new `dsttest.ProcessOption`
are interfaces now — every option was already this package's
constructors' — so one value (`Dir`) can be both.

New, for code handed a `context.Context` everywhere (most command-line
tools): `dst.WithWorld(ctx, w)` makes a context carry the World and
`dst.FromContext(ctx)` reads it back, falling back to the World the code
runs on when the context carries none (a simulation warns where,
pointing at the `context.Background()` or `TODO()` the context most
likely came from). A context the kit makes with a World (`WithCancel`,
`WithTimeout`, `WithDeadline` and their `Cause` variants,
`NotifyContext`, and through them dsthttp's and dstgrpc's request
contexts and `integration/x/errgroup.WithContext`) carries it in a
simulation, and a helper given an explicit World and a context carrying
another fails the run as misuse. `dstmigrate -world-ctx` migrates a
ctx-threaded package without touching signatures: each function with a
context parameter and no World in reach gets `w := dst.FromContext(ctx)`
at the top. dstlint's new `root-context` rule reports a fresh
`context.Background()`/`TODO()` where the context the code was given (or
a World) is in reach, and `from-context` reports a `dst.FromContext`
where a World is already in reach. The guides' migrating page has a
section, "Code that passes a context.Context everywhere".

### Module `integration/x`

New: `integration/x/semaphore`, `golang.org/x/sync/semaphore` for a
World: `semaphore.NewWeighted(w, n)` in place of
`semaphore.NewWeighted(n)`. A simulated `Acquire` waits on the World;
x/sync's own waits on its mutex and channels, outside the simulation.

### Package `dsttest`

| Was | Now |
|---|---|
| `dsttest.Machine`, `MachineOption` | `dsttest.Host`, `HostOption` |
| `Harness.Machine(name, start, ...)`, `Harness.Machines()` | `Harness.Host(name, start, ...)`, `Harness.Hosts()` |
| `Options.Faults` of type `dsttest.Faults` (`Crash`, `Partition`, `Disk`, `Network`, `Pause`, `Points`, `Services`) | a `fault.Mix`: `fault.Enable("host.power-loss", "link.cut", ...)`, with the families `faults.PowerLossEffects()`, `faults.Network()`, `faults.Gray()`. Leaving it unset means no faults |
| `dsttest.AllFaults` | `dsttest.DefaultFaults()`, a new Mix each call |
| `dsttest.NeverCrash` (a variable) | `dsttest.NeverCrash()` |
| `dsttest.Swarm`, `Harness.Swarm()`, `Result.Swarm` | `Settings` (`Harness.Settings()`, `Result.Settings`) for the scheduler, clocks and constant device behaviour; each fault's own draws in `Result.Faults` and `Harness.FaultSettings(name)` |
| `dsttest.Sweep(opts, setup)` | `dsttest.Sweep(t, opts, setup)`: seeds run in worker processes, which rerun the test |
| `Options.StrictIdentity` | removed: goroutine identity is checked on every World operation where it is cheap, always |

Between v0.2.0 and now, these were added and then replaced before any
release:

| Was | Now |
|---|---|
| `dsttest.WithDisk(mk)` | `dsttest.RootDisk(mk)` |
| `dsttest.WithMount(dir, mk)`, `Device(name, mk, MountAt(dir))`, `DeviceOption` | `dsttest.Mount(dir, dsttest.Disk(mk), dsttest.Named(name))` |
| `Harness.Cut(from, to)` | the timeline: `Harness.Timeline()`, `Harness.Link(from, to)`, `Harness.Quiet(...)` |
| `dsttest.Shrink`, `Shrunk` | package `dsttest/shrink` (experimental) |
| `dsttest.Explore(opts, setup)` | `dsttest.Explore(t, opts, setup)`, as `Sweep` |
| package `github.com/prince776/go-dst-kit/experimental/shrink`; `shrink.Run(opts, setup, path, budget)` | `github.com/prince776/go-dst-kit/dsttest/shrink`, the package name unchanged: `sed -i 's#go-dst-kit/experimental/shrink"#go-dst-kit/dsttest/shrink"#' $(grep -rl go-dst-kit/experimental/shrink --include=*.go .)`; `shrink.Run(t, opts, setup, path, budget)` |
| `dst.Exit(w, code)` | `w.Exit(code)` |
| `dst.Get[T](w)` | `dst.OnlyDevice[T](w)` |
| `faults.X` variables (`faults.HostPowerLoss`, `faults.Gray`, ...) | functions: `faults.HostPowerLoss()`, `faults.Gray()` |
| `fault.Span` | `fault.Uniform` |
| `device.Machine`, `NetEnv`, `Randomness`, `Timer`, `Waiter`, `Reporting`, `CrashKind` | `sim.Env`, which every device gets (its host's World, streams, timers, faults, markers) |
| `device.Spell`, `SpellReporter`, `FS.Spells`, `FS.Stalls`, `Network.Cuts`, `Network.Spells` | `device.Period` and `device.TimelineReporter`; intervals are `sim.Span` |
| `device.FaultSet`, `device.LinkOptions`, `simnet.LinkOptions` | faults in package `fault`, enabled by name |
| `device.Describer` | `sim.Describer` |

### The episodes: degradation with windows

New faults: `link.slow-episode`, `link.lossy-episode`,
`disk.slow-episode`, `host.slow-episode`, enabled by name or with
`faults.Episodes()`. Each degrades a drawn subset of its targets for a
drawn window — a link slower or lossier, a disk's syncs many times
slower, a host running in short beats — then restores it, and episodes
recur (a gap between them), so a system sees the quiet → degraded →
quiet cycle that trips failure detectors, hysteresis and retry storms.
Every episode ends by the fault phase's end; a strike starts one at the
fork; an episode never compounds with a property fault on the same
dimension of the same target (the device refuses; the turn is skipped,
unmarked). They are a different axis from gray failure and are **not in
`dsttest.DefaultFaults()` or `faults.Gray()`**: a system that survives
the default mix need not survive episodes, and one that does can be
checked with them alone.

The runner reaches them through two new optional device interfaces,
`device.Slower` (a disk: `Slow(factor)`, `Fast`) and `device.Shaper`
(a network: shaping one link's latency or loss one way, and healing it)
— the built-in `simdisk` and `simnet` implement them; nothing else in
the kit does. A user-written device that implements neither simply never
takes an episode on that target.

Seeds' histories moved for runs that enable the episodes: the
determinism golden's torture program enables `faults.All()`, and its
histories are re-recorded. Runs on `dsttest.DefaultFaults()` are unmoved.

### Releasing a finished run

Goroutines still blocked when a run ends stay parked for good, and keep
what they reference. Once a run's `Result` is complete, the runner now
empties the run in place, so they keep shells: the scheduler's state,
every device that implements the new `device.Releaser` (`Release()`;
simdisk, simnet and `examples/systems/blobfs` do), and every function the new
`Harness.OnRelease(fn)` registered, for a test's fakes. A device or
fake of your own that holds much data should implement or register one
([devices-released], [on-release-called]).

### Behaviour that changed under the same name

- **A `dst.Call` to a service host runs its operation on the service
  host, and the operation takes a context.** `dst.Call`'s `op` is now
  `func(ctx context.Context) (T, error)`. For a call that crosses to a
  service host (`Harness.Service`), the service's side of the call — the
  latency, `op` and its `dst.Step`s, the reply — runs as a process of the
  service host, and `op`'s context carries the service host's World (so
  `dst.FromContext` and `dst.Step` in it belong to the service's machine)
  with no cancellation from the caller: a request the service received is
  finished even if the caller gives up, and the caller's other values are
  kept. The caller still gives up at its own deadline. A crash, power
  loss or kill of the service host now ends the in-flight work (the
  effect never lands); a crash of the caller's host doesn't. For a call
  with no service host, `op` gets the caller's context; the real World is
  an exact passthrough (`op(ctx)`).
  **Upgrading:** run `dstupgrade`; it rewrites `func() (T, error)`
  operation literals to `func(ctx context.Context) (T, error)`, naming
  the parameter after the context the body captures so the body picks up
  the operation's context through shadowing, and reports an operation
  passed as a named function or method value with the fix (rewriting a
  named function's signature could break its other callers). dstlint's
  new `call-op-ctx` rule reports an operation that ignores its context
  parameter but captures an outer one reaching `dst.FromContext`. A fake
  whose work must belong to the service should take its World from the
  operation's context, not from construction (a fake that sleeps or steps
  on the caller's World now fails the run as the misuse it is). Seed
  histories of runs that use service hosts move for a second time in this
  cycle (the work is scheduled on the service host now); they stay
  deterministic per seed.
- **`h.Sometimes(name)`** now declares, in setup, that some seed of the
  sweep must reach name, and returns the marker to call where it
  happens (`elected := h.Sometimes("leader elected")`, then `elected()`);
  called after setup it panics, naming the behaviour. `h.Mark(name)`
  counts a behaviour without requiring it.
- **A nondeterministic seed's report** says where its runs first
  differed in `Sweep` (logged) and `Plants`, as in `Run`, and names the
  lock or channel a goroutine handed off at and the goroutines it woke,
  so a map ranged over shows at the range, not where its effect is seen.
  Its four pinpointing reruns write bundles; two that played differently
  are kept as `A` and `B` for `dst diff`.
- **A powered-off host's World allows only bare filesystem reads and
  writes** (what inspecting or patching its disk needs); anything else
  on it — a goroutine, a timer, a listen, and an open or write that
  fsyncs, which waits out the disk's latency — fails the run as misuse.
  A `Final` check that reopens a store after the last power loss must do
  it from a boot, as a real restart would:

  ```go
  h.Final("restarts clean", func(w *dst.World) error {
      db.PowerOn() // boots the host: its start func runs the store again
      // ... let the workload reopen the store, then check it here
      return nil
  })
  ```

  Opening the store on `db.World()` while the host is off instead waits
  on the open's fsync, and the run reports the misuse.
- **`dst diff` compares steps.** Bundles are `dst-bundle/2.1` and hold
  every step (`steps.tsv.gz`); `diff` names the first step two runs
  differ at even when every logged event agrees, and says when a bundle
  has no step log.

- **A worker's default heap budget** (`-dst.budget`'s `heap`) is a
  quarter of physical memory divided among the workers, from 128 MiB to
  1 GiB (was 1 GiB each): 8 workers on a 16 GB machine now get 512 MiB
  each ([worker-heap-default]). `runs` and `parked` are unchanged.
- **Every worker runs with GOMAXPROCS 1** unless you set GOMAXPROCS or
  `-test.cpu` (was P/N, more than 1 with `-dst.parallel` below P): more
  Ps only slowed a run ([worker-gomaxprocs]).

- **A host's tree over several disks** (`dsttest.Mount`) resolves the
  names involved before it refuses a rename or link across disks, or the
  removal of a mount point, as Linux does: ordinary `Stat` calls on the
  disks. A refusal is now a scheduling point on any disk and waits out a
  stalled one, and the errors come in Linux's order: a rename across
  disks from a missing directory is `ENOENT`, of a missing file
  `EXDEV`; a link of a missing file is `ENOENT`, onto an existing name
  `EEXIST` ([mounts]).

- **Guided exploration** no longer counts go-dst-kit's own frames
  (dsttest's harness, the fault injector) as interleaving-pair sites, so
  an exploration's runs change once, and then move only when your code
  moves, not with a kit release ([kit-frames-arent-sites]).
- Seeds run in **worker processes**, so a setup function's writes to the
  test function's variables aren't seen by the test after the sweep:
  report per-run values with `Harness.Note` and read them from the
  `Report` (`dsttest.NotesOf`, `dsttest.SumNotes`). The run's state is
  the worker's too: **assert inside the run, not after `Sweep`** — a
  test that reads a package variable the system wrote during the run
  (how many records the store kept, say) reads its own process's zero:

  ```go
  var kept int // the store increments it

  rep := dsttest.Sweep(t, opts, setup)
  if kept == 0 { /* always: the worker's kept isn't this process's */ }
  ```

  Fail in the run instead, with `h.Failf` or a `Final` check, or note
  the count with `h.Note` and read it from the report. `RunSeed` and
  `RunPath` run in the test's process, so a replay's writes are seen.
  In a worker, the test's earlier `Run`, `Sweep`, `Explore` and
  `Plants` calls return the reports they returned in the test's
  process, so a test can assert between sweeps (a planted bug's sweep
  must fail, then the fix's must pass). A worker whose test takes
  another path before its sweep (a run more or less, or with other
  options) fails the sweep, saying which run differed. Reports past
  64 MiB in all aren't handed over: there the earlier call returns an
  empty report.
- **`dstlint -only rule[,rule]`** reports just the rules named, to adopt
  the linter one rule at a time. With `-disable` too, `-only` chooses
  and `-disable` takes away. An unknown name is an error listing the
  rules.
- **dstlint's run-order rule reports only a run inside a range over a
  map.** Runs and stops decided by an earlier report are fine now; a
  `//dst:ok run-order` excuse on one is no longer needed.
- **dstlint's unset-world rule counts only a set that always runs**: a
  literal whose World is set later only in a branch, loop, closure or
  defer is reported, with how to fix or excuse it. Code linted clean
  before may get new `[unset-world]` reports.
- **dstlint's new `real-world` rule** reports `realworld.Default` and
  `realworld.New` in a simulated package's non-test code: a fallback like
  `if w == nil { w = realworld.Default() }` runs that code on the real
  clock, disk and network inside a simulation, unreported. Fall back with
  `dst.Or(w)` (or `dst.Current()`), or leave the World nil. `main` of
  package `main`, test files and `//dst:real` packages aren't reported.
  Code linted clean before may get new `[real-world]` reports.
- **dstlint has two new rules**: `atomic` reports `sync/atomic` in
  simulated code (dst's typed atomics take a scheduling point at each
  operation), and `step-result` reports a `dst.Step` whose error is
  thrown away. dstmigrate rewrites a variable or field only atomics touch
  to dst's typed atomic, and atomic's types to dst's, and reports the
  rest. Turn either off with `-disable`.
- **The faults line names a test's own power-off.** A failure whose
  Final or check powered a host off reported `faults: none`, hiding
  that the crash model had been applied; it now adds "the test itself
  powered off HOST (its disk kept only what was durable)". A fault's
  power-off isn't listed there.
- **A powered-off host's World is for its disk only.** After
  `m.PowerOff()` (or a kill, until the restart), `m.World().FS()` reads
  what the crash kept and may write what the next boot reads, and
  `Now` and `Rand` answer. `Go`, `GoNamed`, `Sleep`, every timer and
  ticker, and `Net()` on it fail the run as misuse naming the host.
  Before, a goroutine started there silently never ran, a timer
  deadlocked the run, and `Listen` succeeded on a host that was off.
- **`Harness.FailCheck(name, err)`** fails the run as the named check,
  from any goroutine of the run, a host's boot code included, and
  registers the name, so `Plants` matches a plant caught there as it
  matches an `Always` or `Final`. The workaround through a named
  `Always` is no longer needed.
- **dstlint leaves real-World test files unchecked**: a `_test.go`
  file that imports `realworld` and not `dsttest` is the package's
  ordinary tests on the real World (what `dstmigrate -tests` writes), so
  its `sync/atomic` calls and other escapes are no longer reported. A
  file importing `dsttest`, or `dst` alone (a helper simulations call),
  is checked as before. dstmigrate rejects a `-test-world` that isn't a
  Go expression up front instead of panicking.
- **`dsttest.Plants` says which checks failed a plant's seeds** when
  none was the plant's own: "no seed of 8 failed by its own checks
  [\"sorted\"] (8 failed: 8 by \"ordered\")". It used to say "all known
  base bugs" even for a plant declaring no KnownBase; known base bugs
  are now mentioned only when some of the seeds are listed.
- **`dst.Getwd(fsys)` and `dst.Abs(fsys, name)`** are `os.Getwd` and
  `filepath.Abs` on the World's filesystem: os's and filepath's own in
  production. On a simulated disk (or a rooted or supplied FS) the
  working directory is the root, `"."`, and `Abs` cleans the name
  without making it absolute, so a program that makes its paths
  absolute (tidwall/wal's `Open`) reaches the same files instead of
  failing every seed with "path escapes from parent". dstmigrate
  rewrites `os.Getwd` and `filepath.Abs` to them; dstlint reports them,
  and now also `filepath.EvalSymlinks`, `os.TempDir`, `os.UserHomeDir`,
  `UserCacheDir`, `UserConfigDir`, `os.Executable` and
  `ioutil.ReadDir`, which dstlint didn't see. The "path escapes from parent" error names
  the remedy.
- **dstmigrate `-world-field` no longer adds a nil dereference.** It
  put `w := dst.Or(opts.World)` at the top of the function, above the
  function's own `if opts == nil` check, so a documented
  `Open(path, nil)` panicked in production after migration. The read
  now goes after such a check (or before the first statement that
  reads through `opts` anyway); where the function shows neither
  before the World's first use, the read is guarded (`if opts != nil`)
  and reported. Re-run dstmigrate or move the line by hand.
- **dstmigrate retypes an atomic variable all or nothing.** A local
  declared `n := int32(0)` had its atomic calls rewritten to methods
  but kept its type, which didn't build. A variable declared with a
  constant zero (`:=` or `var`) now becomes `var n dst.Int32`; one
  given another value, or declared by a `:=` of several names, keeps
  its type and its calls, reported (dstlint's `atomic` rule reports
  the calls).
- **dstlint checks every package that imports `dst`**, not only those
  marked `//dst:simulated`: a package one of whose non-test files
  imports `dst` is simulated code. `//dst:real` opts a package out, and
  a `_test.go` file is checked only when it imports a go-dst-kit
  package. A project linted clean before may get new reports in its
  unmarked packages: excuse deliberate lines with `//dst:ok rule: why`,
  or mark a wiring-only package `//dst:real`. `dstlint -scope` shows the
  verdict for each package; dstmigrate now marks the packages it
  rewrites.
- The runner's output says **host** and **process**: coverage markers
  are `host crashed`, `process killed`, `host paused`, `host lost`,
  `process terminated`, `a host has a slow disk`; the event log's clock
  line is `host NAME clock`. A test that keyed on a `machine ...` marker
  needs the new name.
- **`dst.Mutex.TryLock` is a scheduling point in a simulation**, as
  `Lock` and `RWMutex.TryLock` already were: another goroutine may run
  before it tries. Seeds of code that calls it run a different schedule,
  so a failing seed found before this may replay differently.
- **The watchdog counts CPU for a computing goroutine.** It still fails
  a run whose goroutine holds the simulation for 10s of wall time, but a
  goroutine computing (not blocked) fails only if the process used half
  that in CPU, or after 60s whatever the CPU: one starved on a loaded
  machine is no longer failed as looping. Under `-race` the limit is
  50s. Its message gives the CPU used, and names go-dst-kit's own code
  when the goroutine was in it.
- **The stall watcher no longer gives up on a step whose holder the OS
  hasn't run yet.** Its one sample per step could land in the window
  after the holder goroutine took the baton and before the OS ran it
  into the step's code (a loaded machine); that empty sample was taken
  as the step's, so a run blocked outside the World was never warned
  of. The watcher now looks again next tick, and warns once the holder
  is visible, as it promises to.
- **Runs sharing a process share the stall watcher's goroutine
  profile.** The profile is process-wide and costs the same however many
  runs read it (a stop-the-world and a stack walk of every goroutine),
  but each run's watcher used to take its own, so several runs in one
  process (`-dst.inprocess`, or a test that runs seeds itself) serialized
  several walks a tick on the stop-the-world. On a loaded machine a
  sample could then outlast the step it was for and be dropped — a sample
  is only taken as a step's if the step is still holding the baton when
  it is done — so a real stall went unwarned. One sampler, up while any
  run is, now takes the profile for every run's watcher, and each parses
  it for its own run's label.
- **`disk.holes` hits a never-synced file at its configured rate.** In
  an ordered disk's crash, a file that had never been synced drew
  `disk.holes` once per unsynced write, so it got holes in almost every
  crash whatever the rate (and the crash took time quadratic in those
  writes, the event log counting the file once per write in "files with
  holes"). It now draws once per file, at the rate set. Only seeds with
  such a crash change, from that crash on; a failing seed found before
  this may replay differently if its history had one.
- **A worker process can't hang a sweep.** A seed whose worker never
  answers (blocked outside any run) is ended a little before the test's
  `-test.timeout` and fails as `seed N hung: its worker gave no answer
  before the test's timeout`, with the worker's goroutines; before, the
  test timed out naming no seed. A worker that sends what isn't a
  message of the protocol is killed and its seed fails saying so (the
  sweep used to wait for it for good), and a worker refused at its hello
  (it reached a different call) is killed and none of its answers are
  used. `dstlint`'s setup-state and run-order rules now also follow a
  test's helper closures and cover `dsttest.Plants`.
- **A data race in a worker is never dropped.** Under `-race`, a seed
  whose worker's race report reached the test's process after its
  answer passed with no `RaceError`; the test's process now waits for
  the report.
- **Half-close.** A simulated connection has `CloseWrite` and
  `CloseRead`, as `*net.TCPConn` does; `dst.CloseWrite(c)` and
  `dst.CloseRead(c)` call them on any connection that has them (a
  simulated connection is no `*net.TCPConn`, so a type assertion to it
  fails in a simulation).
- **Socket methods.** `dst.SetAcceptDeadline`, `SetLinger`, `SetNoDelay`,
  `SetKeepAlive`, `SetKeepAlivePeriod`, `SetKeepAliveConfig`,
  `SetReadBuffer`, `SetWriteBuffer`, `ReadFromUDP`, `WriteToUDP` and
  the `AddrPort` forms call the socket's own method of that name (as
  `dst.CloseWrite` does), so code holding a World's `net.Conn` has what
  `*net.TCPConn` and `*net.UDPConn` have. On a simulated socket a
  listener's deadline and `SetLinger(0)` do what the kernel does; the
  rest are accepted. See Limits for what isn't supported.
- **New files on the simulated disk get the usual umask** (022): a file
  made with `os.Create`'s 0666 is 0644, a directory made with 0777 is
  0755, as on a default Linux or macOS. They used to keep the bits asked
  for.
- **The default disk faults are what real file systems do; what POSIX
  also allows is `faults.StrictPOSIX()`.** The crash oracle
  (`tools/oracle/crash`) ran on ext4 in four modes, XFS, Btrfs, ext4
  without a journal and ext2, on two kernels, and three defaults
  changed to what it saw. Each old behaviour is still there as a fault
  of its own, off unless enabled, and
  `fault.Enable(faults.StrictPOSIX()...)` turns all three on. **A test
  that relied on the old defaults to find a missing directory fsync or
  a record torn mid-line must add it**: those are portability bugs,
  which a default Linux file system hides. So a v0.2 suite that catches
  a missing fsync can go green on v0.3 with the bug still there: a
  write whose directory is never synced now survives every crash, and a
  record torn mid-line is never seen. Turn the strict faults on where
  the suite needs them —

  ```go
  dsttest.Sweep(t, dsttest.Options{
      Seeds:  100,
      Faults: fault.Enable(faults.StrictPOSIX()...),
  }, setup)
  ```

  — or the one fault it is about, `fault.Enable("disk.fsync-strict")`
  or `fault.Enable("disk.torn-bytes")`.
  - **An fsync keeps the path to what it covers.** A file's `Sync` now
    also makes the file's name durable, and any `Sync` the creation of
    every directory above that wasn't durable yet. No file system in
    the oracle ever lost either. The old behaviour (an fsync covers
    only what it names) is the new fault `disk.fsync-strict`.
  - **`disk.torn` tears as a file system does:** of the bytes a write
    overwrites, a prefix that ends at a page boundary; never part of
    what it appends. The old tear at any byte, appends included, is the
    new fault `disk.torn-bytes` (a device that tears a block).
  - **`disk.dirs-unordered` is no longer in `faults.PowerLossEffects()`
    or `dsttest.DefaultFaults()`.** Only ext4 without a journal did what
    it does; it is documented as a file system without a journal.

  **Seeds' histories changed** for runs with these faults on (5 of the
  32 seeds of the kit's determinism golden). In the kit's own examples
  the quickstart and `examples/mistakes/wal` now enable
  `faults.StrictPOSIX()`, because two of their planted bugs need it.
- **The simulated network follows a real kernel in seven more places**,
  each found by running the same scenarios on simnet and on Linux (the
  new network oracle, `tools/oracle/net`). What a test may see change:
  - **Heals are slower.** What a partition held used to arrive at the
    heal. It now arrives at the sender's next TCP retransmission after
    it (200ms doubling to 120s, counted from when the data was sent), so
    a connection that was stalled for a time stays stalled for up to
    about as long again, at most 123s; a later write doesn't hurry it.
    A test that expects recovery within a fixed time of `Heal`, or has a
    short `RecoveryPhase`, may need longer. The same holds after a host
    frozen whole thaws.
  - **Dials across a partition time out.** A dial into a partition used
    to wait for the heal for ever. Its SYN is now retransmitted as
    Linux does since v6.5 (after 1s four times, then 2s to 32s): it
    connects at the first retransmission after the heal, or fails with
    `ETIMEDOUT` after 132.5s. A dial to a powered-off host fails after
    132.5s, not 127s.
  - **An error is reported once.** After `ECONNRESET` or `ETIMEDOUT`,
    later reads return EOF and later writes fail with `EPIPE`; they used
    to repeat the error. A reset that arrives after the peer's FIN gives
    EOF and `EPIPE`, never `ECONNRESET`.
  - **A reset keeps what had arrived.** Data received before a reset is
    still read, then `ECONNRESET`; it used to be discarded. A response
    is still lost to a client whose first call after the reset is a
    write that it gives up on.
  - **Keep-alive gives up after 153.6s**, not 150s: kernel timers fire
    late by their timer wheel's granularity.
  - The retransmission timer gives up without sending once more: a
    partition healed after the last retransmission (826.8s) doesn't
    save the connection.

  **Seeds' histories changed** (24 of the 32 seeds of the kit's
  determinism golden). `devicetest`'s `lifecycle/nothing-crosses-boots`
  accepts the reset from the write or the read, and
  `lifecycle/partition-holds` waits 3s after the heal, so a network of
  your own passes with either behaviour.
- **Simulated connections give up on data that is never
  acknowledged**, as Linux's retransmission timer does with its default
  `tcp_retries2` of 15: a connection with data written to a peer whose
  host lost power or is frozen whole, or across a cut (either way),
  fails with `ETIMEDOUT` 949.7s after the data was sent, keep-alive on
  or off, where a `Read` without a deadline used to wait for ever; a
  retransmission that reaches a host that rebooted resets the
  connection. And an end that is over (reset, or timed out) now answers
  data that still reaches it with a reset, where it used to drop it.
  **Seeds' histories changed** wherever data went unacknowledged (the
  timer's steps; 17 of the 32 seeds of the kit's determinism golden).
- **A freeze now ends even if the host's main process died inside it.**
  A termination begun before a `host.pause` could kill the process
  during the freeze; the pause's end then skipped the thaw, and the
  host stayed frozen to the network for the rest of the run, so the
  restarted process could reach nothing (the nightly sweep found it in
  `examples/systems/consumer`, 49 of 31,000 seeds). The thaw now always
  comes, and a main process started again inside a freeze is held by it
  like any other. **Seeds' histories changed** where that happened (4 of
  the 32 seeds of the kit's determinism golden).
- **A host frozen whole (`host.pause`, `Host.Pause`) answers nothing on
  the simulated network**, as a stopped virtual machine doesn't: a dial
  to it waits (its SYN is retransmitted), what is sent to it is held and
  arrives when it runs again, and its peers' keep-alive probes go
  unanswered, so a freeze of more than 150s ends their connections with
  `ETIMEDOUT`. It used to accept connections and data while frozen. A
  host with one process paused (`process.pause`) answers as before.
  Components hear a freeze through the new optional `sim.Pauser`
  (`Pause()`, `Resume()`), and `sim.Host` has `Paused()`. **Seeds'
  histories changed** wherever a host was frozen with connections to it
  (13 of the 32 seeds of the kit's determinism golden).
- **Every World of a run has its root disk as the device `root` and the
  run's network as `net`**, as the test's factories returned them:
  `dst.Device[*mynet.Network](w, "net")` in a check, from a host's
  World or the harness's own, instead of a variable the factory sets. A
  fault of a test's own chooses the network at a host with
  `fault.Devices[T]("net")` (`HOST/net`), as it could already choose the
  root disk (`HOST/disk`). Two things change for existing tests:
  `dst.Devices[T]` and `dst.OnlyDevice[T]` now count the root disk and
  the network when they are a `T` (`OnlyDevice[device.Disk]` on a host
  with one named mount finds two: ask by name), and a host can't have a
  device of its own named `root` or `net` (the setup panics, saying so).
  No built-in fault's choices change.
- **A network without datagrams can pass `devicetest.Net`.** A network
  whose `ListenPacket` (and `Dial("udp")`) returns an error that is
  `errors.ErrUnsupported` has the six `udp/` checks skipped, each logged
  with `t.Logf` as `NAME: skipped, why`; any other error fails them as
  before. `examples/systems/hubnet` is such a network: a network of a test's
  own, in place of simnet, built on the public packages alone.
- **Simulated connections have TCP keep-alive**, on by default with
  Go's settings (15s idle, a probe every 15s, 9 probes). A connection
  whose peer's host lost power, or is cut off, now fails with
  `ETIMEDOUT` 150s after the peer last answered, where a `Read` without
  a deadline used to wait for ever; a probe that reaches a host that
  rebooted resets the connection without a write. `dst.SetKeepAlive`,
  `SetKeepAlivePeriod` and `SetKeepAliveConfig` change it (they were
  accepted with no effect). A run that keeps a connection idle across a
  power loss or partition longer than that sees the error.
- **`disk.holes` no longer leaves holes in what a file's unsynced
  writes appended.** It still leaves each overwritten page of durable
  data old or new on its own, but the appended range now survives as a
  prefix cut at a page boundary, with no zeros inside the size: what
  ext4's `data=ordered` and XFS do, checked on real file systems by the
  new crash oracle (`oracle/crash`). The old behaviour is the new fault
  `disk.data-writeback` (`faults.DiskDataWriteback()`), which models
  ext4 `data=writeback` or ext2 and is not in `faults.PowerLossEffects()`
  or the default mix: enable it by name. **Seeds' histories changed**
  wherever a crash wrote a file back with holes (8 of the 32 seeds of
  the kit's determinism golden): a seed that failed before may not
  replay, and a failure that needed zeros inside an appended range needs
  `disk.data-writeback` now.
- **Listing through a handle of a removed directory fails** on the
  simulated disk with `ENOENT`, as Linux's `getdents` does; it used to
  list nothing.
- **The simulated disk's `Rename` refuses a directory as the new name**
  (`EEXIST`), as `os.Rename` does; it used to replace an empty one. A
  device that runs the contract suite fails `fs/rename` until it does
  the same. Several error kinds on rare paths now match Linux (`Link`
  and `Rename` check order, `Preallocate` and `Fdatasync` on a closed
  or read-only handle, `MmapRead` through a write-only handle), and
  `RemoveAll` no longer fails when another goroutine removes the name
  first.
- Seeds' histories are now pinned: `internal/determinism` records the
  history of each seed of one program that uses every facility, and
  fails when a change moves any. From here on a change that moves seeds
  says so in this file.

### Fixed

- **A nondeterministic seed's pinpoint reruns try harder, and say why
  when they can't locate the divergence.** The reruns that record every
  step now come in batches of four, with more batches while they all play
  the same, up to twelve in all (they run only for seeds already found
  nondeterministic, so a deterministic sweep pays nothing). When every
  rerun still plays the same — which a source decided per process does
  in one process (a map's order, package-level state, a value fixed at
  init) — the report now says so, and says that a run with worker
  processes (fresh hash seeds, fresh package state) can locate it;
  before, it named no first difference and gave no reason. Two runs whose
  outcomes differ with identical step logs (package-level state that
  moves the outcome, not the schedule) also no longer get a bogus
  "the runs agree" line as their location
  ([nondeterminism-located]).

- **A timer, `Sleep` or context deadline of a huge duration no longer
  fires at once in a simulation.** grpc uses `time.Duration(math.MaxInt64)`
  for a keepalive of "never": adding it to the clock overflowed into the
  past, so the timer fired immediately where Go's runtime saturates it
  (`runtime/time.go`'s `when` pins a too-far fire time to `maxWhen`) and
  it never fires. The same wrap hit a far-future `context.WithTimeout`,
  a clock with an offset or drift (where the conversion itself could
  overflow), and a disk `Stall`. Timers, tickers, sleeps, context and net
  deadlines now saturate the way std does: one std would never fire
  doesn't fire within the run, and one short of the bound fires at its
  true time ([huge-durations-saturate]). Ordinary durations are
  unchanged, and the determinism golden's seeds' histories are unmoved.

- **Service calls now honour the caller's context while the service
  works.** In `dst.Call` to a service host the injected latency slept in
  the caller's goroutine, so a caller with a short deadline could never
  give up while the service "worked" — timeout-but-it-happened was only
  reachable through `FailAfter`, never through timing, against
  `dst.Call`'s own promise. The service's side of the call — the
  decision, the latency, the operation and its Steps, the reply's
  crossing — now runs on in a goroutine of the caller's process while
  the caller waits for the reply or its context: a context ending while
  the service works ends the call with the context's error, and the work
  carries on, its effect landing after the caller gave up or dying with
  the run. The work belongs to the caller's process: a fault on the
  service host doesn't interrupt work already in flight, and a crash of
  the caller's host ends it, as it ends an inline operation. Work still
  running at the run's end is killed with the run and counted the way
  other leftover work is. Service-host seed histories change (the
  determinism golden's are unmoved: its torture has no service hosts)
  ([call-latency-honours-ctx], [call-crosses-to-services]).
