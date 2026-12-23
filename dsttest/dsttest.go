// Package dsttest runs deterministic simulation tests: it sweeps seeds,
// and for each one builds a simulated World of hosts, injects faults,
// checks invariants, and reports failures with a command that replays
// them exactly.
//
//	func TestStore(t *testing.T) {
//		dsttest.Run(t, dsttest.Options{Seeds: 500, Faults: dsttest.DefaultFaults()}, func(h *dsttest.Harness) {
//			for _, name := range []string{"db1", "db2", "db3"} {
//				h.Host(name, func(w *dst.World) { store.Serve(w, name) })
//			}
//			h.Go(func(w *dst.World) { workload(w, h) })     // clients, on the test's own host
//			h.Always("one leader", checkLeaders)            // after every step
//			h.Final("converged", checkConverged)            // after recovery
//		})
//	}
//
// The setup function runs once per seed, possibly in parallel with other
// seeds: keep every piece of state the run uses inside it.
//
// Which entry point:
//   - Run, in a test function: sweeps the seeds and fails the test for
//     each failing one, with its replay line. Most tests need only this.
//   - Sweep, when the test asserts on the Report itself (a planted bug
//     that must be caught, a coverage count); Plants for a set of them.
//   - Explore, guided exploration: forks runs at rare states instead of
//     only starting fresh seeds (-dst.explore=N does it for Run).
//   - RunSeed and RunPath, one run in this process, without a
//     testing.T: replaying a path from code, and the examples.
//
// Each seed runs in phases. The setup function runs at the start of the
// fault phase (Phase reports Faulty), before any fault: a workload it
// starts never finds another phase first. During the fault phase the
// runner injects the faults Options.Faults enables (package faults' and
// the test's own, package fault): it powers hosts off and on, pauses
// them, cuts links, and its disks and network inject their own, at rates
// chosen per seed (swarm testing: each fault is off in some seeds).
// During the recovery phase every host is back and
// the network is whole: a correct system must recover. Then the Final
// checks run. A failing seed prints:
//
//	go test -run '^TestStore$' -v example.com/store -dst.seed=2891 -dst.v
//
// (with -tags when the test binary was built with them), which reruns
// exactly that seed with an event log.
//
// # Worker processes
//
// A sweep's seeds run in worker processes of the test binary, each of
// which runs the test function again from the start up to the sweep it
// serves: code before that call runs once per worker, and the Run,
// Sweep, Explore and Plants calls before it run nothing and return the
// reports they returned in the test's process. So a test can assert on
// one sweep before the next (a planted bug's sweep must fail, then the
// fix's must pass), or decide a later sweep from an earlier report;
// what it must not decide them from is what differs between processes
// (the time, randomness, the environment, a map's order). Keep expensive
// setup in the setup function, or behind a sync.Once. Where workers
// aren't possible (Windows, -dst.inprocess), seeds run in this process,
// with the same results ([exec-same]). A Result's Err keeps the kit's
// own error types (InvariantError, FinalError, ...); an error of the
// program's own comes back as its text, so errors.Is against the
// program's sentinel doesn't match it.
//
// The -dst flags (-dst.seed=N for one seed, -dst.seeds=N, -dst.first,
// -dst.v, and the rest) are listed with go test -args -help, and in the
// site's flags reference. The sweep flags (-dst.seeds, -dst.first,
// -dst.keepgoing) shape Run, the test's sweep, alone.
//
// Verified:
//   - [seed-flags-shape-run] -dst.seeds, -dst.first and -dst.keepgoing
//     override the Options of Run and of no other sweep: Sweep, Explore
//     and Plants run the seeds, first seed and KeepGoing they were given,
//     and say so in the test's log when one of the flags is set. The
//     one-path flags (-dst.seed, -dst.path, -dst.v, -dst.breakat) are
//     Run's alone too: Run replays that path, a Sweep, Explore or Plants
//     runs its own seeds and says so (dsttest.RunPath replays a path one
//     of them reported). -dst.explore and -dst.exploreby still reach
//     Run, Explore and Plants; a Sweep is never guided, and says so in
//     the test's log when Options.Explore.Runs or -dst.explore is set.
//   - [shard-splits-seeds] Under Bazel's test sharding (TEST_TOTAL_SHARDS
//     above 1, TEST_SHARD_INDEX) Run runs the seeds whose offset from the
//     first seed is the index modulo the total, and touches
//     TEST_SHARD_STATUS_FILE: over all shards every seed runs exactly
//     once, and a seed's replay (-dst.seed, -dst.path) ignores the
//     shards. An exploring Run gives each shard its share of the runs,
//     from fresh seeds of its own residue class, explored independently.
//     When the test runner has already sharded by test function (the
//     status file exists: rules_go's test main), -dst.shard=auto leaves
//     Run whole, as slicing it too would run a fraction of its seeds
//     with no other shard to run the rest; -dst.shard=seeds slices
//     anyway, off never. Run alone is sliced ([seed-flags-shape-run]).
//   - [sweep-honours-deadline] A sweep that reaches the test's deadline
//     (t.Deadline, from -test.timeout; or TEST_TIMEOUT seconds from the
//     process's start, as Bazel sets it) stops starting seeds a margin
//     before it (a tenth of the time, 1s to 30s), lets those in flight
//     run on (a worker is ended half that margin later), and returns the
//     seeds it ran with Report.NotRun counting the rest. It fails the
//     test, saying it was cut short: seeds not run are never a pass. A
//     seed still running when its worker is ended is one of the rest,
//     named in that failure, not a failed seed, unless it had run for as
//     long as the whole margin and four times the slowest seed that
//     finished: then it hung ([hung-seed-says-so]). A determinism rerun
//     not started by then never starts.
//   - [seed-range-no-wrap] A sweep (Run, Sweep) or an exploration whose
//     seeds from FirstSeed (or -dst.first) would pass 2^64-1 and wrap to 0
//     fails the test before running any, saying so and where to start
//     instead; a range ending at 2^64-1 runs.
//   - [bundle-in-test-outputs] With TEST_UNDECLARED_OUTPUTS_DIR set and
//     no -dst.bundle, a failing seed's bundle is written under that
//     directory's dst-bundles/, which Bazel keeps under the test's
//     test.outputs (outputs.zip with --zip_undeclared_test_outputs), and
//     the failure says where. The replay line is then a bazel test
//     command naming the target (TEST_TARGET), not a go test one; -dst.bundle still decides when it is set.
//   - [host-and-process] A host's processes (Harness.Process) share its
//     clock, disks and address and fail apart: a kill ends one process,
//     whose disks release its locks and handles (keeping the page cache,
//     what it wrote unsynced included) and whose sockets close as the
//     kernel closes them, while the others carry on; a restart runs it
//     again; pausing one pauses it alone; a power loss ends them all and
//     the host's restart boots them all. Its processes reach each other
//     over loopback, which no link fault cuts. For MaxDown a host is down
//     when its main process isn't running (dead or terminating), or it is
//     frozen or lost; another process's death or pause doesn't count.
//   - [wrapper-keeps-capabilities] A disk wrapped by a type that has only
//     device.Disk's methods and an Unwrap (Unwrap() any, or Unwrap()
//     dst.FS) keeps what the disk can do: the dst helpers (LockFile) and
//     the faults that need a capability (disk.full, disk.stall,
//     disk.corrupt) find it through Unwrap.
//   - [start-dir] A process starts in its start directory (Dir, the
//     disk's root by default), and a restart (a kill and PowerOn, a power
//     loss and the boot) relaunches it there, as a parent relaunching a
//     child chooses the directory again: a Chdir of the incarnation that
//     died doesn't survive, and the start directory itself does.
//   - [call-crosses-to-services] A dst.Call to a service host
//     (Harness.Service) crosses the network to it and back: refused when
//     its request arrives while the host is off or its process dead (op
//     not run); its
//     request held by a cut from the caller's host (op not yet run), its
//     reply by a cut back (op ran), and both by a paused service, until
//     the path clears or ctx ends; another host's calls cross on their
//     own paths. A ctx ending while the service works (the latency, the
//     op, or the reply's crossing) ends the call with the context's
//     error, and the work carries on in the service host's process -- its
//     effect lands after the caller gave up, or dies with the service
//     host: the work belongs to the service host's process, so a fault on
//     the service host interrupts it, and a crash of the caller's host
//     doesn't. A call whose ctx is never done (dst.Do's) ends with
//     errs.Before() (ErrInjected) once the service host dies under it,
//     never waiting for good. Host and process faults don't choose
//     service hosts; service.outage does.
//   - [killed-defers-dont-write] A process killed (or its host powered
//     off) runs none of its deferred functions mid-run: a deferred write
//     and sync is never on disk for its restart, or for a Final check.
//     They never run at all: sched's [killed-runs-no-defers].
//   - [kill-mid-io] A process killed while blocked in a disk call (a
//     stalled disk) never completes it: nothing of that call is on the
//     disk afterwards, when the stall ends.
//   - [old-incarnation-never-runs] After a kill or a power loss and a
//     restart, no goroutine of the old incarnation runs again, whatever
//     it was parked on (a channel, a Cond, a timer, a context): a value
//     sent on a channel it was receiving from goes to the new
//     incarnation's receiver, not to the dead one.
//   - [overlap-refused] Two injections on one target never undo each
//     other: an action on a target already in its state refuses (a link
//     already cut, by link.cut or link.cut-one-way or the test; a host
//     already frozen or off; a process already paused, killed or
//     terminating), and a refused injection has no Undo. So the first
//     one's Undo ends only its own effect, and the second never starts.
//   - [terminate-exits] Under process.terminate, a process whose
//     dst.NotifyContext takes SIGTERM goes down (as after a kill) when its
//     last goroutine returns, or when the grace period has passed on its
//     clock if that is sooner; one with no SIGTERM registration left goes
//     down at once; it is back a downtime after the grace period, and a
//     termination still under way at the fault phase's end ends there,
//     the process killed and restarted. MaxDown counts a terminating
//     process as down.
//   - [exit-restarts] A host process that calls World.Exit is down as
//     after a kill, and its supervisor restarts it after a downtime
//     around SelfCrashRestart; its code is logged, counted (markers
//     "process exited (code 0)" and "process exited (non-zero code)")
//     and Process.LastExit's. A process whose start function returns
//     stays up: a start function is an init, not main. A World.Exit from
//     the test's own goroutines fails the run.
//   - [boot-faults-first] An AtBoot fault injects as a process restarts
//     in the fault phase, before its own code runs, and its chooser sees
//     that process alone (its host, the process and the host's devices).
//   - [crash-mix] host.crash is the old swarm's Crash with Kill: off in a
//     third of runs; of the rest, a quarter kill at every turn, a quarter
//     never, and the rest kill in a uniform share of turns, all on one
//     schedule; host.mass-restart's events are kills in a share drawn the
//     same way.
//   - [gray-mild] In a third of runs, of the gray kinds on in the run
//     (link.slow, link.lossy, link.heal-reset, host.slow, disk.slow,
//     link.udp-block), only one or two stay on, and the rest are off
//     (faults.GrayMild()); disk.stall is drawn on its own, and every other
//     fault's draws are what the seed draws without it.
//   - [failures-replay] A failing seed fails again, identically, when
//     replayed.
//   - [one-history-per-seed] A seed's history (its trace, steps,
//     simulated time, and every value the program reads from the World)
//     is the same in this process and in a worker, at any GOMAXPROCS,
//     with or without the race detector, and from one build of this
//     module to the next unless the CHANGELOG says seeds' histories
//     changed: internal/determinism keeps the recorded histories of a
//     program that uses every facility at once, and fails when one moves.
//   - [nondeterminism-reported] Code whose behaviour isn't decided by the
//     seed (or that depends on something made per process: the check's
//     rerun runs in another process) is reported as nondeterministic,
//     with the step where runs
//     diverge: to the nearest checkpoint, and, when reruns that record
//     every step differ (Divergence.At), to the first step at which the
//     decisions, the code that ran, the random draws or the time differ
//     (saying which), with each run's goroutine there and the code that
//     ran just before it (the goroutine, the site it resumed at and the
//     site it handed off at).
//   - [pools-emptied-between-seeds] With Options.FreshPools
//     (-dst.freshpools), a seed's run in a worker process starts with the
//     process-wide pools empty: the runner runs runtime.GC() twice before
//     each seed, so a library that keeps buffers there
//     (encoding/json/v2's streaming encoders) carves the seed's writes as
//     it would in a fresh process, whatever seeds ran before it in the
//     worker. Without it the pools carry state between seeds, and a seed
//     that depends on them is caught by [rerun-fresh-process].
//   - [rerun-fresh-process] A determinism check's rerun runs in a worker
//     process that has run no job: a seed whose run depended on what its
//     worker's earlier seeds left behind (process-wide pools, package
//     state) is reported nondeterministic, not one whose rerun happened
//     to land on a worker that was already warm. It starts ahead of the
//     seeds not yet started, as soon as a worker can be made fresh for it,
//     never waiting for the sweep's end.
//   - [always-checked] An Always invariant that breaks at any step fails
//     the seed at that step.
//   - [recovery-phase] After the fault phase, every process of every
//     host that isn't lost (sidecars included) is running, none paused,
//     and the network is whole until the run ends.
//   - [workload-never-sees-setup] A goroutine setup starts (h.Go, a
//     host), whenever it first runs, reads Faulty until the fault phase
//     ends: a loop `for h.Phase() == dsttest.Faulty` always does the
//     work.
//   - [io-power-loss-restarts] A host that loses power inside an I/O
//     call (sim.Env.CrashSelf: disk.power-loss-in-io, or a test's own
//     device) during the fault phase is restarted after a downtime
//     exponential around the run's Settings.SelfCrashRestart (from a
//     stream of its own), unless it is already back up, as a supervisor would; it
//     doesn't stay down for the rest of the phase.
//   - [expected-coverage] A sweep fails if a behaviour Sometimes declared
//     never happened in any seed: no seed called its marker or recorded
//     the name (a fault, a host's event). One call of the marker in one
//     seed meets it. A single run (-dst.seed, RunSeed) never fails for it.
//     Mark counts a name (Count, Report.Coverage), at any time, without
//     requiring it.
//   - [empty-sweep-noted] Run logs, for a sweep that passes, what it can't
//     have tested: the faults that were on in some seed and fired in none
//     (built-in or the test's own; a property has no moment it fires and
//     isn't listed), and that no behaviour was declared with Sometimes. A
//     note never fails the test, and a failing sweep has none.
//   - [sometimes-in-setup] Sometimes called once setup has returned
//     panics, naming the behaviour: a requirement declared only where it
//     happens could never fail.
//   - [finds-planted-bugs] Known-bad systems (a WAL without fsync, a pool
//     that deadlocks) fail within the default number of seeds.
//   - [workload-finishes] Workload goroutines still running when recovery
//     ends fail the seed. That covers h.Go goroutines and those they
//     started; the report names what each waits for, and Final checks run
//     only after the workload is done. A goroutine its host's crash or
//     kill ended is done (a workload goroutine may start goroutines on a
//     host it then crashes).
//   - [slow-is-not-stuck] Unfinished workload is reported as slow if it
//     finishes during one more fault-free recovery phase, else stuck.
//   - [never-crash] The runner never crashes a NeverCrash host: no
//     fault powers it off, kills or loses it, and a device's CrashSelf on
//     it is refused (whatever its per-call fault declares), as is any
//     CrashSelf once the fault phase is over.
//   - [fresh-seeds] -dst.first=random starts each sweep from a new seed,
//     and -dst.first=N from N.
//   - [keepgoing-lists-all] With KeepGoing, the option or -dst.keepgoing,
//     Run lists every failing seed; without it, the first three.
//   - [json-records] -dst.json writes, for each Run call, one record per
//     seed run in run order (SeedRecord: its outcome, a failure's kind,
//     check and message, its replay command, and the bundle the report
//     printed for it) and then one SummaryRecord, each a line carrying
//     JSONSchema; to a file, appending, or with "-" to standard output.
//   - [json-records-compatible] The records an earlier release wrote
//     (internal/compat/testdata/vX.Y.Z/seeds.jsonl, one directory per
//     release) decode into SeedRecord and SummaryRecord with every field
//     they hold still named by the struct (none renamed or dropped), and
//     carry a schema this release reads.
//   - [skew-explores] Host clocks stay within the Clock bounds; fast,
//     slow and at-bound clocks all occur.
//   - [points-only-in-fault-phase] Fault points fail and Buggify points
//     fire only during the fault phase, and never with fault.Points and
//     service.outage off.
//   - [exact-time] In half the seeds goroutines' work takes a little
//     simulated time during the fault phase (Settings.WorkChance), which
//     the report's settings line says; in the others, in the recovery
//     phase and with Options.ExactTime it takes none, but for the loops
//     sched's [busy-loop-takes-time] ends, the runner's own goroutine's
//     (setup, a Final check) included. A dst.Work takes its typical time
//     there, and a drawn one in the fault phase without ExactTime.
//   - [faults-on-time] The faults a run's schedule injects strike at the
//     times drawn for them, whatever the program does meanwhile.
//   - [points-overrides-not-dropped] Options.Points set with no fault
//     point enabled (neither fault.Points nor a point's name), alone or
//     with points.latency on (the points then only add latency), fails
//     every seed, naming the overrides and saying to enable fault.Points;
//     with the points enabled they apply.
//   - [fault-names-checked] A name Options.Faults enables that is no
//     fault's must be a fault point's: the points it matches are then on,
//     and the others quiet, as are those Off names. A sweep in which no seed reached such a point
//     fails, naming it (and the fault it looks like): a mistyped fault
//     would leave the test running with no faults. As with Sometimes, a
//     single run never fails for it; a shard, or a sweep of one seed,
//     fails only for a name that looks like a fault's.
//   - [outages-explore] With service.outage the runner takes whole
//     services down: every point of the service fails together.
//   - [faults-independent] Turning faults on or off leaves the times of
//     every other fault's turns as they were (each draws its waits from a
//     stream of its own), and what they hit too unless the faults turned
//     on change what is up (a mass restart takes hosts down).
//   - [faults-in-phase] A fault (a built-in or the test's own) is
//     injected only in the fault phase, and every injection's Undo (and
//     each Next after it) runs by the phase's end: what lasts longer is
//     ended then, before the recovery phase. Then's later part starts
//     only inside the phase: one still due at its end isn't injected.
//   - [swarm-turns-off] Across seeds every enabled fault is on in some
//     runs and off in others (each its own draw, OffShare of the runs
//     off, a third by default; one declared OffShare 0 is on in all); the report's faults line names exactly
//     the faults on, each with its settings, then how many are off.
//   - [set-off-override] In a run, a Mix's Set overrides a fault's
//     declared settings (OffShare 0 keeps it on in every run), Off removes
//     it, and a Set, Off or Cap naming no fault fails the run, as does a
//     Set of a Param the fault can't honour (fault.ParamReporter: a
//     Schedule on a property, an Every on host.mass-restart). A Together
//     passes Lasting, Size, Cap, Level and Chance to its parts; host.mass-
//     restart honours OffShare and Level.
//   - [happens-gated] A device's Happens is true only for a per-call
//     fault the Mix enables and the swarm left on, in the fault phase,
//     at its run's rate, and never on a NeverCrash host's devices for
//     a fault that AvoidsSpared; Has holds a property for the whole run.
//   - [states-explored] Each run records where it first reached each
//     abstract state (Harness.State), a sweep counts the distinct states
//     its runs reached, and exploring by states forks from rarely reached
//     ones: a bug after a rare state no marker or interleaving shows is
//     found several times more often than by a sweep or the other signals.
//   - [progress-explored] Each run records where its high-water mark of
//     each progress quantity (Harness.Progress) first reached each level,
//     a sweep reports each quantity's highest value, and exploring by
//     progress forks just after a level is set, progress drawn before
//     states and both before markers and pairs: a bug behind gates a run
//     is doomed by failing is found where a sweep and exploring by states
//     find nothing.
//   - [intervals-covered] Harness.Now is the timeline's clock (the test
//     host's, true time) at every moment; Intervals.Covered is the
//     length of the window the intervals' union covers (one still lasting
//     to the window's end), and Overlaps whether any meets it.
//   - [mount-in-tree] Mount takes a directory inside the host's tree:
//     it panics, naming the directory, on an absolute one, "", "." or
//     one outside the tree; a clean relative one ("wal", "data/wal/")
//     mounts.
//   - [bundle-replays] A sweep's first failing seed gets a bundle, named
//     under its replay line: its path, replayed, has the bundle's
//     fingerprint, which is the sweep's; a rerun that doesn't reproduce
//     the seed writes none, and says so.
//   - [bundle-zero-cost] A passing sweep records nothing; a failing one
//     reruns one seed with a recorder.
//   - [bundle-stacks-the-run] A bundle's stacks.txt lists in full only
//     the run's goroutines, at most 500, and says what it left out.
//   - [bundle-complete] A bundle names the failed check, its kind and
//     step, holds the failure as its last event, every logged line with
//     its step, host and process, an event for every fault event of the
//     timeline, and every process's goroutines.
//   - [exec-same] A path's Result is the same, in every field but those
//     measuring real time (Wall, Warnings), run in the test's process or
//     in worker processes, one or several at once; a Result crosses
//     processes whole, the kit's errors as their own types. The exception
//     is [heap-limit]: a heap failure depends on what the process holds
//     (its budget, the other seeds running in it, the Go runtime), so a
//     seed may fail it in one place and pass in another.
//   - [process-end-is-one-seed] A seed whose run ends its worker process
//     (os.Exit, os.Exit(0) too, log.Fatal, a fatal runtime error, a
//     signal) is one failed seed, "seed N ended the process", with what
//     it printed and its replay line; the sweep goes on.
//   - [hung-seed-says-so] A seed whose worker never answered and was
//     ended at its timeout (a little before the test's deadline) is
//     one failed seed, "seed N hung, or needs more time than it had: its
//     worker gave no answer before the test's timeout", with how long it
//     had run (a slow seed can't be told from a hung one) and the worker's
//     goroutines. Its first line, the Signature, doesn't vary with that
//     time.
//   - [heap-limit] A seed whose memory in use grows, while it runs, by
//     more than its worker's heap budget (-dst.budget heap:, which is
//     also what replaces the worker; 0 for no limit) fails as a
//     LimitError whose message starts "heap:" and names its size and
//     the limit, in a worker process and in this one (the budget of
//     every seed at once). Memory the collector would free doesn't
//     count. A baseline already holding over half the limit is
//     collected first, so growth is measured from what was live: growth
//     of a limit and a half or more always fails; less can hide only in
//     garbage the process held before the run started. The failure
//     depends on the machine, so it is never rerun for determinism,
//     never bundled, and adds nothing to the run's fingerprint; a
//     replay may not reproduce it. A recording rerun (a bundle's, a
//     nondeterministic seed's pinpoint reruns) runs
//     under no limit: what it records would push it past the limit the
//     run it repeats kept to, and lose the bundle.
//   - [worker-recycle] A worker whose runs left its budget of goroutines
//     parked for good, or of heap, or of runs, is replaced.
//   - [no-seed-in-coordinator] Under worker processes, no run of a sweep,
//     an exploration, a determinism rerun, a bundle's rerun or a corpus
//     replay runs in the test's own process.
//   - [notes-cross-processes] A run's notes (Harness.Note) reach the test
//     whole, in seed order and each run's in order, the same from worker
//     processes as in the test's own; a value that can't cross processes
//     fails its run, saying so.
//   - [worker-same-call] A worker that reached a runner with other options
//     than the test's (the test took another path in a new process) is
//     refused: the sweep fails, saying so, rather than the worker
//     answering for it.
//   - [worker-replays-earlier] In a worker, each Run, Sweep, Explore and
//     Plants call (and a shrinker's runner) the test makes before the one
//     the worker serves returns what it returned in the test's process:
//     every exported field of the Report, a Result's Err as errors.As
//     finds the kit's error types in it, and a call that failed the test
//     fails it there too. Reports past 64 MiB in all are not handed
//     over: those calls return an empty report.
//   - [worker-same-path] A worker whose test, before the run it serves,
//     makes a run the test's process didn't make, skips one it made, or
//     makes one with other options is refused: the sweep fails, the
//     worker saying which run differed.
//   - [worker-explains-early-end] A worker whose test ends before the
//     run it serves says so in the output the sweep's failure shows:
//     which run it serves, the last run the test made before it ended
//     (file:line), and whether that run returned the test's own report
//     (the path depends on something else) or an empty one, too large
//     to hand over.
//   - [worker-gomaxprocs] Unless the environment sets GOMAXPROCS (or
//     -test.cpu is given), each of a sweep's workers runs with
//     GOMAXPROCS 1, however many there are.
//   - [worker-races-reported] In a -race build without race detection
//     (Options.Race, -dst.race: then [race-verdict] judges), a data race
//     the race detector reports in a worker process during a seed's run
//     fails that seed, and no other seed of that worker, with a RaceError
//     carrying the detector's report. A seed that also failed on its own
//     keeps both: the RaceError wraps the seed's own failure, so errors.As
//     finds each and the message shows each; the race decides the Kind,
//     its report poisoning the whole worker process.
//   - [path-roundtrip] A path parses back from its string as itself
//     (swaps included, whose goroutine names hold "/", "#", spaces and
//     quotes).
//   - [path-clone-keeps-all] A path the kit builds from another (Then,
//     dst why's "what it needs" trials and its reported path, shrink's
//     candidates) keeps every part of it not being changed: its forks,
//     drops, call drops and swaps; and changing the new one leaves the
//     old one as it was.
//   - [path-text-replays] A path's replay flag (in a failing seed's
//     replay line), pasted into a POSIX shell, hands -dst.path the path's
//     text exactly, and that path replays the run it names (the same
//     fingerprint).
//   - [bundle-names-env] A failing seed's bundle names the environment
//     variables the seed's replay read (os.Getenv and os.LookupEnv, from
//     Go's test log) and whether each was set, never a value; Go's and
//     the kit's own (GOMAXPROCS, GODEBUG, GORACE and the like, DST_*, the
//     test runner's TEST_*) are left out, and the seed's replay line
//     starts with NAME="${NAME?}" for each one that was set (under Bazel,
//     has --test_env=NAME): run as printed it takes the shell's value, and
//     fails where there is none.
//     A name no shell can assign is named beside the line instead.
//   - [env-per-test] A Run's replay lines name only the variables its own
//     failing seed's capture found: a later test whose capture fails, or
//     a parallel one, never shows another test's.
//   - [env-capture-bounded] The capture replays the path in a process of
//     its own (-dst.inprocess: the setup's reads are caught under race
//     detection's workers too), beside the bundle's rerun, and stops the
//     run at its budget (twice the seed's run, at least a second; a hung
//     step at it too). Stopped early, it says so in the report and the
//     manifest (extra "env": names may be incomplete), and the reads made
//     before the stop are named.
//   - [breakat-stops-there] With -dst.breakat=N (one seed), the task
//     taking step N calls runtime.Breakpoint on its own goroutine as it
//     takes the baton, before running any of the step; the run is
//     otherwise the same (its fingerprint), a pause there is no stall, and
//     a sweep refuses the flag.
//   - [breakat-state-per-run] A -dst.breakat run starts with no state of
//     an earlier one in the process (its trap, debugWhere, its
//     scheduler), lets its scheduler go when it ends, and such runs go
//     one at a time.
//   - [breakat-takes-moments] -dst.breakat takes a moment as well as a
//     step, with -dst.momentsfrom=BUNDLE (and -dst.from=STEP for the
//     relative ones): the trap springs once, at the step the resolver dst
//     explain uses gives for the moment; a moment that doesn't resolve
//     traps at -dst.from with the resolver's error in debugWhere.
//   - [debug-where-is-the-step] At the trap, debugWhere is the step, its
//     simulated time, the goroutine that takes it with its host and
//     process, its waker, the bundle's last events before it and the
//     watches' values and changes, as the scheduler has them.
//   - [debug-detects-drift] At the trap, the run's decisions up to the
//     step are compared with the bundle's: debugWhere.Integrity is "same"
//     for the bundle's own code and for any step before an edit's first
//     difference, "differs" at or after it, with the first different step
//     in Drift (the text dst explain gives), and "unchecked" without a
//     bundle.
//   - [debug-stops-in-your-code] At the trap, debugWhere.CodeFrame (the
//     frame the session selects) is the goroutine's innermost program
//     frame, the first of FramesFull; Frames are short sites; an event's
//     text does not repeat its kind. A session runs on to that frame only
//     if the step gets there: see [debug-step-is-true].
//   - [debug-step-is-true] Under -dst.breakat, when the task that took the
//     trapped step ends it (yields, parks or finishes, as it hands the
//     baton on), the scheduler calls the hook once, at that step, on that
//     task (Options.OnBreak(true), with the step count BreakAt already is
//     as its only state; the run's decisions don't move); the run's
//     debugWhere.Ended is set then and stepEnded, a function a debugger
//     stops in, is called. A session that ran from the trap toward the
//     program's frame and stops in stepEnded knows the step doesn't return
//     there.
//   - [debug-labels-in-simulation] Under -dst.breakat only, each
//     simulated goroutine carries the pprof label dst=host/name#id beside
//     the run's label the stall watcher reads.
//   - [at-is-the-step] With -dst.at=N (one seed, and -dst.json), the run
//     stops at the start of step N, between steps, without failing, and
//     writes what the cluster looked like: the goroutines (each one's wait,
//     waker and stack cut to the program's frames), the faults active and
//     the components' descriptions. It equals what a check run between
//     steps captures at the last call before step N begins (3 seeds, 5
//     steps each, with a user-written device among the components), and
//     the task it names as taking the step is the step log's.
//   - [at-detects-drift] -dst.athash (the bundle's hashes at step N) makes
//     a capture of a run that differs carry the run's step log, so the
//     first differing step can be named; code edited after the bundle was
//     written is found at the first step it differs at, when that is at or
//     before N.
//   - [html-self-contained] A bundle's page loads nothing from outside
//     and has a lane for every host.
//   - [released-runs-hollow] Once a run's Result is complete, what the
//     run owns is emptied in place: its scheduler's tasks, timers, logs
//     and machines; its devices' contents (simdisk's files, those only a
//     closed or stale handle reaches included; simnet's unread and
//     in-flight data); and the test's callbacks (checks, State and
//     Progress functions, hooks) with what they close over. The
//     goroutines it left parked for good keep only shells, their stacks,
//     and what their own frames hold; a run the watchdog aborted is left
//     whole (its last goroutine may still be running).
//   - [late-callers-survive] A goroutine the World didn't start can go on
//     using a run's sockets, files, disk and World past its end without
//     crashing the process. A run it had used while it was on (which
//     fails it) is left whole, devices of the test's own included. A run
//     it first uses afterwards is released: a built-in device's socket or
//     file handle answers that it is closed, the disk is empty, and the
//     World's clock and goroutines do nothing. Not covered, being data
//     races of its own: two such goroutines on one disk at once, and a
//     first use in the instant the run is being released.
//   - [nondeterminism-located] Run, Sweep and Plants report a
//     nondeterministic seed alike (Run and Plants as a failure, Sweep in
//     its log, the test judging the report): with where its runs first
//     differed when reruns recording every step played differently
//     (the step; what differed there: the scheduler's decisions, the code
//     that ran, the lock or channel it waited at, the goroutines woken
//     before it, the draws, the time; and each run's goroutine and code).
//     The reruns come in batches of four, with more batches while they
//     all play the same, up to twelve in all; if every one of them played
//     the same, the report says so, and why a source decided per process
//     (a map's order, package-level state, a value fixed at init) then
//     needs a run with worker processes to be located.
//   - [nondeterministic-bundles] A nondeterministic seed's reruns write
//     their bundles (bundles on): two runs that played differently are
//     kept, as A and B beside the seed's bundle directory, and the report
//     names them for dst diff; the others are removed, and all of them
//     when every rerun played the same (nothing to compare).
//   - [devices-released] Once a run's Result is complete, the runner
//     calls Release, once, on every device that is a device.Releaser:
//     each host's disks, mounts and named devices, the test's own
//     included, then the network; a goroutine the run left parked
//     holding one keeps what Release left of it.
//   - [on-release-called] Each function Harness.OnRelease registered is
//     called once, in order, at the same point, after the devices.
//   - [corpus-entry-versioned] A corpus entry carries its format's
//     version and its run's fingerprint as "fingerprint". An entry from
//     before versions ("trace" for the fingerprint) reads as before; one
//     from a newer go-dst-kit, or one that isn't an entry, fails the test
//     with a message naming the file and what to do (update go-dst-kit,
//     or delete the file), never an obscure parse error. The entries
//     every earlier release saved (internal/compat/testdata/vX.Y.Z/corpus)
//     load.
//   - [replay-writes-bundle] A failing replay (-dst.seed, -dst.path) writes
//     the seed's bundle where a sweep would, rerun in a worker process as a
//     sweep's is, and says where in its failure. A passing one writes none,
//     nor does -dst.bundle=off, -dst.breakat or -dst.at. dst replay, which
//     reads a bundle, turns it off.
//   - [replay-command] A failing seed's replay line, and a failing corpus
//     entry's, is a command that replays it: -race when the test binary is
//     a -race build (Bazel's race setting under Bazel, when the run had
//     race detection or the build is one), its build tags, -asan, -msan and
//     -ldflags,
//     -run for the test, a subtest's every level anchored and quoted
//     (-run '^TestSub$/^limit-35$'; Bazel's --test_filter the same), -v, the package, the seed or path,
//     -dst.v, the -dst flags the run had that decide its outcome
//     (-dst.strict, -dst.freshpools, -dst.lockdep, -dst.lockdepmax=N,
//     -dst.race and the other detectors'), -short, and, after -args, every
//     flag of the test's own the command line gave: a replay is a fresh
//     process, and without them it can pass; what Options say the test sets
//     itself. The run's record carries the -dst flags, and every replay
//     line -- go test, Bazel, the corpus, the JSON output, the bundle --
//     appends them, so a new one plugs into the same list. The bundle's line
//     leaves out the values that can be secrets ([bundle-withholds-values]).
//   - [one-replay-one-run] A test's Run, Sweep, Explore and Plants calls
//     are numbered in the order it makes them, from 1. A bundle of call
//     k >= 2 is in a directory of its own (TEST#k) and its manifest's
//     "run" is k; the replay line of such a call carries -dst.run=k,
//     which makes the other calls return at once with a log line, so one
//     replay plays one Run's seed (its fingerprint is the sweep's), and
//     writes one record to -dst.json.
//   - [env-set-by-test] A variable the test sets itself (os.Setenv,
//     t.Setenv, before the Run or inside it) is recorded in the bundle
//     with set_by_test, by name, and left out of the replay line's
//     NAME=…: the capture replays in a process that starts with the
//     environment this one started with and compares the variables at the
//     Run's end. A variable the user's environment decides is not marked.
//   - [plants-explore] With Options.Explore.Runs (or -dst.explore), Plants
//     explores each sweep, as Run does, so a plant only guided
//     exploration reaches is caught.
//   - [run-prints-progress] Run's summary says how many distinct states
//     the sweep reached (Harness.State) and each progress quantity's
//     highest value (Harness.Progress), when the setup registers them.
//   - [via-readable] A forked run's record of the feature it was forked
//     for (its via, kept for exploration and the tests) is in words,
//     never with a NUL: "o:A then B", "g:NAME at level N" (and "m:",
//     "p:", "s:" as before); its progress levels' String reads the same
//     way.
//   - [carriers-earliest] A feature's carriers are the runs that reached
//     it earliest (a later one replaces none), so its forks get the most of
//     the run.
//   - [faults-numbered] Every injection of a fault (a built-in or the
//     test's own) is numbered in firing order (as Path.Drop counts), is
//     the marker "fault: NAME" (coverage, and an anchor for forks), is
//     an entry of Result.FaultLog with its event line in the log, and the
//     fault, with its run's settings, is on the report's faults line.
//   - [globals-outlive-processes] A package-level variable is not per
//     process: a simulation is one Go process, so every simulated process
//     of a run shares it, and a restarted process sees what its dead
//     incarnation left in it (a sweep's parallel seeds share it too).
//     Only what a process builds in its start function is fresh at a
//     restart. State that must die with a process belongs to an instance
//     the start function makes (dstlint's [flags-global-mutable] reports
//     the package-level kind).
//   - [host-pause-holds] A host freeze holds the host's processes as it found
//     them: its thaw resumes only those it paused (one a process.pause
//     holds stays paused until that ends), a process's own pause, kill or
//     termination is refused while the host is frozen, and a process
//     restarted then starts frozen, the main one included. A freeze ends
//     when its thaw comes, whether or not the main process lived through
//     it (a termination begun before the freeze can kill it inside):
//     the host's devices hear the thaw, and the process started again
//     afterwards runs and reaches the network.
//   - [cut-owners] A cut link stays cut while anything holds it: a
//     fault's heal doesn't lift the test's own Partition of the same link
//     (Harness.Heal ends every cut).
//   - [at-boot-is-power-on] fault.AtBoot fires when a host powers on, not
//     when a killed process starts again on a host that stayed up.
//   - [nested-injection] An injection made inside another (a boot during
//     a test's own reboot action) has its own outcome: the outer one is an
//     injection if it acted, whatever the inner one did.
//   - [user-fault-facilities] A test's own fault (declared with package
//     fault's API) gets every facility the runner gives a built-in one:
//     its injections are numbered, marked and in the FaultLog; what it
//     does to a target is on the timeline, under its name and event
//     number; fault.MaxDown refuses it as it refuses a built-in; the
//     swarm turns it off in some seeds (its OffShare, a third by
//     default); and a strike fork can fire it.
//   - [skip-is-a-refusal] An injection whose action calls
//     Injection.Skip(reason), and did nothing else through the runner, is
//     refused as a limit refuses a built-in fault: the log says "NAME:
//     skipped (reason)", it is no entry of the FaultLog, its marker isn't
//     counted, and its turn keeps its number (the next event's number is
//     one more). One that also acted (froze a host) is an injection.
//   - [timeline-periods] What a device reports of itself (device.Period)
//     is on the timeline, on that device, as it happened: each disk stall
//     (a Stalled entry exactly in the runs disk.stall fired, inside the
//     fault phase, named disk.stall with its event's number, spanning the
//     stalls the event log shows: merged when one begins before the last
//     ends, cut short by the disk's power loss or the fault phase's end),
//     a full disk (from its event to the fault phase's end), a slow disk
//     (exactly when its fsyncs are slow), a slow, lossy or UDP-blocking link (as h.Link has it), and a latency
//     spike (one Slow entry on every link, target "", all run).
//   - [fork-strike-prefix] A fork that strikes replays its parent's run up
//     to the fork exactly, as any fork does: the injector learns of the
//     fork when it is applied (it is woken), and doesn't poll for it.
//   - [drop-keeps-draws] The injector numbers its fault events (each
//     fault's turn, and each strike, in firing order) and leaves out the
//     effects of those a path's Drop lists, and nothing else of its own:
//     every other fault event fires at the same time, with the same
//     number and class, and a dropped one keeps its turn and its draws
//     (Choose is still asked; each injection draws from a stream of its
//     own); so the run is the same up to the first dropped event and
//     differs after it only through the system's response. A path
//     without Drop (or one dropping events that never fire) runs exactly
//     as before. Result.FaultLog lists the events that injected a fault,
//     with the numbers, classes and times the event log shows.
//   - [call-faults-numbered] Every firing of a per-call fault (a
//     component's Happens answering yes: a built-in device's, a
//     user-written one's, a test's own fault) is a call fault, numbered
//     in a sequence of its own from 1 in firing order, with the log line
//     "inject: call fault N at T: NAME on COMPONENT" and, in a run that
//     records its events (or dst why's), an entry of Result.CallLog (a
//     run that doesn't keeps none: the same run, with an empty list); the
//     fault events keep their own numbers (Path.Drop's are unchanged),
//     and numbering draws and moves nothing: a path dropping a call fault
//     that never fires runs exactly as the plain path.
//   - [call-fault-drop] A path's DropCalls ("~cN") leaves call fault N's
//     effect out: its firing's draw is made, it keeps its number (its line
//     says ", dropped"), Happens answers no there, and nothing else of the
//     runner's changes (every other answer of every component's streams
//     is the same; the run is the same up to it and differs after only
//     through the system's response); it is no CallLog entry and its
//     marker isn't counted. Unlike a fault event's drop, the component's
//     own draws for the effect aren't made (the component never sees the
//     firing).
//   - [why-same-way] dst why's "fails the same way" (-dst.why): the same
//     failure kind and, when the seed's failure names a check (Always,
//     Final), the same check; else, or with "-same sig", the same
//     Signature. A pass never is.
//   - [why-window-holds-the-plant] For a failure planted at a fault (a
//     user-written device's per-call fault, or a scheduled fault event,
//     that poisons the run when it fires), dst why's window holds the step
//     the fault fired in, and "what it needs" names exactly that fault, by
//     its number in its own sequence (event N, call fault cN).
//   - [why-needs] "What it needs" drops the seed's numbered faults (its
//     fault events and call faults, together, by class, then one at a
//     time from the last to fire) keeping each drop under which the run
//     still fails the same way; the faults left are each needed (dropping
//     one more doesn't fail the same way), and each per-call class that
//     fired is also switched off once, its outcome reported apart. Every
//     trial, and the path it reports, is the seed's path (its forks and
//     swaps kept) with the drops added ([path-clone-keeps-all]).
//   - [why-needs-own-faults] "What it needs" says only what its runs
//     showed: the faults that take effect in the reduced run (the path it
//     prints) are candidates too, for up to three rounds; a settled
//     answer names exactly the numbered faults that take effect when the
//     printed path is replayed (none, if none do), and an unsettled one
//     names the ones it didn't try to drop; a path that doesn't fail the
//     same way is said so.
//   - [why-needs-points] Fault points (dst.Inject, Buggify, dst.Call's
//     Options.Points) are not numbered, so dst why can't drop them: when
//     any fired in the seed's run, "what it needs" counts and names them
//     and never says the failure needs no fault.
//   - [why-window-names-what-matters] dst why's window text says, when
//     "what it needs" is settled and shows that none of the numbered
//     faults that fired in the window is needed, that they aren't the
//     cause, and then neither points at the window nor at a later fault
//     that isn't needed; a window that starts at the run's first step
//     prints the seed's configuration (faults, settings, devices,
//     features) and the program's own lines, not the spawns and clock
//     offsets.
//   - [why-wall-budget] dst why says about every 5 s which stage it is in,
//     how many runs are done of the expected, the time elapsed and an
//     estimate, and starts no run once its wall budget (-wall, 3 minutes
//     by default) is spent: the answer then marks each part (when it
//     became certain, what it needs, what single change avoids it)
//     complete or not, says what it did in the part it stopped in, names
//     parts it didn't run, and gives the command that continues with a
//     bigger budget. A part that finished is the answer an unbudgeted
//     search gives, and a budget that is not reached changes no answer.
//   - [why-calllog-when-needed] Of dst why's runs, only the seed's run,
//     the recording run of part 2 and the reduced run of each round of
//     "what it needs" keep and ship their call-fault log (Result.CallLog);
//     the futures, trials and luck checks don't.
//   - [why-changes-avoid] dst why's part 2 tries single changes in the
//     range part 1 gives (internal/why's [why-changes-range]): each drop
//     of a numbered fault fired there and each swap of a goroutine that
//     could have taken a step there (its path's @S="G"), every other draw
//     kept; and labels each that passes by the luck check
//     ([why-luck-check]). For a failure planted at a fault (as in
//     [why-window-holds-the-plant]), dropping that fault avoids it; when
//     later firings of the fault would poison the run too, no single
//     drop does, and it says it needs more than one change.
//   - [why-change-names-the-pair] For a planted ordering bug (a worker
//     that calls wg.Add itself, and a closer that may Wait first), part 2
//     names the swap that runs the worker, about to start, instead of the
//     closer as avoiding it, under uniform scheduling and under PCT, and
//     its path replays as a pass.
//   - [why-certain-from-the-start] A failure every run under the setup
//     has (a configuration bug) is "certain from the start", with no
//     bisection.
//   - [why-never-certain] A failure decided by a draw in the failing step
//     itself (a rare-luck seed) is "never certain".
//   - [fork-strike] A fork that strikes (Fork.Strike) gets one injection
//     of a scheduled fault that is on (any of them, a test's own too),
//     within strikePoll of the fork, during the fault phase; a strike
//     fork applied after the fault phase injects nothing and leaves the
//     recovery phase its length; a path without strikes runs exactly as
//     before, and a strike survives the path's text form.
//   - [explore-known-failures] A guided run that fails the way an earlier
//     run did (by Signature) closes its root, so forks don't keep
//     re-finding a bug decided before their fork point.
//   - [explore-spreads] Exploration mixes fresh seeds (half by default)
//     with forks, and doesn't dig into one root seed for long: forks of a
//     root that find nothing new are capped (Explore.RootBudget), and a
//     feature's carriers come from distinct roots.
//   - [gray-explores] With the gray faults (faults.Gray()), across seeds:
//     slow links, lossy links losing segments, connections reset at a
//     heal, slow hosts stalling, and slow disks all occur; none of the
//     stalls, losses or resets happen after the fault phase.
//   - [timeline-names-call-fault] A bundle's timeline entry begun by a
//     per-call fault (a component's power loss inside its call, a user's
//     component included) carries that firing's call fault number (its
//     "call", the moment "fault cN"), the number the event log gives it.
//   - [timeline-is-faithful] The timeline's Down, Paused and Cut entries
//     are exactly the crashes and kills to their restarts, the pauses to
//     their resumes (or the crash that ended them), and the blocks to
//     their heal, at the true times they happened, whoever caused them,
//     for every process (a sidecar's on its own target, "b/side"); no
//     process runs inside one of its Down or Paused entries; each
//     entry a fault began names it and its event (Result.FaultLog's N),
//     and one the test began names none.
//   - [latency-through-wrappers] The run's Settings carry its network's
//     latency (device.LatencyReporter) found through dst.As, so a test's
//     network that wraps another and Unwraps keeps it.
//   - [rate-is-the-runs] Harness.FaultSettings(name).Rate is the rate a
//     device's Happens fires at in the run (a per-call fault's, set by
//     the Mix or drawn), and a property's share; 0 for a fault off this
//     run or scheduled.
//   - [fault-settings-are-the-runs] Harness.FaultSettings is what the
//     fault runs with: a built-in's Every and Lasting are the means its
//     injections' gaps and lengths average (host.slow's stalls and gaps
//     included), a per-call fault's Rate its chance; zero when it's off.
//   - [quiet-is-complement] Harness.Quiet (Timeline.Quiet) is exactly
//     the stretches no entry touching the hosts covers: on one of them or
//     their disks, or on a link between two of them; an instant splits a
//     window.
//   - [limits-hold] With fault.MaxDown(n), no fault ever has more than n
//     hosts down at once (crashed, killed, lost or frozen; the test's
//     own actions aren't limited, but count), a power loss inside an I/O
//     call included. Only a host's main process counts, so an action on
//     another process is never refused by MaxDown, and service hosts are
//     neither counted nor limited (an outage isn't a host down). With
//     MaxCut(n), no fault leaves more than n links
//     cut at once (one way each). A refused injection is logged as
//     skipped, with the limit, and isn't a fault event of the FaultLog.
//   - [cap-holds] With fault.Cap(name, max), every size the named fault
//     draws (a property's included: a slow link's added latency) is at
//     most max.
//   - [corrupt-reported] With disk.corrupt, files are silently corrupted
//     on crashable hosts, running or down (data at rest), during the
//     fault phase only, and
//     Harness.OnCorrupt is told of each, the file reading otherwise than
//     written; without it nothing is corrupted.
//   - [gray-udp] With the gray faults, across seeds, lossy links lose
//     datagrams and some links drop all UDP while TCP flows; neither
//     happens after the fault phase, nor without them.
//   - [losses-are-final] A lost host never boots again, even when a
//     restart was already scheduled; the runner loses only hosts the
//     test's OnLoss accepts at that moment, and reports each loss once.
//     A fault that asks whether a host may be lost (host.lose), with
//     no OnLoss, fails the seed.
//   - [boots-are-no-ones-work] A host restarted from a workload
//     goroutine doesn't count as that goroutine's work.
//   - [after-kill-fails] A file, a connection, a listener or a UDP socket
//     of a process that died (killed, or its host powered off), used
//     afterwards through Go memory the real process couldn't have shared,
//     fails the run with an EscapeError naming it. A killed process's own
//     deferred Close at the run's end, and a handle the program closed
//     itself, don't.
//   - [kill-keeps-writes] process.kill kills a process and never powers
//     its host off: Host.Killed says so at the next boot, and the
//     process finds everything it wrote (synced or not), where a power
//     loss may lose what wasn't synced.
//   - [goroutines-are-the-live-ones] A host's Goroutines are exactly
//     its current incarnation's goroutines that haven't returned: a
//     returned one isn't listed, a parked one is, a crashed incarnation's
//     aren't after a restart, and another host's never are.
//   - [worlds-not-finds-strays] WorldsNot reports every *dst.World in
//     v's graph that isn't w, with its path, wherever it sits: behind a
//     pointer, an interface, an unexported field, in an array, a slice,
//     a map's key or value; it reports none that is w, none inside
//     the World's own types (package dst's), and it ends on cycles.
//   - [mass-restart] With host.mass-restart, across seeds: an event takes
//     at least half the crashable hosts (not NeverCrash, not lost)
//     down within its spread (at most 10s), and every one comes back,
//     every process of it in a kill event; it
//     takes no NeverCrash host, and no host goes down in the
//     recovery phase; its kill share (a Level, Set to 0 or 1) decides
//     kills or power loss. Without the fault none happens.
//   - [panic-fail-stop] With OnPanic, a panic it accepts kills only its
//     host's process (its other goroutines stop; its disk keeps the
//     page cache) and the host restarts; a panic it rejects, any panic
//     without OnPanic, and any panic on a NeverCrash host fails the run.
//   - [plants-caught-by-their-checks] Plants passes only if the sweep
//     with no plant passes, and each plant's sweep fails with every
//     failing seed failing one of the plant's named Always or Final
//     checks (WorkloadFinishes naming the runner's liveness check:
//     workload stuck or too slow, or a deadlock); it reports a plant
//     whose switch is never reached, and one naming a check the setup
//     doesn't register. A seed in the plant's KnownBase that fails by
//     another check is reported, not a problem, and doesn't count as a
//     catch; one that passes, or that the plant's checks catch, is
//     reported as stale.
//   - [faults-line-says-test-power-off] A failure's report (and -dst.v's
//     line for a replayed seed) adds to its faults line "the test itself
//     powered off HOST (its disk kept only what was durable)" for each
//     host the test's own code powered off (a Final, a check, the
//     workload); a power-off by a fault isn't listed there.
//   - [fail-check-named] Harness.FailCheck(name, err), called from any
//     goroutine of the run (a host's boot code included), fails the run
//     with an *InvariantError named name, and name is registered: a
//     plant whose Checks name it is caught by it, and one naming another
//     check is not.
//   - [leak-no-schedule-change] Tracking itself doesn't schedule: the
//     World's tracking wrappers forward verbatim and never wait or
//     yield, so with UseAfterClose alone on, and with Leaks and
//     LeaksAtExit on for a program whose behaviour doesn't depend on
//     the garbage collector, the same seed gives the same fingerprint,
//     steps and simulated time as with them off. The one exception is
//     Leaks and LeaksAtExit's judging: its two collections at each
//     incarnation end that has handles open empty the process-wide
//     sync.Pools, so a program whose path depends on a pool's contents
//     (a library's pooled buffers, weak pointers, finalizers, cleanups)
//     can take another path with them on. -dst.freshpools
//     ([pools-emptied-between-seeds]) is the tool for pool-sensitive
//     programs: it starts every seed with empty pools, so a seed with
//     Leaks on is repeatable.
//   - [leaks-unreachable-while-open] With Options.Leaks (or -dst.leaks),
//     a seed in which a process dropped a handle (file, file lock,
//     connection, listener, packet connection) while it was still open
//     -- nothing reaches it, so nobody can close it -- fails at its end
//     with a *LeakError, kind "leak", naming the handle's kind, the name
//     the program gave, its host, incarnation and open function; a
//     handle still reachable (a variable, a goroutine's frame) is not
//     one, and the safe twin that closes it passes, on the built-in
//     devices and on user-written ones alike; so is one only a pending
//     timer callback reaches (an idle reaper). The end is judged with
//     two garbage collections before the run is released (Release
//     drops pending timers), and each
//     incarnation's end is judged the same way before its handles are
//     dropped or snapshotted ([leak-judged-at-end]): a leak before a
//     restart, an Exit or a crash is a leak.
//   - [leaks-crash-quiet] Handles a crash, kill or power loss dropped
//     are never leaks.
//   - [leaks-at-exit-reports] With Options.LeaksAtExit (or
//     -dst.leaksatexit), which implies Leaks, a handle still open when
//     its process exited cleanly (w.Exit(0), a termination that
//     drained), reachable or not and behind an unrun defer too, fails
//     the seed; w.Exit with another code and kills are not clean, and
//     Leaks alone doesn't report them.
//   - [findings-join-in-order] A seed both lock-order detection and leak
//     detection fail shows both in one error: the seed's own failure first
//     when it had one (its Kind and Signature are the seed's own), then
//     the lock-order findings, then the leaks; errors.As finds every
//     part, and Kind, Signature and text are the same in this process,
//     over a record's encoding and over a worker's pipe.
//   - [leaks-deterministic] The same seed gives the same leak report,
//     the same text and the same Signature, in this process and in a
//     worker's: findings are sorted by open site, name, kind, host and
//     incarnation and equal ones merged with a count; kind "leak"
//     crosses the worker pipe.
//   - [leaks-joins-seed-failure] A seed that fails on its own and also
//     leaks keeps its own failure first: the Kind, the Signature and
//     errors.As are the seed's own, the findings ride in the message;
//     the replay line carries the detection flags the run had by flag.
//   - [leaks-report-caps] A seed whose handle registry hit its cap
//     records it, and the sweep's summary line says so; the cap alone
//     fails no seed.
//   - [uac-shutdown-quiet] With Options.UseAfterClose (or
//     -dst.useafterclose) the shutdown idioms are never recorded: an
//     operation already blocked in a handle when it was closed (a
//     listener closed to stop its Accept, a reader loop ended by its
//     conn's Close) is not a use after close.
//   - [uac-reports-not-fails] Use-after-close is reporting only: a seed
//     with recorded events keeps its fingerprint, steps, Kind and
//     Signature, the record (counts per kind, the groups with the
//     closing and using sites) crosses the worker pipe, and shows in the
//     sweep's lines and -dst.json.
//   - [race-switch] Race detection is opt-in: in a -race build, the
//     seeds of a sweep with Options.Race (or any sweep with -dst.race),
//     and a replay of one (-dst.seed, -dst.path), run in worker processes
//     with it on, and every other run with it off. Seeds a sweep runs in
//     the test's process run with it off, and the test logs a line
//     saying so; in a build without -race it is off, and the test logs a
//     line saying so.
//   - [race-verdict] With race detection on, each worker's race detector
//     writes its own log, and after each seed the worker classifies what
//     the seed's race pass added (internal/racereport's rules): a race
//     the filter keeps (two of the program's goroutines; the program
//     against a device's code) fails the seed with a RaceError naming
//     both sides (a device side by its own frame, at the program's call)
//     with their stacks, and ending with the verdict line (the pass's
//     reports, those kept, those dropped by class, stacks the detector
//     lost with how to keep them); its safe twin passes; a seed whose
//     reports the filter all drops (device code on both sides, test-file
//     pairs) passes, its numbers counting them. The sweep's race-detection
//     line sums them, and a failing seed's replay line asks for a -race
//     build and -dst.race.
//   - [race-two-pass] With race detection on, each seed runs twice in its
//     worker: a race pass with no callbacks between steps (Always, State,
//     Progress, the heap check), whose races the verdict judges, then an
//     invariant pass as without race detection, whose own failures,
//     checks and exploration signals are the seed's and whose race
//     reports are skipped. A check reading a word the program races on
//     doesn't hide the race. A seed that fails both ways reports its own
//     failure first, deciding the Kind and the Signature, with the races
//     joined after it, across the worker pipe too; a seed whose two passes
//     differ (the race pass alone failing) says so. A determinism rerun
//     isn't nondeterministic for its race findings alone (the race
//     detector's verdict on a race depends on what its process ran
//     before).
//   - [race-history-zero] With race detection on, a worker runs with
//     GORACE's history_size=0 ahead of the user's own GORACE (which may
//     raise it) and its race log in the worker's own TMPDIR.
//   - [race-bundle-failure] A failing seed's bundle records the failure
//     race detection alone gave it (kind "race", its report): the
//     bundle's recording rerun judges no races, so it carries the sweep's.
//   - [race-mark-bookkeeping] The harness's marker bookkeeping
//     (Harness.Mark and Count, the scheduler's marks) touched by a device
//     marking a behaviour and by the program's code marking one, with
//     nothing ordering them, is the kit's race, not the program's: a
//     kit frame stays in each side's stack on every supported toolchain
//     (Go 1.27 included), so the filter drops it.
//   - [race-log-offset] A race-detection worker's log reader keeps its
//     offset across the truncation of what it read: a read that finds
//     nothing new doesn't send the next one back to the file's start.
//   - [race-gorace-pinned] A race-detection worker sets, over the
//     user's GORACE, halt_on_error=0 (no report ends it),
//     suppress_equal_addresses=0 (a reused address doesn't hide a later
//     seed's race) and suppress_equal_stacks=1 (a pair of stacks once per
//     process: see [race-retire-kept]), drops
//     strip_path_prefix (the filter reads full paths) and sets log_path
//     last; the user's other keys (history_size among them) are kept.
//   - [race-retire-kept] A race-detection worker retires (is replaced)
//     after any seed whose race pass, or any run it skipped, has a race
//     the filter keeps: the race runtime reports a pair of access stacks
//     once per process, so the next seed's same race would otherwise
//     pass. A dropped pair needs no retirement: the same stacks get the
//     same verdict. Every seed of a racy program fails, in one worker.
//   - [race-testing-field] Race detection's verdict reaches into the
//     testing package (testing.common's unexported lastRaceErrors and
//     parent, so testing doesn't fail a worker's T for the reports the
//     filter drops). This Go's testing package has them; one without them
//     fails a sweep asking for race detection once, before any seed or
//     worker starts, with "race detection (-dst.race) isn't supported
//     with this Go version's testing package" and the reason, never a
//     panic.
//   - [lockdep-reports-inversions] With Options.Lockdep (or -dst.lockdep),
//     a seed whose goroutines took two locks in opposite orders (or a
//     cycle of three or more) fails at the seed's end with a
//     *LockOrderError, kind "lockorder", naming each order's first site;
//     a cycle is reported once, never twice -- the same cycle (the same
//     sites, in the same order) in another process or after a restart is
//     the same finding, while the same sites through other locks of one
//     process are other cycles -- though a search returns one
//     cycle at a time and does not enumerate every cycle through the
//     edge that completed it (an excuse is judged over the whole region the
//     new order closes cycles in, see [lockdep-excuse-every-site]); a
//     consistent order passes. The
//     report is conservative: locks serialising each other (a gate taken
//     around both orders) are reported too, unless an excuse
//     (Options.LockdepExcuse) covers the whole cycle.
//   - [lockdep-fake-like-program] A fake's dst.Mutex taken inside a
//     dst.Call operation running in the caller's goroutine (no service host)
//     is seen like a program's lock: an inversion between it and a program
//     lock is reported with a cycle of the program-only twin's shape; the
//     same locks in one order are quiet.
//   - [lockdep-service-host-separate] With a service host, a fake's locks
//     are the service's process's: an inversion between one of them and a
//     program lock is not reported, as the two are different processes.
//   - [lockdep-excuse-passes] An excuse entry (Options.LockdepExcuse:
//     the cycle's functions joined by " <-> ") quiets a cycle it fully
//     covers: the seed passes, and the sweep's summary counts the excused
//     cycles. Without the entry the same cycle fails the seed.
//   - [lockdep-excuse-every-site] An excuse covers a cycle only when
//     both functions of every recorded pair of every one of the cycle's
//     orders match one of the entry's names (exactly, or as a suffix at
//     a package boundary) and every name matches a function: each order
//     records the pair -- where the held lock was taken, where the new
//     one was -- so a cycle whose order is also taken from a function
//     the entry doesn't name, or under a first lock a different function
//     took, is reported as usual, and an edge that saw more pairs than
//     its bound is never excusable. An excuse never hides a different
//     path that takes the same order, nor another cycle the same orders
//     close: an entry covering the cycle a search found excuses it only
//     if it also covers every order between the locks the new order can
//     close a cycle through (the locks reachable from the new lock that
//     reach the held one); otherwise the cycle is reported, a cycle
//     through an order the entry doesn't name when one is found.
//   - [lockdep-excuse-stale] An excuse entry that excused nothing across
//     the whole sweep is reported once in the sweep's output (a note, as
//     a plant's KnownBase reports its stale entries), not a failure.
//   - [lockdep-cycle-canonical] A cycle's finding text starts at a
//     seed-independent edge (the one whose site reads smallest), not at
//     the lowest lock number (first-seen order in the run): two seeds
//     that meet the same cycle's locks in a different order report the
//     same Signature.
//   - [lockdep-excuse-malformed] A malformed excuse entry (fewer than two
//     names, or an empty one), and a negative LockdepMaxOrders, fail the
//     sweep once, before any seed or worker process starts, with the
//     entry or the knob named (not every seed ended by a worker's
//     panic).
//   - [lockdep-reads-are-locks] Read locks take part: two goroutines
//     reading two RWMutexes in opposite orders are reported (a writer
//     queueing between the two reads would deadlock).
//   - [lockdep-recursive-read] A goroutine read-locking an RWMutex it
//     already read-locks is reported -- once per lock per incarnation,
//     not for a second instance, a re-lock after an unlock, or a
//     successful TryRLock (which could not have blocked).
//   - [lockdep-tryleaves-no-edge] A successful TryLock adds no order
//     into the lock it took (an order closed only through a try isn't a
//     deadlock), but the try-held lock's outgoing orders are real and
//     still reported.
//   - [lockdep-joins-seed-failure] A seed that failed by another check
//     fails by that check (its kind, first): the lock-order findings
//     travel with it -- errors.As finds the *LockOrderError in-process
//     and after a record's round trip, a worker's Result crossing it --
//     the message says both with the seed's own failure first, and a
//     joined failure's Signature stays the seed's own failure's (a
//     finding must not hijack it); only a seed whose own failure was the
//     inversions is "lockorder", and it stays so through the round trip.
//   - [lockdep-kills-drop-state] A killed or crashed process's held
//     locks leave the detector's bookkeeping (its graph and held sets
//     go, another process's stay), so a fresh incarnation's orders are
//     judged on their own and no dead goroutine's waits are invented.
//     The graph's edge count goes with it: the run's order count and the
//     graph's edge cap count the live bookkeeping.
//   - [lockdep-holder-ends] A goroutine that ends while holding locks
//     leaves no held entries or owner-index entries behind.
//   - [lockdep-unlock-by-other] An unlock by another goroutine than the
//     holder (Go allows it) clears the lock from the holder's bookkeeping:
//     the holder's next acquisition adds no order from it. When several
//     distinct goroutines hold the lock and the releasing goroutine holds
//     none of it (a read handoff a third goroutine released), whose hold
//     the release freed can't be told, and the lock leaves every holder's
//     bookkeeping: the wrong holder's held set would invent orders the
//     run never proved, while a missing one only misses edges.
//   - [lockdep-callback-releases] A lock a callback between steps takes
//     and releases was never taken to the detector, and its release must
//     not be reported either: reported, it would clear a goroutine's hold
//     of the same lock and hide the goroutines' orders -- a check that
//     read-locks and unlocks would hide real cycles. A callback
//     releasing what a goroutine took is still reported
//     ([lockdep-unlock-by-other]).
//   - [lockdep-shared-reads] An RWMutex read-locked by several goroutines
//     at once tracks each holder's hold separately: one reader's RUnlock
//     removes its own hold only, so that reader's later acquisitions add
//     no order from the lock it no longer holds (no false cycle), and the
//     other reader's orders under the shared read lock are all recorded
//     (no missed cycle).
//   - [lockdep-per-process-graphs] Orders are recorded per process
//     incarnation: a lock shared across processes keeps each process's
//     orders in its own graph, and two processes' orders never mix into
//     a false cycle.
//   - [lockdep-report-caps] The report caps at 100 findings (counting the
//     rest, "and N more") and the graph at a bounded number of recorded
//     orders -- the run's live ones: a crashed incarnation's edges go
//     with its graph, freeing their places, and the graph itself is
//     freed (its held cycles settle at the crash; nothing kept for the
//     run's rest refers to it). A seed that reaches the order
//     cap says so -- in its report when it had findings, in its record's
//     Stats when it didn't -- and the sweep says it once (a note beside
//     the other warnings) however its seeds fared; the order cap alone
//     never fails a seed. A run's lockdep summary line names the max
//     locks, max orders in a seed and findings of its sweep.
//   - [lockdep-searches-new-edges] The graph is searched for a cycle
//     when an acquisition adds a new edge, and not when it adds none:
//     a repeat acquisition of a known order (a per-key lock taken under
//     its table lock a thousand times) walks nothing, however large the
//     graph has grown, and the findings are the ones the new edges
//     complete.
//   - [lockdep-repeat-capture-free] A repeat of a known order costs no
//     stack capture and records no site pair unless the run has excuses
//     (the only reader of them): detection's cost without excuses stays
//     near detection off. With excuses a repeat joins the edge's pairs,
//     naming each distinct stack once.
//   - [lockdep-stable-text] A finding's text carries no addresses or
//     argument values (the frames come from PCs: function and file:line
//     only), so the same seed's finding is byte-identical across
//     processes.
//   - [lockdep-no-lock-retention] Detection holds no lock objects: a
//     lock's number in the run is its identity, so locks a run is done
//     with are freeable while the run and the sweep go on, and a run's
//     memory grows with its distinct orders, not with the locks it took.
//     A finished run's detection goes with it: Release drops the
//     scheduler's observer, so no lock the run touched keeps the run's
//     detector reachable.
//   - [lockdep-no-schedule-change] Detection doesn't schedule: the same
//     seed gives the same fingerprint, steps and simulated time with it
//     on and off, and an excuse (Options.LockdepExcuse) changes no
//     fingerprint either.
//
// Depends on: dst, dstbugs, internal/simworld
package dsttest

import (
	"flag"
)

var (
	flagSeed          = flag.Uint64("dst.seed", 0, "run only this seed")
	flagPath          = flag.String("dst.path", "", `run only this path (a seed with forks, as failures print it: 17/"marker"#2:99)`)
	flagSeeds         = flag.Int("dst.seeds", 0, "number of seeds for Run, the test's sweep (overrides its Options.Seeds; Sweep and Plants keep theirs)")
	flagFirst         = flag.String("dst.first", "", `first seed of Run's sweep: a number, or "random" for a fresh one (printed)`)
	flagVerbose       = flag.Bool("dst.v", false, "print the event log (with -dst.seed or -dst.path)")
	flagParallel      = flag.Int("dst.parallel", 0, "worker processes running seeds at once (default GOMAXPROCS, fewer where a quarter of memory holds fewer 512 MiB workers)")
	flagStrict        = flag.Bool("dst.strict", false, "fail a run whose goroutine blocks outside the World for StallWarn (Options.StrictEscapes)")
	flagLeaks         = flag.Bool("dst.leaks", false, "fail a seed for handles a process opened and dropped while still open, unreachable so nobody can close them (experimental; Options.Leaks)")
	flagLeaksAtExit   = flag.Bool("dst.leaksatexit", false, "also fail a seed for handles still open when a process exited cleanly (w.Exit(0), a drained termination); implies -dst.leaks (Options.LeaksAtExit)")
	flagUseAfterClose = flag.Bool("dst.useafterclose", false, "report use after close, never failing a seed (experimental; Options.UseAfterClose): a call that starts on a handle another goroutine already closed, a double Close, and same-goroutine uses counted apart; counts and sites in the sweep summary and -dst.json")
	flagLockdep       = flag.Bool("dst.lockdep", false, "turn lock-order-inversion detection on for the sweep (experimental; Options.Lockdep): a seed that took two locks in opposite orders fails at its end with a LockOrderError")
	flagLockdepMax    = flag.Int("dst.lockdepmax", 0, "the per-run cap on recorded lock orders for the sweep (experimental; Options.LockdepMaxOrders): 0 is the default (32768); raise it when a sweep's note says a seed reached the cap")
	flagRace          = flag.Bool("dst.race", false, "turn race detection on for the sweep (experimental; Options.Race): under go test -race, the program's data races in a simulated run are reported, the simulation's own aren't; without -race it is off, and the test says so")
	flagKeep          = flag.Bool("dst.keepgoing", false, "Run sweeps every seed, not stopping at the first failures (Options.KeepGoing)")
	flagJSON          = flag.String("dst.json", "", `write one JSON line per seed run and a summary line per Run call (dsttest.SeedRecord) to this file, appending, or "-" for stdout`)
	flagBundle        = flag.String("dst.bundle", "", `where a failing seed's bundle goes (default: the temp dir's dst-bundles/); "off" writes none`)
	flagBreakAt       = flag.String("dst.breakat", "", "with -dst.seed or -dst.path: stop at the start of this step, or this moment (with -dst.momentsfrom), in a debugger (runtime.Breakpoint; the watchdog is off)")
	flagInProcess     = flag.Bool("dst.inprocess", false, "debugging only: run a sweep's seeds in this process (a debugger on a sweep); not for correctness: no isolation, no recycling, no rerun in another process")
	flagFreshPools    = flag.Bool("dst.freshpools", false, "empty the process-wide pools (sync.Pools in libraries) before every seed in a worker: two GCs per seed, so a seed's schedule doesn't depend on the seeds its worker ran before (for libraries whose pooled buffers decide how writes are chunked)")
	flagBudget        = flag.String("dst.budget", "", `when a worker process is replaced: "runs:N,parked:N,heap:N" (k, m, g: KiB, MiB, GiB); default runs:1000,parked:4000, heap a quarter of memory over the workers, 128m to 1g`)
)
