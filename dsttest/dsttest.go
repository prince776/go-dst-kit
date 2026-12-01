// Package dsttest runs deterministic simulation tests: it sweeps seeds,
// and for each one builds a simulated World of machines, injects faults,
// checks invariants, and reports failures with a command that replays
// them exactly.
//
//	func TestStore(t *testing.T) {
//		dsttest.Run(t, dsttest.Options{Seeds: 500, Faults: dsttest.AllFaults}, func(h *dsttest.Harness) {
//			for _, name := range []string{"db1", "db2", "db3"} {
//				h.Machine(name, func(w *dst.World) { store.Serve(w, name) })
//			}
//			h.Go(func(w *dst.World) { workload(w, h) })     // clients, on a machine that never fails
//			h.Always("one leader", checkLeaders)            // after every step
//			h.Final("converged", checkConverged)            // after recovery
//		})
//	}
//
// The setup function runs once per seed, possibly in parallel with other
// seeds: keep every piece of state the run uses inside it.
//
// Each seed runs in phases. The setup function runs at the start of the
// fault phase (Phase reports Faulty), before any fault: a workload it
// starts never finds another phase first. During the fault phase the
// runner injects the faults Options.Faults enables (package faults' and
// the test's own, package fault): it powers machines off and on, pauses
// them, cuts links, and its disks and network inject their own, at rates
// chosen per seed (swarm testing: each fault is off in some seeds).
// During the recovery phase every machine is back and
// the network is whole: a correct system must recover. Then the Final
// checks run. A failing seed prints:
//
//	go test -run '^TestStore$' -v example.com/store -dst.seed=2891 -dst.v
//
// (with -tags when the test binary was built with them), which reruns
// exactly that seed with an event log.
//
// Flags: -dst.seed=N (one seed), -dst.seeds=N, -dst.first=N|random (where
// the sweep starts; nightly runs use random), -dst.v (event log),
// -dst.parallel=N.
//
// Verified:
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
//     device.Disk's methods and an Unwrap keeps what the disk can do: the
//     dst helpers (LockFile) and the faults that need a capability
//     (disk.full, disk.stall, disk.corrupt) find it through Unwrap.
//   - [call-crosses-to-services] A dst.Call to a service host
//     (Harness.Service) crosses the network to it and back: refused when
//     its request arrives while the host is off or its process dead (op
//     not run); its
//     request held by a cut from the caller's host (op not yet run), its
//     reply by a cut back (op ran), and both by a paused service, until
//     the path clears or ctx ends; another host's calls cross on their
//     own paths. Host and process faults don't choose service hosts;
//     service.outage does.
//   - [killed-defers-dont-write] A process killed (or its host powered
//     off) runs none of its deferred functions mid-run: a deferred write
//     and sync is never on disk for its restart, or for a Final check.
//     (They run at the end-of-run Shutdown, after the Final checks.)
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
//   - [boot-faults-first] An AtBoot fault injects as a machine restarts in
//     the fault phase, before the machine's own code runs, and its chooser
//     sees that machine alone (its host, process and devices).
//   - [crash-mix] host.crash is the old swarm's Crash with Kill: off in a
//     third of runs; of the rest, a quarter kill at every turn, a quarter
//     never, and the rest kill in a uniform share of turns, all on one
//     schedule; host.mass-restart's events are kills in a share drawn the
//     same way.
//   - [gray-mild] In a third of runs, of the gray kinds on in the run
//     (link.slow, link.lossy, link.heal-reset, host.slow, disk.slow,
//     link.udp-block), only one or two stay on, and the rest are off
//     (faults.GrayMild); disk.stall is drawn on its own, and every other
//     fault's draws are what the seed draws without it.
//   - [failures-replay] A failing seed fails again, identically, when
//     replayed.
//   - [nondeterminism-reported] Code whose behaviour isn't decided by the
//     seed is reported as nondeterministic, with the step where runs
//     diverge: to the nearest checkpoint, and, when reruns that record
//     every step differ (Divergence.At), to the first step at which the
//     decisions, the code that ran, the random draws or the time differ
//     (saying which), with each run's goroutine there and the code that
//     ran just before it (the goroutine, the site it resumed at and the
//     site it handed off at).
//   - [always-checked] An Always invariant that breaks at any step fails
//     the seed at that step.
//   - [recovery-phase] After the fault phase, every process of every
//     host that isn't lost (sidecars included) is running, none paused,
//     and the network is whole until the run ends.
//   - [workload-never-sees-setup] A goroutine setup starts (h.Go, a
//     machine), whenever it first runs, reads Faulty until the fault phase
//     ends: a loop `for h.Phase() == dsttest.Faulty` always does the
//     work.
//   - [io-power-loss-restarts] A machine that loses power inside an I/O
//     call (sim.Env.CrashSelf: disk.power-loss-in-io, or a test's own
//     device) during the fault phase is restarted after a downtime
//     exponential around the run's Settings.SelfCrashRestart (from a
//     stream of its own), unless it is already back up, as a supervisor would; it
//     doesn't stay down for the rest of the phase.
//   - [expected-coverage] A sweep fails if an Expect-ed behaviour never
//     happened in any seed.
//   - [finds-planted-bugs] Known-bad systems (a WAL without fsync, a pool
//     that deadlocks) fail within the default number of seeds.
//   - [workload-finishes] Workload goroutines still running when recovery
//     ends fail the seed. That covers h.Go goroutines and those they
//     started; the report names what each waits for, and Final checks run
//     only after the workload is done. A goroutine its machine's crash or
//     kill ended is done (a workload goroutine may start goroutines on a
//     machine it then crashes).
//   - [slow-is-not-stuck] Unfinished workload is reported as slow if it
//     finishes during one more fault-free recovery phase, else stuck.
//   - [never-crash] The runner never crashes a NeverCrash machine: no
//     fault powers it off, kills or loses it, and a device's CrashSelf on
//     it is refused (whatever its per-call fault declares), as is any
//     CrashSelf once the fault phase is over.
//   - [fresh-seeds] -dst.first=random starts each sweep from a new seed,
//     and -dst.first=N from N.
//   - [skew-explores] Machine clocks stay within the Clock bounds; fast,
//     slow and at-bound clocks all occur.
//   - [points-only-in-fault-phase] Fault points fail and Buggify points
//     fire only during the fault phase, and never with fault.Points and
//     service.outage off.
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
//     at its run's rate, and never on a NeverCrash machine's devices for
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
//   - [replay-command] A failing seed's replay line, and a failing corpus
//     entry's, is a command that replays it: the test binary's build tags,
//     -run for the top-level test, -v, the package, the seed or path, and
//     -dst.v.
//   - [plants-explore] With Options.Explore (or -dst.explore), Plants
//     explores each sweep, as Run does, so a plant only guided
//     exploration reaches is caught.
//   - [run-prints-progress] Run's summary says how many distinct states
//     the sweep reached (Harness.State) and each progress quantity's
//     highest value (Harness.Progress), when the setup registers them.
//   - [via-readable] A forked run's Result.Via names the feature it was
//     forked for in words, never with a NUL: "o:A then B", "g:NAME at
//     level N" (and "m:", "p:", "s:" as before); FirstProgress is keyed
//     by ProgressLevel, whose String reads the same way.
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
//     the start function makes (dstlint's [flags-mutable-global] reports
//     the package-level kind).
//   - [freeze-holds] A host freeze holds the host's processes as it found
//     them: its thaw resumes only those it paused (one a process.pause
//     holds stays paused until that ends), a process's own pause, kill or
//     termination is refused while the host is frozen, and a process
//     restarted then starts frozen.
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
//     is on the timeline, on that device: each disk stall (a Stalled
//     entry exactly in the runs disk.stall fired, inside the fault phase,
//     named disk.stall with its event's number), a full disk, a slow or
//     lossy link.
//   - [fork-strike-prefix] A fork that strikes replays its parent's run up
//     to the fork exactly, as any fork does: the nemesis learns of the
//     fork when it is applied (it is woken), and doesn't poll for it.
//   - [drop-keeps-draws] The nemesis numbers its fault events (each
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
//     root that find nothing new are capped (ExploreRootBudget), and a
//     feature's carriers come from distinct roots.
//   - [gray-explores] With the gray faults (faults.Gray), across seeds:
//     slow links, lossy links losing segments, connections reset at a
//     heal, slow hosts stalling, and slow disks all occur; none of the
//     stalls, losses or resets happen after the fault phase.
//   - [timeline-is-faithful] The timeline's Down, Paused and Cut entries
//     are exactly the crashes and kills to their restarts, the pauses to
//     their resumes (or the crash that ended them), and the blocks to
//     their heal, at the true times they happened, whoever caused them,
//     for every process (a sidecar's on its own target, "b/side"); no
//     process runs inside one of its Down or Paused entries; each
//     entry a fault began names it and its event (Result.FaultLog's N),
//     and one the test began names none.
//   - [rate-is-the-runs] Harness.Rate is the rate a device's Happens
//     fires at in the run (a per-call fault's, set by the Mix or drawn),
//     and a property's share; 0 for a fault off this run or scheduled.
//   - [fault-settings-are-the-runs] Harness.FaultSettings is what the
//     fault runs with: a built-in's Every and Lasting are the means its
//     injections' gaps and lengths average (host.slow's stalls and gaps
//     included), a per-call fault's Rate its chance; zero when it's off.
//   - [quiet-is-complement] Harness.Quiet (Timeline.Quiet) is exactly
//     the stretches no entry touching the hosts covers: on one of them or
//     their disks, or on a link between two of them; an instant splits a
//     window.
//   - [limits-hold] With fault.MaxDown(n), no fault ever has more than n
//     machines down at once (crashed, killed, lost or frozen; the test's
//     own actions aren't limited, but count), a power loss inside an I/O
//     call included. Only a host's main process counts, so an action on
//     another process is never refused by MaxDown, and service hosts are
//     neither counted nor limited (an outage isn't a machine down). With
//     MaxCut(n), no fault leaves more than n links
//     cut at once (one way each). A refused injection is logged as
//     skipped, with the limit, and isn't a fault event of the FaultLog.
//   - [cap-holds] With fault.Cap(name, max), every size the named fault
//     draws (a property's included: a slow link's added latency) is at
//     most max.
//   - [corrupt-reported] With disk.corrupt, files are silently corrupted
//     on crashable machines, running or down (data at rest), during the
//     fault phase only, and
//     Harness.OnCorrupt is told of each, the file reading otherwise than
//     written; without it nothing is corrupted.
//   - [gray-udp] With the gray faults, across seeds, lossy links lose
//     datagrams and some links drop all UDP while TCP flows; neither
//     happens after the fault phase, nor without them.
//   - [losses-are-final] A lost machine never boots again, even when a
//     restart was already scheduled; the runner loses only machines the
//     test's OnLoss accepts at that moment, and reports each loss once.
//     A fault that asks whether a machine may be lost (host.lose), with
//     no OnLoss, fails the seed.
//   - [boots-are-no-ones-work] A machine restarted from a workload
//     goroutine doesn't count as that goroutine's work.
//   - [kill-keeps-writes] process.kill kills a process and never powers
//     its host off: Machine.Killed says so at the next boot, and the
//     process finds everything it wrote (synced or not), where a power
//     loss may lose what wasn't synced.
//   - [goroutines-are-the-live-ones] A machine's Goroutines are exactly
//     its current incarnation's goroutines that haven't returned: a
//     returned one isn't listed, a parked one is, a crashed incarnation's
//     aren't after a restart, and another machine's never are.
//   - [worlds-not-finds-strays] WorldsNot reports every *dst.World in
//     v's graph that isn't w, with its path, wherever it sits: behind a
//     pointer, an interface, an unexported field, in an array, a slice,
//     a map's key or value; it reports none that is w, none inside
//     the World's own types (package dst's), and it ends on cycles.
//   - [mass-restart] With host.mass-restart, across seeds: an event takes
//     at least half the crashable machines (not NeverCrash, not lost)
//     down within its spread (at most 10s), and every one comes back,
//     every process of it in a kill event; it
//     takes no NeverCrash machine, and no machine goes down in the
//     recovery phase; its kill share (a Level, Set to 0 or 1) decides
//     kills or power loss. Without the fault none happens.
//   - [panic-fail-stop] With OnPanic, a panic it accepts kills only its
//     machine's process (its other goroutines stop; its disk keeps the
//     page cache) and the machine restarts; a panic it rejects, any panic
//     without OnPanic, and any panic on a NeverCrash machine fails the run.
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
//
// Depends on: dst, dstbugs, internal/simworld
package dsttest

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"maps"
	"math/bits"
	"math/rand/v2"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/faults"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/faultrun"
	"github.com/prince776/go-dst-kit/internal/points"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/sim"
)

var (
	flagSeed     = flag.Uint64("dst.seed", 0, "run only this seed")
	flagPath     = flag.String("dst.path", "", `run only this path (a seed with forks, as failures print it: 17/"marker"#2:99)`)
	flagSeeds    = flag.Int("dst.seeds", 0, "number of seeds to sweep (overrides Options.Seeds)")
	flagFirst    = flag.String("dst.first", "", `first seed of the sweep: a number, or "random" for a fresh one (printed)`)
	flagVerbose  = flag.Bool("dst.v", false, "print the event log (with -dst.seed)")
	flagParallel = flag.Int("dst.parallel", 0, "seeds run at once (default GOMAXPROCS)")
	flagStrict   = flag.Bool("dst.strict", false, "fail a run whose goroutine blocks outside the World for StallWarn (Options.StrictEscapes)")
	flagKeep     = flag.Bool("dst.keepgoing", false, "sweep every seed, not stopping at the first failures (Options.KeepGoing)")
	flagJSON     = flag.String("dst.json", "", "append one JSON line per seed run to this file (for tools such as dstbench)")
	flagXProcess = flag.Bool("dst.xprocess", true, "rerun a seed in a new process of the test binary and check it replays the same")
)

// childEnv marks a test binary run by the cross-process replay check.
const childEnv = "DSTTEST_REPLAY_CHILD"

// Corruption is a silent corruption the runner made (disk.corrupt): the
// file, as its machine names it; the kind ("bit flip" or "misdirected
// write"); the offset changed and the bytes changed; for a misdirected
// write, From, the offset of the page whose content now sits at Off.
type Corruption struct {
	File      string
	Kind      string
	Off, From int64
	Size      int
}

// Point sets a fault point's behaviour for every seed, replacing the
// per-seed draw (see Options.Points). The zero Point never fires.
type Point struct {
	Fail      float64       // chance a call fails without the operation happening
	FailAfter float64       // chance a call fails after the operation happened
	Slow      float64       // chance a call is slowed
	Latency   time.Duration // mean added latency of a slowed call
	Fire      float64       // for Buggify points: chance a call returns true
}

// Options configure a sweep.
type Options struct {
	// Seeds is the number of seeds to run (default 100; 10 with -short).
	Seeds int
	// FirstSeed is the first seed (default 1).
	FirstSeed uint64
	// Faults are the faults the runner injects (default none): built-in
	// ones (package faults) a Mix enables by name, and the test's own
	// (Mix.With). Each fault is off in some seeds, its settings drawn per
	// seed from its declared ranges (swarm testing). AllFaults is a Mix to
	// start from.
	Faults fault.Mix
	// FaultPhase is how long faults are injected, in simulated time
	// (default 10s). RecoveryPhase follows, with no faults (default 10s).
	FaultPhase, RecoveryPhase time.Duration
	// MaxSteps bounds each run (default 10 million).
	MaxSteps uint64
	// StallWarn is how long (wall time) a goroutine may run without a
	// World operation before the run looks at it: blocked outside the
	// World (time.Sleep, a real timer or channel, a raw lock, I/O) is a
	// warning, an escape the seed doesn't control; BusyAfter, still
	// computing, a "busy" warning (a slow step, no escape). Defaults 250ms
	// and 2s; raise them on a slow machine; negative turns the watch off.
	// A shorter real wait slips under StallWarn: dstlint flags those.
	StallWarn, BusyAfter time.Duration
	// StrictEscapes fails a run at a blocked warning (-dst.strict). Never
	// at a busy one, which depends on the machine's speed.
	StrictEscapes bool
	// DeterminismChecks is how many seeds (the first ones) are run twice to
	// check that the system is deterministic; failing seeds always are.
	// Default 5; -1 checks none.
	DeterminismChecks int
	// Parallel is how many seeds run at once (default GOMAXPROCS).
	Parallel int
	// KeepGoing reports every failing seed instead of stopping after the
	// first few.
	KeepGoing bool
	// Clock bounds the machines' clocks (see ClockOptions).
	Clock ClockOptions
	// Points overrides fault points by name prefix, the longest matching
	// prefix winning: {"objstore.": {}} silences the objstore points,
	// {"objstore.put": {FailAfter: 0.1}} makes 10% of puts lose their
	// reply. Points no prefix matches keep their per-seed draw: quiet in a
	// third of seeds, else failing 0.1% to 20% of calls (a random share of
	// those after acting), sometimes slowed by 1ms to 1s.
	Points map[string]Point
	// Features pins workload features (Harness.Feature) on or off for
	// every seed; the others are drawn per seed. The key "*" pins every
	// feature not named: a sweep of the fixed, original workload.
	Features map[string]bool
	// Explore, if positive, makes Run explore with this many guided runs
	// instead of sweeping Seeds (see Explore; -dst.explore).
	Explore int
	// ExploreFresh is the share of guided runs that are fresh seeds
	// (default 0.5); ExploreBudget caps the runs forked from one feature
	// (default max(8, Explore/10)); ExploreRootBudget caps the forks of
	// one root seed that find nothing new (default 8); ExploreBatch is the
	// generation size
	// (default 32; fixed, so an exploration replays on any machine).
	ExploreFresh      float64
	ExploreBudget     int
	ExploreRootBudget int
	// ExploreStrike is the share of forks that strike (Fork.Strike: a
	// fault injected just after the fork); default 0.5, negative for none.
	ExploreStrike float64
	ExploreBatch  int
	// ExploreBy is what guided runs steer by, a comma-separated set of
	// "markers" (Sometimes), "order" (pairs of markers in the order runs
	// first reached them), "pairs" (interleaving pairs: see
	// Result.FirstPairs), "states" (abstract states: Harness.State) and
	// "progress" (high-water marks: Harness.Progress). Default all five
	// (-dst.explore.by).
	ExploreBy string
	// recordPairs makes runs record interleaving pairs (set by Explore).
	recordPairs bool
	// recordSteps makes runs record every step (Result.stepLog), to locate
	// a divergence (pinpoint).
	recordSteps bool
	// Corpus is the directory of saved failing paths, replayed by Run
	// before it sweeps (default testdata/dst, one directory per test).
	Corpus string
	// Start pins what clocks read at the start of every run (default:
	// drawn per seed, see Settings.Start).
	Start time.Time
	// Network makes the run's network (default DefaultNetwork): a test's
	// own device, or a wrapper of ours (package device).
	Network func(env sim.Env) device.Network
}

// ClockOptions bound the machines' clocks. Each machine's clock starts
// within MaxOffset of true time and runs at a rate within MaxDrift of 1,
// drawn per machine and seed (a quarter of the draws sit exactly at a
// bound); it keeps going across restarts. The test machine, and with it
// every invariant, uses true time.
//
// The defaults are close to NTP-synced servers: 10ms and 100ppm. Set
// MaxDrift to the bound your protocol assumes to test right up to it.
type ClockOptions struct {
	MaxOffset    time.Duration
	MaxDrift     float64
	Synchronized bool // every machine reads true time
}

func (o *Options) defaults() {
	if o.Seeds == 0 {
		o.Seeds = 100
		if testing.Testing() && testing.Short() {
			o.Seeds = 10
		}
	}
	if *flagSeeds > 0 {
		o.Seeds = *flagSeeds
	}
	if *flagFirst != "" {
		o.FirstSeed = firstSeedFlag()
	}
	if o.FirstSeed == 0 {
		o.FirstSeed = 1
	}
	if o.FaultPhase == 0 {
		o.FaultPhase = 10 * time.Second
	}
	if o.RecoveryPhase == 0 {
		o.RecoveryPhase = 10 * time.Second
	}
	if o.MaxSteps == 0 {
		o.MaxSteps = 10_000_000
	}
	if o.Clock.MaxOffset == 0 {
		o.Clock.MaxOffset = 10 * time.Millisecond
	}
	if o.Clock.MaxDrift == 0 {
		o.Clock.MaxDrift = 100e-6
	}
	if o.DeterminismChecks == 0 {
		o.DeterminismChecks = 5
	}
	if *flagExplore > 0 {
		o.Explore = *flagExplore
	}
	if o.ExploreStrike == 0 {
		o.ExploreStrike = 0.5
	}
	if o.ExploreRootBudget == 0 {
		o.ExploreRootBudget = 8
	}
	if o.ExploreFresh == 0 {
		o.ExploreFresh = 0.5
	}
	if o.ExploreBudget == 0 {
		o.ExploreBudget = max(8, max(o.Explore, o.Seeds)/10)
	}
	if o.ExploreBatch == 0 {
		o.ExploreBatch = 32
	}
	if *flagExploreBy != "" {
		o.ExploreBy = *flagExploreBy
	}
	if o.ExploreBy == "" {
		o.ExploreBy = "markers,order,pairs,states,progress"
	}
	if o.Parallel == 0 {
		o.Parallel = runtime.GOMAXPROCS(0)
	}
	if *flagParallel > 0 {
		o.Parallel = *flagParallel
	}
	if *flagKeep {
		o.KeepGoing = true
	}
}

var (
	firstOnce sync.Once
	firstSeed uint64
)

// firstSeedFlag parses -dst.first once per process, so every sweep in a
// test binary starts from the same (possibly random) seed.
func firstSeedFlag() uint64 {
	firstOnce.Do(func() {
		if *flagFirst == "random" {
			// Wall-clock randomness is fine here: it only picks where the
			// sweep starts, and the seed is printed so the sweep repeats.
			firstSeed = 1 + rand.Uint64()%(1<<53)
			return
		}
		n, err := strconv.ParseUint(*flagFirst, 10, 64)
		if err != nil || n == 0 {
			panic(fmt.Sprintf("dsttest: -dst.first=%q: want a positive number or \"random\"", *flagFirst))
		}
		firstSeed = n
	})
	return firstSeed
}

// Phase is where a run is.
type Phase int

const (
	Setup    Phase = iota // before the run: no code of the test's ever reads it
	Faulty                // setup, then faults are being injected
	Recovery              // faults stopped; the system must recover
	Checking              // Final checks are running
)

func (p Phase) String() string { return [...]string{"setup", "faults", "recovery", "final checks"}[p] }

// Harness is what a test's setup function uses to describe the system and
// its checks. Its methods may be called only from the setup function and
// goroutines of the simulation.
type Harness struct {
	sim        *simworld.Sim
	test       *simworld.Machine
	ioLossRand *rand.Rand // restartAfterPowerLoss's downtimes
	opts       Options
	canLose    func(*Host) bool // OnLoss
	onCorrupt  func(*Host, Corruption)
	lost       func(*Host)
	onPanic    func(v any) bool // OnPanic
	settings   Settings
	faults     *faultrun.Run // the run's faults (the Mix resolved, each configured)
	faultStart time.Duration // when the fault phase's faults started, in true time
	// acted and refused: whether an injection's actions did something, or
	// were refused (system.go), and refusedBy the limit that refused one
	// ("MaxDown", "MaxCut"; "" none).
	acted, refused bool
	refusedBy      string
	// maxDown and maxCut are the Mix's limits (-1: none).
	maxDown, maxCut int
	// The timeline's records (timeline.go): the cause of the fault action
	// in progress (nil: none), what each began, every injection that did
	// something, and the services' outages.
	cause      *cause
	tags       map[tagKey]cause
	injections []injection
	svcSpans   map[string][]svcSpan
	lossAsked  bool                       // a fault asked Losable with no OnLoss
	stepAsked  bool                       // a fault stepped a clock with none declaring StepsClocks
	svcDown    map[string]bool            // services in an outage
	hit        map[string]map[string]bool // fault -> hosts it has hit (Machine.Faulted)
	spared     map[string]bool            // NeverCrash machines, by name (for their disks)
	triggers   []trigger                  // the Triggered faults that are on
	fired      []trigger                  // their events, for the nemesis
	nemTask    *sched.Task                // the nemesis, while it runs
	bootInject func(m *Host)              // injects the AtBoot faults as m boots (the fault phase only)
	phase      Phase
	machines   []*Host
	cuts       map[[2]string][]device.Span // every block the runner made, to its heal (the timeline's Cut entries)
	cutOwners  map[[2]string]int           // how many hold each cut link (a fault's cut, the test's Partition): it heals when the last lets go
	always     []named[func() error]
	// states are the abstract-state functions (State); firstStates is the
	// step at which this run first reached each state.
	path Path // the run's path (its forks' strikes and its drops: nemesis)
	// faultsFired numbers the nemesis's fault events (Path.Drop);
	// faultsDone are those that injected a fault.
	faultsFired int
	faultsDone  []FaultEvent
	states      []func() uint64
	firstStates map[uint64]uint64
	lastStates  []uint64 // each State function's value after the last step
	// progress are the progress quantities (Progress); progressTop is each
	// one's high-water level so far, firstProgress the step each level was
	// first reached at.
	progress      []named[func() int64]
	progressTop   []int
	firstProgress map[ProgressLevel]uint64
	progressMax   map[string]int64
	final         []named[func(w *dst.World) error]
	cover         map[string]int
	points        *points.Registry
	expect        []string
	workload      []*sched.Task
	seed          uint64
	features      map[string]bool
}

type named[T any] struct {
	name string
	fn   T
}

// Machine is a Host.
//
// Deprecated: use Host.
type Machine = Host

// HostOption configures a host; MachineOption is its old name.
//
// Deprecated: use HostOption.
type MachineOption = HostOption

// Host is a simulated host: its main process (the start function given
// to Harness.Host), any further processes (Harness.Process), its disks and
// its network address. The runner may power it off, restart it, freeze
// it and partition it, and kill its processes.
type Host struct {
	m          *simworld.Machine
	h          *Harness
	neverCrash bool
	lost       bool
	service    bool       // Harness.Service
	procs      []*Process // its main process first
	frozen     bool       // a host freeze (host.pause, Host.Pause) holds it
	held       []*Process // the processes the freeze paused: Resume resumes these alone
	devices    []simworld.DeviceSpec
	labels     map[string]string // Labels
	mounts     []string
	disk       func(env sim.Env) device.Disk            // WithDisk
	mountDisks map[string]func(env sim.Env) device.Disk // WithMount
}

// HostOption configures a host.
type HostOption func(*Host)

// NeverCrash exempts a machine from the runner's crashes: faults never
// power it off, kill it or lose it (fault.Host.Spared), and its disks
// inject no errors and never lose power inside an I/O call. It can still
// be partitioned and paused, and the test can still crash it with
// m.Crash.
var NeverCrash HostOption = func(m *Host) { m.neverCrash = true }

// Labels labels the machine's host (fault.Labeled picks hosts by label:
// "role": "leader-candidate").
func Labels(kv map[string]string) HostOption {
	return func(m *Host) {
		if m.labels == nil {
			m.labels = map[string]string{}
		}
		maps.Copy(m.labels, kv)
	}
}

// Device gives the host a named device: mk makes it, once, before the
// host boots, with an Env named "HOST/name" (its streams, markers and
// faults its own), on the host's devices machine (sim.Env). The host's
// processes reach it with dst.Device[T](w, name) (dst.Devices, dst.Get);
// in production, realworld.Options.Devices gives the real one under the
// same name. It hears of the host's power losses (sim.Crasher), its
// processes' deaths (sim.ProcessWatcher) and its power-ons
// (sim.Restarter), and fault.Devices[T](name) targets it. With MountAt,
// it is a disk (a device.Disk) mounted at that directory of the host's
// tree.
func Device[T any](name string, mk func(env sim.Env) T, opts ...DeviceOption) HostOption {
	return func(m *Host) {
		d := simworld.DeviceSpec{Name: name, Make: func(env *devenv.Env) any { return mk(env) }}
		for _, o := range opts {
			o(&d)
		}
		m.devices = append(m.devices, d)
	}
}

// DeviceOption configures a named device (Device).
type DeviceOption func(*simworld.DeviceSpec)

// MountAt mounts a disk device at dir of its host's tree: every name at
// or under dir is on it, as with Mount.
func MountAt(dir string) DeviceOption {
	return func(d *simworld.DeviceSpec) { d.Mount = dir }
}

// Mount gives the machine a second disk (or a third, ...) at dir of its
// tree, like a server with its WAL on a disk of its own: every name at
// or under dir is on that disk. It has the machine's disk options (the
// seed's faults, and a slow disk's latency) but its own random streams,
// so it crashes, fills and stalls on its own ([mounts]). A rename or link
// between the disks fails with EXDEV.
func Mount(dir string) HostOption {
	return func(m *Host) { m.mounts = append(m.mounts, dir) }
}

// WithDisk gives the machine a root disk of the test's own (package
// device) instead of DefaultDisk: newDisk makes it, once, before the
// machine boots. It keeps its contents across restarts, as ours does.
func WithDisk(newDisk func(env sim.Env) device.Disk) HostOption {
	return func(m *Host) { m.disk = newDisk }
}

// WithMount is Mount with a disk of the test's own: newDisk makes the
// disk mounted at dir. The machine's root disk must be a device.Mounter
// (DefaultDisk is).
func WithMount(dir string, newDisk func(env sim.Env) device.Disk) HostOption {
	return func(m *Host) {
		m.mounts = append(m.mounts, dir)
		if m.mountDisks == nil {
			m.mountDisks = map[string]func(env sim.Env) device.Disk{}
		}
		m.mountDisks[path.Clean(dir)] = newDisk
	}
}

// DefaultDisk is the disk dsttest gives a machine: a simdisk with this
// run's faults (the disk faults it asks about, package faults', a slow disk's
// latency, none of the crash faults under NeverCrash). env must be the
// one dsttest gave WithDisk's or WithMount's function, for a wrapper
// that adds to ours.
func DefaultDisk(env sim.Env) device.Disk {
	e, ok := env.(*devenv.Env)
	if !ok {
		panic("dsttest: DefaultDisk needs the sim.Env dsttest gave")
	}
	return simdisk.New(e, e.Defaults.(simdisk.Options))
}

// DefaultNetwork is the network dsttest gives a run: a simnet with this
// run's faults (the link faults it asks about). env must be the one
// dsttest gave Options.Network, for a wrapper that adds to ours.
func DefaultNetwork(env sim.Env) device.Network {
	e, ok := env.(*devenv.Env)
	if !ok {
		panic("dsttest: DefaultNetwork needs the sim.Env dsttest gave")
	}
	return simnet.New(e, e.Defaults.(simnet.Options))
}

// Machine is Host.
//
// Deprecated: use Host.
func (h *Harness) Machine(name string, start func(w *dst.World), opts ...HostOption) *Host {
	return h.Host(name, start, opts...)
}

// Service adds a service host: a host whose process is a fake of a
// service the system calls (Azure Table, S3, a payments API), named as
// the service its dst.Call points name ("azuretable" for
// "azuretable.put"). Each dst.Call to it then crosses the network to it
// and back ([call-crosses-to-services]): service.outage powers it off
// (calls are refused), a cut link holds a request or its reply, and a
// slow link slows them. Host and process faults (host.power-loss,
// process.kill, host.pause, ...) leave it alone; link faults don't.
// Its fake keeps what must survive an outage outside start, or on its
// disk.
func (h *Harness) Service(name string, start func(w *dst.World), opts ...HostOption) *Host {
	m := h.Host(name, start, opts...)
	m.service = true
	return m
}

// Host adds a host whose main process runs start (again after each
// restart), and boots it. Its network address is its name ("db1:8080");
// the main process is named as the host.
func (h *Harness) Host(name string, start func(w *dst.World), opts ...HostOption) *Host {
	nilFunc(start == nil, "Harness.Host("+strconv.Quote(name)+")")
	m := &Host{h: h}
	for _, o := range opts {
		o(m)
	}
	disk := h.settings.disk()
	if m.neverCrash {
		if h.spared == nil {
			h.spared = map[string]bool{}
		}
		h.spared[name] = true // its disks inject no errors, no power loss
	}
	mo := simworld.MachineOptions{Disk: disk, Clock: h.drawClock(name), Devices: m.devices}
	if len(m.mounts) > 0 {
		mo.Mounts = map[string]simdisk.Options{}
		for _, dir := range m.mounts {
			mo.Mounts[dir] = disk
		}
	}
	if m.disk != nil || m.mountDisks != nil {
		mo.NewDisk = func(env *devenv.Env, mount string) device.Disk {
			newDisk := m.disk
			if mount != "" {
				newDisk = m.mountDisks[mount]
			}
			if newDisk == nil {
				return DefaultDisk(env)
			}
			return newDisk(env)
		}
	}
	sm := h.sim.AddMachine(name, mo)
	sm.Start = start
	m.m = sm
	m.procs = []*Process{{h: h, host: m, p: sm.Procs[0]}}
	h.machines = append(h.machines, m)
	sm.Boot()
	return m
}

// restartAfterPowerLoss restarts m, which lost power from inside one of
// its own device's calls (sim.Env.CrashSelf: a disk's
// disk.power-loss-in-io, or a test's own device's), after a downtime
// exponential around the run's SelfCrashRestart mean
// ([io-power-loss-restarts]): a supervisor brings it back, as after any
// crash. Only in the fault phase (the runner restarts every machine when
// it ends), and only if m is still down from this loss when the time
// comes. The downtimes come from a stream of their own.
func (h *Harness) restartAfterPowerLoss(m *Host) {
	if h.Phase() != Faulty {
		return
	}
	if h.ioLossRand == nil {
		h.ioLossRand = h.sim.S.Rand("nemesis/ioloss")
	}
	down := time.Duration(h.ioLossRand.ExpFloat64() * float64(h.settings.SelfCrashRestart))
	inc := m.m.M.Incarnation
	h.Logf("nemesis: %s lost power inside an I/O call; restart in %v", m.Name(), down)
	// On the test machine, as the nemesis's own work: not a workload
	// goroutine (the recovery phase doesn't wait for it).
	w := h.test.World
	h.sim.S.Spawn(h.test.M, "nemesis/ioloss", func() {
		w.Sleep(down)
		if h.Phase() == Faulty && m.Dead() && m.m.M.Incarnation == inc {
			h.Logf("nemesis: restart %s", m.Name())
			m.Restart()
		}
	})
}

// mountNote names a mounted disk for the log ("" for a machine's root
// disk), by its directory.
func mountNote(dir string) string {
	if dir != "" {
		return " (mounted at " + path.Clean(dir) + ")"
	}
	return ""
}

// machineOf is the test's machine running on sm (nil for the test
// machine).
// machineNamed is the machine (host) named name, or nil.
func (h *Harness) machineNamed(name string) *Host {
	for _, m := range h.machines {
		if m.m.Name == name {
			return m
		}
	}
	return nil
}

func (h *Harness) machineOf(sm *sched.Machine) *Host {
	for _, m := range h.machines {
		if m.m.M == sm {
			return m
		}
	}
	return nil
}

// drawClock picks a machine's clock from its own random stream, so adding
// a machine never changes another's clock.
func (h *Harness) drawClock(name string) sched.Clock {
	c := h.opts.Clock
	if c.Synchronized {
		return sched.Clock{Rate: 1}
	}
	r := h.sim.S.ConfigRand("clock/" + name) // configuration: kept at a fork
	draw := func(bound float64) float64 {
		if r.IntN(4) == 0 { // at the bound, where bugs hide
			if r.IntN(2) == 0 {
				return -bound
			}
			return bound
		}
		return (float64(2*r.Float64()) - 1) * bound
	}
	offset := time.Duration(draw(float64(c.MaxOffset)))
	return sched.Clock{Offset: offset, Rate: 1 + draw(c.MaxDrift)}
}

// Clock reports the machine's clock: local time = offset + rate x true
// time.
func (m *Host) Clock() (offset time.Duration, rate float64) {
	c := m.m.M.Clock()
	return c.Offset, c.Rate
}

// Name is the machine's name (its network host).
func (m *Host) Name() string { return m.m.Name }

// World is the machine's World.
func (m *Host) World() *dst.World { return m.m.World }

// Dead reports whether the machine is crashed.
func (m *Host) Dead() bool { return m.m.Dead() }

// Crash crashes the machine now.
func (m *Host) Crash() {
	if !m.m.Dead() {
		m.h.Sometimes("machine crashed")
		m.m.Crash()
	}
}

// Kill kills the machine's process now: like Crash, but its host stays
// up, so its disk keeps everything written (synced or not).
func (m *Host) Kill() {
	if !m.m.Dead() {
		m.h.Sometimes("machine killed")
		m.m.Kill()
	}
}

// Goroutines returns the names of the machine's live goroutines in its
// current incarnation, sorted: those started (with World.Go or GoNamed,
// or its boot) that haven't returned, parked ones included. A crashed
// incarnation's goroutines aren't listed, nor another machine's. A test
// takes it before and after some work to find goroutines the work
// leaked, such as ones a Close should have stopped.
func (m *Host) Goroutines() []string { return m.m.M.Live() }

// Waiting is Goroutines with what each parked one waits for ("name: chan
// recv", "name: sleep until 12.5s"; one that can run is its name alone):
// for a liveness check's report, where the question is what a stuck
// machine is blocked on.
func (m *Host) Waiting() []string { return m.m.M.Waiting() }

// Killed reports whether the machine's last crash was a kill (its disk
// kept everything written) rather than a power loss. A machine's start
// function reads it at boot to judge what must have survived.
func (m *Host) Killed() bool { return m.m.M.Killed() }

// Pause stops the machine without crashing it: its goroutines don't run,
// its timers fire late, while its clock and the network carry on.
//
// A freeze holds the host's processes as it found them: one a fault had
// already paused (process.pause) stays paused when the host resumes, and
// one restarted while the host is frozen starts frozen ([freeze-holds]).
func (m *Host) Pause() {
	if !m.m.Dead() && !m.frozen {
		m.h.Sometimes("machine paused")
		m.freeze()
	}
}

func (m *Host) freeze() {
	m.frozen, m.held = true, nil
	for _, p := range m.procs {
		if !p.Dead() && !p.Paused() {
			m.h.sim.S.Pause(p.p.M)
			m.held = append(m.held, p)
		}
	}
}

// Resume lets a paused machine run again: the processes its freeze
// paused, not one a fault paused on its own.
func (m *Host) Resume() {
	if !m.frozen {
		return
	}
	m.frozen = false
	for _, p := range m.held {
		if !p.Dead() {
			m.h.sim.S.Resume(p.p.M)
		}
	}
	m.held = nil
}

// Paused reports whether the machine is paused: frozen, or its main
// process paused.
func (m *Host) Paused() bool { return !m.m.Dead() && (m.frozen || m.procs[0].Paused()) }

// Restart restarts a crashed machine.
func (m *Host) Restart() {
	if m.m.Dead() && !m.lost {
		m.frozen, m.held = false, nil // a power loss ended the freeze
		boot := m.m.Down()            // powered off: this is a boot, not a process restart
		m.m.Restart()
		// fault.AtBoot means a host boot, a power-on: not a killed process
		// started again on a host that stayed up ([at-boot-is-power-on]).
		if boot && m.h.bootInject != nil {
			m.h.bootInject(m)
		}
	}
}

// Lose loses the machine for good: it crashes (if it hasn't) and never
// restarts, with its disk; a restart already scheduled does nothing. A
// system replaces a lost machine with a new one (another Machine, empty).
func (m *Host) Lose() {
	if m.lost {
		return
	}
	m.Crash()
	m.lost = true
	m.h.Sometimes("machine lost")
}

// Lost reports whether the machine was lost for good.
func (m *Host) Lost() bool { return m.lost }

// OpenFiles lists the files and directories the machine's process has
// open, on all its disks, by the names it opened them with (once per
// handle, sorted). A crash or kill closes them all. For checks that a
// system closes what it opens.
func (m *Host) OpenFiles() []string {
	var names []string
	for _, d := range m.m.Disks {
		if ol, ok := dst.As[device.OpenFileLister](d); ok {
			names = append(names, ol.OpenFiles()...)
		}
	}
	slices.Sort(names)
	return names
}

// Faulted reports whether the fault name has hit the machine (its host,
// its process or one of its disks) so far in this run.
func (m *Host) Faulted(name string) bool { return m.h.hit[name][m.Name()] }

// OnLoss enables permanent losses (host.lose) for this test. At each loss
// the runner picks, among machines canLose accepts at that moment (lost
// ones aside, crashed ones included: a server that died and never came
// back), one to Lose, and then calls lost with it, on the runner's own
// goroutine: lost should hand the news to the system (an operator's
// ticket, say) rather than wait. canLose is where the test keeps losses
// survivable (a raft cluster: only while a majority of voters would
// remain). With host.lose on and no OnLoss, the seed fails: nothing says
// which machines a loss may take.
//
// A nil canLose is no OnLoss; a nil lost tells the system nothing.
func (h *Harness) OnLoss(canLose func(m *Host) bool, lost func(m *Host)) {
	h.canLose, h.lost = canLose, lost
}

// OnCorrupt is told of each silent corruption (disk.corrupt), on the
// runner's goroutine, right after it is made: a test's checks use it to
// tell a lost write the system reported (an error, a fail-stop) from one
// it let pass. A nil fn is none.
func (h *Harness) OnCorrupt(fn func(m *Host, c Corruption)) { h.onCorrupt = fn }

// OnPanic says which panics are a process dying on purpose (fail-stop): a
// system that panics when its disk fails, say, as hashicorp/raft does when
// it can't save its term. A panic in a machine's goroutine for which
// isFailStop returns true kills that machine's process (as a real panic
// kills a Go process; its disk keeps the page cache) and restarts it after
// a downtime, as a supervisor would. Any other panic, and any panic on a
// NeverCrash machine, fails the run as before: keep isFailStop narrow, so
// a real bug (a nil dereference) still fails. A nil isFailStop is none:
// every panic fails the run.
func (h *Harness) OnPanic(isFailStop func(v any) bool) { h.onPanic = isFailStop }

// panicked is the scheduler's OnPanic: whether t's panic kills its process.
func (h *Harness) panicked(t *sched.Task, v any) bool {
	if h.onPanic == nil {
		return false
	}
	i := slices.IndexFunc(h.machines, func(m *Host) bool { return m.m.M == t.Machine })
	if i < 0 || h.machines[i].neverCrash || h.machines[i].lost || !h.onPanic(v) {
		return false
	}
	m := h.machines[i]
	h.Logf("a panic killed the process of %s: %v", m.Name(), v)
	h.Sometimes("a process died of a panic")
	down := h.settings.RestartDelay
	h.sim.S.SpawnRoot(h.test.M, "restart after a panic", func() {
		h.test.World.Sleep(down)
		m.Restart()
	})
	return true
}

// Hosts lists the hosts, in the order they were added.
func (h *Harness) Hosts() []*Host { return h.machines }

// Machines is Hosts.
//
// Deprecated: use Hosts.
func (h *Harness) Machines() []*Host { return h.machines }

// World is the World of the test machine, which never crashes and is
// where workload goroutines run.
func (h *Harness) World() *dst.World { return h.test.World }

// Go starts a workload goroutine on the test machine. Workload goroutines,
// and every goroutine they start, must return by the end of the recovery
// phase: one still running then fails the seed, with what it waits for (a
// deadlock, or a leaked goroutine), and the Final checks run only
// once the workload is done. That catches deadlocks and operations that
// never complete. Start goroutines meant to run forever with h.World().Go
// instead. A workload that would outlast the run should stop starting
// operations once h.Phase() leaves Faulty:
//
//	for range 100 {
//		if h.Phase() != dsttest.Faulty {
//			return
//		}
//		op(w)
//	}
func (h *Harness) Go(fn func(w *dst.World)) {
	nilFunc(fn == nil, "Harness.Go")
	w := h.test.World
	s := h.sim.S
	h.workload = append(h.workload, s.Spawn(h.test.M, fmt.Sprintf("workload%d", len(h.workload)+1), func() { fn(w) }))
	if s.InTask() {
		s.Yield()
	}
}

// Phase reports the current phase: Faulty from the start of setup (the
// faults start when setup returns), then Recovery, then Checking.
func (h *Harness) Phase() Phase { return h.phase }

// Seed is the run's seed.
func (h *Harness) Seed() uint64 { return h.sim.S.Seed() }

// On reports whether the fault name is on in this run: enabled by the
// test's Mix, and not turned off by the swarm.
func (h *Harness) On(name string) bool { return h.faults.On(name) != nil }

// Rate is a per-call fault's chance per call in this run, or a
// property's share of targets: what a check that models the faults reads
// (a reply lost with chance Rate("link.udp-loss")). 0 if it is off this
// run, or is neither ([rate-is-the-runs]).
func (h *Harness) Rate(name string) float64 {
	if c := h.faults.Call(name); c != nil {
		return c.Rate
	}
	if p := h.faults.Prop(name); p != nil {
		return p.Share
	}
	return 0
}

// FaultSettings is the fault's settings in this run as numbers (its mean
// gap, mean length, Size, Level and rate), for a check that models it;
// zero if it is off this run or doesn't report them
// ([fault-settings-are-the-runs]).
func (h *Harness) FaultSettings(name string) fault.RunSettings {
	if sr, ok := fault.Capability[fault.SettingsReporter](h.faults.On(name)); ok {
		return sr.Settings()
	}
	return fault.RunSettings{}
}

// Summary is the fault's settings in this run ("every ~1.2s, for ~480ms"),
// "" if it is off.
func (h *Harness) Summary(name string) string {
	if inj := h.faults.On(name); inj != nil {
		return inj.Summary()
	}
	return ""
}

// Settings are the run's settings that aren't faults (the scheduler, the
// start, the network's and disks' constant behaviour).
func (h *Harness) Settings() Settings { return h.settings }

// State registers an abstract state of the system under test: fn reduces
// what matters about it now to a hash (for a cluster, say, each node's role
// and whether its configuration is committed). It runs after every
// scheduling step, as Always does: it may read the system's state but must
// not use the World, and it must be cheap. Each run records the step at
// which it first reached each state (Result.FirstStates), a sweep reports
// how many distinct states its runs reached (Report.States: a measure of
// how much of the state space it covers), and exploration steers toward
// rarely reached states ("states" in ExploreBy), forking just after the
// step a run first reached one. Choose a state small enough to recur and
// fine enough to tell situations apart: a hash of every byte never
// recurs, a single bit tells nothing. A nil fn is none.
//
// Several State functions are kept apart: equal values from two of them
// are two states.
func (h *Harness) State(fn func() uint64) {
	if fn != nil { // nil: none
		h.states = append(h.states, fn)
	}
}

// Progress registers a quantity a run can push toward trouble, which
// exploration climbs: fn returns it now (for a cluster, say, how long it
// has had no leader, or how many stress conditions hold at once). It runs
// after every scheduling step, as State does (it may read the system's
// state but must not use the World; keep it cheap). A run records the
// step at which its high-water mark first reached each level
// (Result.FirstProgress; levels are the value itself up to 8, then four
// per doubling), a sweep reports the highest value each quantity reached
// (Report.Progress), and exploration ("progress" in ExploreBy) forks just
// after a run sets a level, preferring progress to state novelty and both
// to markers and interleavings (see Explore). Choose quantities a bug is
// more likely after: a high-water mark that doesn't make failure likelier
// steers exploration away from it. A nil fn is none.
func (h *Harness) Progress(name string, fn func() int64) {
	if fn == nil {
		return // none
	}
	h.progress = append(h.progress, named[func() int64]{name, fn})
}

// Elapsed is the simulated time since the run started. Unlike the World's
// clock it may be read between steps (in Always, State and Progress).
func (h *Harness) Elapsed() time.Duration { return h.sim.S.Now() }

// ProgressLevel is one level of a progress quantity (Harness.Progress).
type ProgressLevel struct {
	Name  string
	Level int
}

func (p ProgressLevel) String() string { return fmt.Sprintf("%s at level %d", p.Name, p.Level) }

// key is the level's feature key: the order exploration visits levels in.
func (p ProgressLevel) key() string { return p.Name + "\x00" + strconv.Itoa(p.Level) }

// statesLine is Run's summary of the sweep's states (Harness.State) and
// progress quantities (Harness.Progress): "states: N distinct; progress
// (highest reached): name V, ..." with the names sorted, or "" with
// neither ([run-prints-progress]).
func statesLine(rep Report) string {
	var parts []string
	if rep.States > 0 {
		parts = append(parts, fmt.Sprintf("states: %d distinct", rep.States))
	}
	if len(rep.Progress) > 0 {
		var ps []string
		for _, name := range slices.Sorted(maps.Keys(rep.Progress)) {
			ps = append(ps, fmt.Sprintf("%s %d", name, rep.Progress[name]))
		}
		parts = append(parts, "progress (highest reached): "+strings.Join(ps, ", "))
	}
	return strings.Join(parts, "; ")
}

// nilFunc panics, in the caller, for a nil function given to api
// ([nil-func-panics]).
func nilFunc(isNil bool, api string) {
	if isNil {
		panic("dsttest: " + api + " with a nil func")
	}
}

// progressLevel buckets a high-water mark: the value itself up to 8, then
// four levels per doubling, so a quantity measured in milliseconds or in
// entries has tens of levels, not thousands.
func progressLevel(v int64) int {
	if v <= 8 {
		return int(max(v, 0))
	}
	e := bits.Len64(uint64(v)) - 3 // v >> e is 4..7
	return 8 + 4*(e-1) + int(v>>e) - 4
}

// Always registers an invariant checked after every scheduling step. It
// runs on the scheduler, between steps: it may read the system's state but
// must not use the World. Keep it cheap.
func (h *Harness) Always(name string, fn func() error) {
	nilFunc(fn == nil, "Harness.Always("+strconv.Quote(name)+")")
	h.always = append(h.always, named[func() error]{name, fn})
}

// Final registers a check that runs after the recovery phase, in a
// goroutine of the test machine (it may use the World: talk to the
// system, wait with deadlines).
func (h *Harness) Final(name string, fn func(w *dst.World) error) {
	nilFunc(fn == nil, "Harness.Final("+strconv.Quote(name)+")")
	h.final = append(h.final, named[func(w *dst.World) error]{name, fn})
}

// Feature reports whether this seed enables the workload feature name
// (swarm testing over the workload, after Groce et al.: a seed that
// leaves some actions out does the others more often, and combinations
// get tried that a fixed mix dilutes). It is on in half the seeds,
// decided by the seed and the name alone, so adding a feature leaves
// every other draw of a seed unchanged; Options.Features pins it. A
// failing seed's report lists its features.
func (h *Harness) Feature(name string) bool {
	if on, ok := h.features[name]; ok {
		return on
	}
	on, pinned := h.opts.Features[name]
	if !pinned {
		on, pinned = h.opts.Features["*"]
	}
	if !pinned {
		f := fnv.New64a()
		f.Write([]byte(name))
		on = rand.New(rand.NewPCG(h.seed^0xfea7c0de, f.Sum64())).IntN(2) == 0
	}
	if h.features == nil {
		h.features = map[string]bool{}
	}
	h.features[name] = on
	return on
}

// Sometimes records that a behaviour happened in this run (coverage).
func (h *Harness) Sometimes(name string) {
	h.cover[name]++
	h.sim.S.Mark(name)
	if h.triggers != nil {
		h.fireTriggers(name)
	}
}

// Count is how many times the behaviour name (a Sometimes marker, a fault
// or point the runner recorded) has happened so far in this run.
func (h *Harness) Count(name string) int { return h.cover[name] }

// Expect declares behaviours that must happen in at least one seed of the
// sweep; otherwise the sweep fails (the test never exercised them).
func (h *Harness) Expect(names ...string) { h.expect = append(h.expect, names...) }

// Fail fails the run with err (from workload goroutines that detect a
// violation).
func (h *Harness) Fail(err error) { h.sim.S.Fail(err) }

// Failf is Fail with a formatted error.
func (h *Harness) Failf(format string, args ...any) { h.Fail(fmt.Errorf(format, args...)) }

// Logf writes to the event log.
func (h *Harness) Logf(format string, args ...any) { h.sim.S.Logf(format, args...) }

// Partition cuts the network between two groups of machines (by name; the
// test machine is "test").
func (h *Harness) Partition(a, b []string) {
	h.Sometimes("network partitioned")
	for _, x := range a {
		for _, y := range b {
			h.block(x, y)
			h.block(y, x)
		}
	}
}

// block stops traffic from one machine to another, and notes when, for a
// network that doesn't report its own cuts.
func (h *Harness) block(from, to string) {
	k := [2]string{from, to}
	if h.cutOwners == nil {
		h.cutOwners = map[[2]string]int{}
	}
	h.cutOwners[k]++
	if c := h.cuts[k]; len(c) == 0 || !c[len(c)-1].Open {
		if h.cuts == nil {
			h.cuts = map[[2]string][]device.Span{}
		}
		h.cuts[k] = append(c, device.Span{From: h.sim.S.Now(), Open: true})
	}
	h.sim.Net.Block(from, to)
}

// Heal ends every partition.
func (h *Harness) Heal() {
	clear(h.cutOwners)
	for _, c := range h.cuts { // closing each: order doesn't matter
		if len(c) > 0 && c[len(c)-1].Open {
			c[len(c)-1].To, c[len(c)-1].Open = h.sim.S.Now(), false
		}
	}
	h.sim.Net.Heal()
}

// Interval is a stretch of a run in true time, as h.World().Now() reads
// it. To is zero while it lasts.
type Interval struct{ From, To time.Time }

// LinkInfo is how a link (one direction between two machines) behaves in
// this run, decided once per run (link.slow, link.lossy, link.udp-block).
type LinkInfo struct {
	Extra      time.Duration // added latency: a slow link (stays slow in recovery)
	Loss       float64       // chance a segment is lost (retransmitted) or a datagram lost, in the fault phase
	UDPBlocked bool          // drops every datagram, TCP still flows, in the fault phase
}

// Link reports how the link from one machine to another behaves.
// A network without a device.LinkReporter has links that add nothing.
func (h *Harness) Link(from, to string) LinkInfo {
	lr, ok := dst.As[device.LinkReporter](h.sim.Net)
	if !ok {
		return LinkInfo{}
	}
	l := lr.Link(from, to)
	return LinkInfo{Extra: l.Extra, Loss: l.Loss, UDPBlocked: l.UDPBlocked}
}

// intervals converts the scheduler's spans (true durations) to times on
// the test machine's clock, which is true time.
func (h *Harness) intervals(ss []device.Span) []Interval {
	base := h.World().Now().Add(-h.sim.S.Now()) // true time zero
	out := make([]Interval, len(ss))
	for i, sp := range ss {
		out[i].From = base.Add(sp.From)
		if !sp.Open {
			out[i].To = base.Add(sp.To)
		}
	}
	return out
}

// drawProcs draws a seed's GOMAXPROCS and NumCPU, from a stream of their
// own so every other draw stays what it was ([procs-drawn-per-seed]).
func drawProcs(seed uint64) (procs, cpus int) {
	r := rand.New(rand.NewPCG(seed, 0x70726f6373))
	procs = 1 << r.IntN(4)
	return procs, procs << r.IntN(2)
}

// drawStart picks the start time: half the time anywhere in 2030, else
// just before a boundary date code buckets by (midnight, the first of a
// month, the new year), so it falls inside a run of runLen.
func drawStart(r *rand.Rand, runLen time.Duration) time.Time {
	year := simworld.Epoch
	if r.IntN(2) == 0 {
		return year.Add(time.Duration(r.Int64N(int64(365 * 24 * time.Hour))))
	}
	var boundary time.Time
	switch r.IntN(3) {
	case 0:
		boundary = year.AddDate(0, 0, 1+r.IntN(364))
	case 1:
		boundary = year.AddDate(0, 1+r.IntN(11), 0)
	default:
		boundary = year.AddDate(1, 0, 0)
	}
	return boundary.Add(-time.Duration(r.Int64N(int64(max(runLen, time.Millisecond)))))
}

// ---- running ----

// Warning is a possible escape a run went on past (see Options.StallWarn).
type Warning = sched.Warning

// The escapes that fail a run. EscapeError: a goroutine started outside
// the World called a simulated context's Done, Err or Deadline, or code
// used a handle, socket or session of a dead process. StallError: under
// StrictEscapes, a goroutine blocked outside the World for StallWarn.
type (
	EscapeError = sched.EscapeError
	StallError  = sched.StallError
)

// Result is one seed's run.
type Result struct {
	Seed uint64
	Err  error
	// Warnings are possible escapes the run went on past: a goroutine
	// blocked outside the World, or busy, for StallWarn or BusyAfter of
	// wall time (each site once).
	Warnings []Warning
	// Faults are the enabled faults, each on or off in this run, with its
	// settings; Settings the run's other settings.
	Faults      []FaultState
	Settings    Settings
	Fingerprint uint64
	Checkpoints []uint64
	Steps       uint64
	SimTime     time.Duration
	Wall        time.Duration   // the run's wall-clock time (set by Sweep)
	Features    map[string]bool // the workload features the run asked about, and whether they were on
	Coverage    map[string]int
	Expect      []string
	// Path is the run's path; Forked how many of its forks the run reached
	// (a fork whose anchor never came leaves the rest unapplied).
	Path      Path
	Forked    int
	ForkSteps []uint64 // the step each reached fork was applied at
	// FirstMarks is the step at which each Sometimes marker was first
	// reached: where an explorer forks to go further from there.
	FirstMarks map[string]uint64
	// FirstPairs is the step at which each interleaving pair first ran
	// (recorded only when exploring by pairs): a pair is the code site
	// where one goroutine handed off and the site where the next resumed.
	FirstPairs map[uint64]uint64
	// FirstStates is the step at which each abstract state (Harness.State)
	// was first reached in the run, keyed by the state's hash.
	FirstStates map[uint64]uint64
	// FirstProgress is the step at which each progress quantity's
	// high-water mark (Harness.Progress) first reached each level;
	// ProgressMax is each quantity's highest value.
	FirstProgress map[ProgressLevel]uint64
	// Via is, for a run Explore forked, the feature it was forked to go on
	// from: "m:NAME" a marker, "o:A then B" an order of markers, "p:HEX" a
	// pair, "s:HEX" a state, "g:NAME at level N" a progress level; empty
	// for a fresh seed or a sweep's run.
	Via         string
	ProgressMax map[string]int64
	// FaultEvents is how many fault events the nemesis injected (a fault
	// class's turn that found a target, or a strike; Path.Drop's left
	// out), and FaultLog those events, in order: what a shrinker drops
	// (experimental/shrink).
	FaultEvents int
	FaultLog    []FaultEvent
	// Devices are the test's own devices' descriptions of their per-seed
	// draws (device.Describer), "db1 disk: ...", "network: ...".
	Devices []string
	// NilWorlds are the sites where a nil World fell back to the
	// machine's (dst.Or), and how often (Seeds is 1), sorted by site.
	NilWorlds []NilWorld
	stepLog   []sched.StepRecord // every step, when recorded (pinpoint)
}

// FaultEvent is one fault the nemesis injected: its number N (as
// Path.Drop counts), its class (the fault's name, or "strike"), and when,
// from the fault phase's start.
type FaultEvent struct {
	N     int
	Class string
	At    time.Duration
}

// RunSeed runs one seed and returns its result. logf, if set, receives the
// event log.
func RunSeed(seed uint64, opts Options, setup func(h *Harness), logf func(format string, args ...any)) Result {
	return runSeed(seed, opts, setup, logf)
}

// RunPath runs one path (a seed, with forks) and returns its result.
func RunPath(p Path, opts Options, setup func(h *Harness), logf func(format string, args ...any)) Result {
	return runPath(p, opts, setup, logf)
}

func runSeed(seed uint64, opts Options, setup func(h *Harness), logf func(format string, args ...any)) Result {
	return runPath(Path{Seed: seed}, opts, setup, logf)
}

// runPath runs one path. The root seed
// decides the configuration (faults, features, points, clocks); forks
// reseed only the choices.
func runPath(path Path, opts Options, setup func(h *Harness), logf func(format string, args ...any)) Result {
	seed := path.Seed
	opts.defaults()
	settings := drawSettings(seed, opts.FaultPhase+opts.RecoveryPhase)
	if !opts.Start.IsZero() {
		settings.Start = opts.Start
	}
	h := &Harness{opts: opts, settings: settings, cover: map[string]int{}, seed: seed, path: path, maxDown: -1, maxCut: -1}
	if n, ok := opts.Faults.MaxDown(); ok {
		h.maxDown = max(n, 0)
	}
	if n, ok := opts.Faults.MaxCut(); ok {
		h.maxCut = max(n, 0)
	}
	hooks := &devenv.Hooks{
		Mark:   func(marker string) { h.Sometimes(marker) },
		Spared: func(name string) bool { return h.spared[name] },
		PowerLoss: func(host, fault string) bool {
			m := h.machineNamed(host)
			if m == nil {
				return true
			}
			// A device's CrashSelf is a fault's: never on a NeverCrash host,
			// nor once the fault phase is over ([never-crash]), whatever the
			// device's per-call fault declares.
			if m.neverCrash || h.faults == nil || !h.faults.Active {
				h.Logf("nemesis: %s would lose power inside an I/O call: refused (%s)", m.Name(), map[bool]string{true: "NeverCrash", false: "the fault phase is over"}[m.neverCrash])
				return false
			}
			if !h.mayGoDown(m) {
				h.Logf("nemesis: %s would lose power inside an I/O call: refused (MaxDown)", m.Name())
				return false
			}
			h.cause = &cause{fault: fault}
			h.tagHost(m)
			h.cause = nil
			h.restartAfterPowerLoss(m)
			return true
		},
	}
	var newNet func(env *devenv.Env) device.Network
	if opts.Network != nil {
		newNet = func(env *devenv.Env) device.Network { return opts.Network(env) }
	}
	h.sim = simworld.New(simworld.Options{
		Hooks:         hooks,
		NewNet:        newNet,
		Seed:          seed,
		Logf:          logf,
		MaxTime:       opts.FaultPhase + opts.RecoveryPhase + time.Hour,
		MaxSteps:      opts.MaxSteps,
		StallWarn:     opts.StallWarn,
		BusyAfter:     opts.BusyAfter,
		StrictEscapes: opts.StrictEscapes || *flagStrict,
		Net:           settings.net(),
		Faults:        opts.Faults,
		FaultRun:      fault.Run{FaultPhase: opts.FaultPhase},
		PCTDepth:      settings.PCTDepth,
		PCTHorizon:    settings.PCTHorizon,
		Start:         settings.Start,
		Procs:         settings.GOMAXPROCS,
		CPUs:          settings.NumCPU,
		Forks:         path.schedForks(),
		Pairs:         opts.recordPairs,
		RecordSteps:   opts.recordSteps,
		AfterStep: func() error {
			for _, a := range h.always {
				if err := a.fn(); err != nil {
					return &InvariantError{Name: a.name, Err: err}
				}
			}
			if len(h.progressTop) != len(h.progress) {
				h.progressTop = make([]int, len(h.progress))
				for i := range h.progressTop {
					h.progressTop[i] = -1
				}
			}
			for i, p := range h.progress {
				v := p.fn()
				lv := progressLevel(v)
				for lv > h.progressTop[i] {
					h.progressTop[i]++
					if h.firstProgress == nil {
						h.firstProgress = map[ProgressLevel]uint64{}
					}
					h.firstProgress[ProgressLevel{p.name, h.progressTop[i]}] = h.sim.S.Steps()
				}
				if v > h.progressMax[p.name] {
					if h.progressMax == nil {
						h.progressMax = map[string]int64{}
					}
					h.progressMax[p.name] = v
				}
			}
			if len(h.lastStates) != len(h.states) {
				h.lastStates = make([]uint64, len(h.states))
			}
			for i, fn := range h.states {
				k := (fn() ^ uint64(i)*0x9e3779b97f4a7c15) * 0xbf58476d1ce4e5b9
				if k == h.lastStates[i] && h.firstStates != nil {
					continue // most steps don't change the state
				}
				h.lastStates[i] = k
				if _, ok := h.firstStates[k]; !ok {
					if h.firstStates == nil {
						h.firstStates = map[uint64]uint64{}
					}
					h.firstStates[k] = h.sim.S.Steps()
				}
			}
			return nil
		},
	})
	// Fault-point firings count as coverage, but aren't markers: they
	// look rare (the swarm turns points off) and forking from them rarely
	// leads anywhere; exploration guides on the test's own Sometimes.
	h.faults = h.sim.Faults
	if l, ok := h.sim.Net.(interface {
		Latency() (time.Duration, time.Duration)
	}); ok {
		h.settings.MinLatency, h.settings.MeanLatency = l.Latency() // a latency spike's included
	}
	h.faults.Fire = func(c *faultrun.Call) { h.cover[c.Marker]++ }
	for _, p := range h.faults.Resolved.Problems {
		h.Fail(errors.New("dsttest: Options.Faults: " + p))
	}
	h.points = newRegistry(seed, opts, h.faults, func(name string) { h.cover[name]++ }, h.Logf)
	h.points.Gate = func(caller, svc string) points.Gate {
		if m := h.machineNamed(svc); m != nil && m.service {
			return gate{h, caller, svc, m}
		}
		return nil
	}
	h.points.NewRand = h.sim.S.Rand // per-call decisions fork with the run
	h.sim.S.Points = h.points
	h.sim.S.OnPanic = h.panicked
	h.test = h.sim.Machine("test")
	r := h.sim.RunOn(h.test, func(w *dst.World) {
		// Faulty before setup runs: a goroutine setup starts (h.Go, a
		// machine's) may run before setup returns, and must find the
		// phase its loop waits for ([workload-never-sees-setup]). The
		// faults themselves start when setup returns.
		h.phase = Faulty
		setup(h)
		h.points.SetActive(true)
		h.nemesis(w)
		h.points.SetActive(false) // and every outage with it
		h.faults.Active = false   // no per-call fault fires from now on
		h.phase = Recovery
		h.sim.Net.StopFaults() // first, so the last heal resets nothing
		h.Heal()
		for _, m := range h.machines {
			for _, d := range m.m.Disks {
				d.StopFaults() // no more power loss inside I/O
			}
			// Every process of every host that isn't lost runs again:
			// thawed, then restarted if dead, sidecars included
			// ([recovery-phase]).
			m.Resume()
			m.Restart()
			for _, p := range m.procs {
				if m.lost {
					break
				}
				if p.Paused() {
					p.Resume()
				}
				if p.Dead() {
					p.Restart()
				}
			}
		}
		w.Sleep(opts.RecoveryPhase)
		// The workload had the recovery phase to finish; Final checks then
		// look at a quiet end state.
		if err := h.unfinished(w); err != nil {
			h.Fail(err)
			return
		}
		h.phase = Checking
		for _, f := range h.final {
			if err := f.fn(w); err != nil {
				h.Fail(&FinalError{Name: f.name, Err: err})
				return
			}
		}
	})
	return Result{Seed: seed, Err: r.Err, Warnings: r.Warnings, Faults: faultStates(h.faults), Settings: h.settings, Fingerprint: r.Fingerprint, Checkpoints: r.Checkpoints,
		Steps: r.Steps, SimTime: r.SimTime, Coverage: h.cover, Expect: h.expect, Features: h.features,
		Path: path, Forked: h.sim.S.ForksApplied(), ForkSteps: h.sim.S.ForkSteps(), FirstMarks: h.sim.S.FirstMarks(), FirstPairs: h.sim.S.FirstPairs(),
		FirstStates: h.firstStates, FirstProgress: h.firstProgress, ProgressMax: h.progressMax,
		FaultEvents: len(h.faultsDone), FaultLog: h.faultsDone, Devices: h.describe(), NilWorlds: nilWorlds(h.sim.S.NilWorlds()), stepLog: h.sim.S.StepLog()}
}

// NilWorld is a site where a nil World fell back to the simulated one
// (dst.Or): "file.go:LINE (pkg.Func)", in how many runs, how many times
// in all. Most likely a World field never set, or wiped.
type NilWorld struct {
	Site  string `json:"site"`
	Seeds int    `json:"seeds"`
	Times int    `json:"times"`
}

func nilWorlds(sites []sched.NilWorldSite) []NilWorld {
	var out []NilWorld
	for _, s := range sites {
		out = append(out, NilWorld{Site: s.Site, Seeds: 1, Times: s.Times})
	}
	return out
}

// nilWorldWarnings is the sweep's warning for each nil-World site.
func nilWorldWarnings(rep Report) []string {
	var out []string
	for _, n := range rep.NilWorlds {
		out = append(out, fmt.Sprintf("dsttest: warning: a nil World fell back to the simulated one at %s in %d of %d seeds (%d times): a World field left unset? (dst.Or)", n.Site, n.Seeds, rep.Runs, n.Times))
	}
	return out
}

// describe collects the devices' descriptions of their draws
// (device.Describer).
func (h *Harness) describe() []string {
	var out []string
	if d, ok := dst.As[device.Describer](h.sim.Net); ok {
		out = append(out, "network: "+d.Describe())
	}
	for _, m := range h.machines {
		for i, disk := range m.m.Disks {
			if d, ok := dst.As[device.Describer](disk); ok {
				out = append(out, m.Name()+" disk"+mountNote(m.m.Dirs[i])+": "+d.Describe())
			}
		}
		for _, c := range m.m.Comps {
			if d, ok := dst.As[device.Describer](c.Value); ok {
				out = append(out, m.Name()+"/"+c.Name+": "+d.Describe())
			}
		}
	}
	return out
}

// unfinished reports workload goroutines (and goroutines they started)
// still running when the recovery phase ends. To tell slow from stuck, it
// lets the fault-free system run for one more recovery phase: goroutines
// that finish then were slow (reported with how late), the rest are stuck.
func (h *Harness) unfinished(w *dst.World) error {
	type late struct {
		t      *sched.Task
		name   string
		why    string
		doneAt time.Duration
	}
	var pending []*late
	ended := func(t *sched.Task) bool { return t.Done() || t.Killed() }
	for _, t := range h.sim.S.Tasks() {
		if ended(t) {
			continue
		}
		for _, wl := range h.workload {
			if t.DescendsFrom(wl) {
				name := t.Name
				if t != wl {
					name = fmt.Sprintf("%s (started by %s)", t.Name, wl.Name)
				}
				pending = append(pending, &late{t: t, name: name, why: t.Blocked(), doneAt: -1})
				break
			}
		}
	}
	if len(pending) == 0 {
		return nil
	}
	start := w.Now()
	for w.Since(start) < h.opts.RecoveryPhase {
		left := 0
		for _, p := range pending {
			if p.doneAt < 0 {
				if ended(p.t) {
					p.doneAt = w.Since(start)
				} else {
					left++
				}
			}
		}
		if left == 0 {
			break
		}
		w.Sleep(10 * time.Millisecond)
	}
	e := &StuckError{}
	for _, p := range pending {
		if p.doneAt < 0 && ended(p.t) {
			p.doneAt = w.Since(start)
		}
		if p.doneAt >= 0 {
			e.Slow = append(e.Slow, fmt.Sprintf("%s: finished ~%v after the recovery phase ended (was: %s)", p.name, p.doneAt.Round(10*time.Millisecond), p.why))
		} else {
			e.Stuck = append(e.Stuck, fmt.Sprintf("%s: %s", p.name, p.t.Blocked()))
		}
	}
	return e
}

// InvariantError is a broken Always invariant.
type InvariantError struct {
	Name string
	Err  error
}

func (e *InvariantError) Error() string { return fmt.Sprintf("invariant %q broken: %v", e.Name, e.Err) }
func (e *InvariantError) Unwrap() error { return e.Err }

// StuckError reports workload goroutines still running when the recovery
// phase ended. Slow ones finished when the system was given another
// recovery phase (the phase is too short for them, or progress is too
// slow); stuck ones didn't (a deadlock, a leak, or lost liveness).
type StuckError struct {
	Stuck []string
	Slow  []string
}

func (e *StuckError) Error() string {
	var b strings.Builder
	if len(e.Stuck) > 0 {
		b.WriteString("workload goroutines stuck (deadlock, leak or lost liveness: still blocked after a further recovery phase):\n  ")
		b.WriteString(strings.Join(e.Stuck, "\n  "))
	}
	if len(e.Slow) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("workload goroutines too slow (finished only after the recovery phase: lengthen RecoveryPhase if that's expected):\n  ")
		b.WriteString(strings.Join(e.Slow, "\n  "))
	}
	return b.String()
}

// FinalError is a failed Final check.
type FinalError struct {
	Name string
	Err  error
}

func (e *FinalError) Error() string { return fmt.Sprintf("final check %q failed: %v", e.Name, e.Err) }
func (e *FinalError) Unwrap() error { return e.Err }

// Report is the outcome of a sweep.
type Report struct {
	FirstSeed        uint64
	Runs             int
	Failed           []Result
	Nondeterministic []Divergence
	Coverage         map[string]int
	// CoverageSeeds is, for each coverage marker, how many runs reached it
	// at least once: sums hide thin coverage (531 torn writes can be 18%
	// of the seeds).
	CoverageSeeds map[string]int
	NeverHappened []string         // Expect-ed behaviours no seed reached
	States        int              // distinct abstract states the runs reached (Harness.State)
	Progress      map[string]int64 // each progress quantity's highest value in any run (Harness.Progress)
	NilWorlds     []NilWorld       // every run's, by site: Seeds the runs that had it (dst.Or)
	Escapes       []Escape         // every run's stall warnings, by kind and site
	SimTime       time.Duration
	Steps         uint64
	Wall          time.Duration
	Results       []Result // every seed run, in seed order
}

// Escape is a stall warning (Options.StallWarn) the runs of a sweep had
// at one site: Seeds how many runs, First the first of them.
type Escape struct {
	Warning
	Seeds int
	First uint64
}

// OK reports whether the sweep found nothing wrong.
func (r Report) OK() bool {
	return len(r.Failed) == 0 && len(r.Nondeterministic) == 0 && len(r.NeverHappened) == 0
}

// Divergence is a seed whose two runs differed.
type Divergence struct {
	Seed uint64
	// Step is roughly where the runs diverged (to the nearest checkpoint).
	Step uint64
	A, B string // each run's outcome
	// At is where they first differed, to the step, when the seed's runs
	// were rerun recording every step and two of them differed: the step,
	// and in each run the goroutine it ran and the code that ran just
	// before it (one goroutine, from the site it resumed at to the site it
	// handed off at). Empty if the reruns all agreed.
	At string
}

func (d Divergence) String() string {
	at := ""
	if d.At != "" {
		at = "\n" + d.At
	}
	return fmt.Sprintf("seed %d is nondeterministic: runs diverged by step ~%d (%s vs %s). Something outside the World decides behaviour: a raw goroutine, time.Now, math/rand, map iteration order, or a pointer used as a key.%s", d.Seed, d.Step, d.A, d.B, at)
}

// pinpoint reruns a nondeterministic path recording every step, up to
// tries times, and describes the first step where two of the runs
// differ ("" if they all agreed).
func pinpoint(p Path, opts Options, setup func(h *Harness), tries int) string {
	opts.recordSteps = true
	first := runPath(p, opts, setup, nil)
	for range tries - 1 {
		r := runPath(p, opts, setup, nil)
		if r.Fingerprint != first.Fingerprint || outcome(r) != outcome(first) {
			return firstDifference(first.stepLog, r.stepLog)
		}
	}
	return ""
}

// firstDifference describes the first step at which two step logs differ.
func firstDifference(a, b []sched.StepRecord) string {
	n := min(len(a), len(b))
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	if i == n {
		return fmt.Sprintf("  the runs agree for %d steps; one then ends (%d vs %d steps)", n, len(a), len(b))
	}
	side := func(name string, l []sched.StepRecord) string {
		r := l[i]
		prev := "the run's start"
		if i > 0 {
			prev = fmt.Sprintf("%s, from %s to %s", l[i-1].Task, siteOr(l[i-1].Resume), siteOr(r.Handoff))
		}
		return fmt.Sprintf("    run %s at %v: ran %s (resuming at %s); before it: %s", name, r.Now, r.Task, siteOr(r.Resume), prev)
	}
	var what []string
	if a[i].Hash != b[i].Hash {
		what = append(what, "the scheduling decisions")
	}
	if a[i].Task != b[i].Task || a[i].Resume != b[i].Resume || a[i].Handoff != b[i].Handoff {
		what = append(what, "the code that ran")
	}
	if a[i].Streams != b[i].Streams {
		what = append(what, "the random draws")
	}
	if a[i].Now != b[i].Now {
		what = append(what, "the time")
	}
	return fmt.Sprintf("  first difference at step %d, in %s (the code just before it decided something the seed didn't):\n%s\n%s", i+1, strings.Join(what, ", "), side("A", a), side("B", b))
}

func siteOr(site uint64) string {
	if n := sched.SiteName(site); n != "" {
		return n
	}
	return fmt.Sprintf("site %x", site)
}

func outcome(r Result) string {
	if r.Err == nil {
		return "pass"
	}
	return "fail: " + strings.SplitN(r.Err.Error(), "\n", 2)[0]
}

func compare(a, b Result) *Divergence {
	if a.Fingerprint == b.Fingerprint && outcome(a) == outcome(b) {
		return nil
	}
	d := &Divergence{Seed: a.Seed, A: outcome(a), B: outcome(b)}
	n := min(len(a.Checkpoints), len(b.Checkpoints))
	for i := 0; i < n; i++ {
		if a.Checkpoints[i] != b.Checkpoints[i] {
			d.Step = uint64(i+1) * 1000
			return d
		}
	}
	d.Step = uint64(n) * 1000
	return d
}

// Sweep runs the seeds and returns the report.
func Sweep(opts Options, setup func(h *Harness)) Report {
	opts.defaults()
	start := time.Now()
	paths := make([]Path, opts.Seeds)
	for i := range paths {
		paths[i] = Path{Seed: opts.FirstSeed + uint64(i)}
	}
	results, divs := runAll(paths, opts, setup, opts.DeterminismChecks)
	rep := aggregate(opts, results, divs)
	rep.Wall = time.Since(start)
	return rep
}

// runAll runs paths in parallel (opts.Parallel at once); the first checks
// of them, and every failing one, run twice to check determinism. Without
// KeepGoing it stops starting runs after a failure: those not run have a
// zero Seed.
func runAll(paths []Path, opts Options, setup func(h *Harness), checks int) ([]Result, []*Divergence) {
	results := make([]Result, len(paths))
	divs := make([]*Divergence, len(paths))
	var mu sync.Mutex
	stop := false
	next := 0
	var wg sync.WaitGroup
	for range opts.Parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if next >= len(paths) || stop {
					mu.Unlock()
					return
				}
				i := next
				next++
				mu.Unlock()
				checked := i < checks
				t0 := time.Now()
				r := runPath(paths[i], opts, setup, nil)
				r.Wall = time.Since(t0)
				if r.Err != nil || checked {
					if d := compare(r, runPath(paths[i], opts, setup, nil)); d != nil {
						d.At = pinpoint(paths[i], opts, setup, 4)
						divs[i] = d
					}
				}
				results[i] = r
				if r.Err != nil && !opts.KeepGoing {
					mu.Lock()
					stop = true
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	return results, divs
}

// coverageTable lists each marker with the seeds that reached it (and
// their share of the runs) and the times, summed over seeds.
func coverageTable(rep Report) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(rep.Coverage)) {
		n := rep.CoverageSeeds[k]
		fmt.Fprintf(&b, "\n  %-48s %5d seeds (%5.1f%%) %8d times", k, n, 100*float64(n)/float64(max(rep.Runs, 1)), rep.Coverage[k])
	}
	return b.String()
}

// aggregate builds a Report from runs in order (skipping those not run).
func aggregate(opts Options, results []Result, divs []*Divergence) Report {
	rep := Report{FirstSeed: opts.FirstSeed, Coverage: map[string]int{}, CoverageSeeds: map[string]int{}}
	expect := map[string]bool{}
	states := map[uint64]bool{}
	for i, r := range results {
		if r.Seed == 0 {
			continue // not run (stopped early)
		}
		rep.Runs++
		rep.Results = append(rep.Results, r)
		rep.SimTime += r.SimTime
		rep.Steps += r.Steps
		for _, w := range r.Warnings {
			if i := slices.IndexFunc(rep.Escapes, func(e Escape) bool { return e.Kind == w.Kind && e.Site == w.Site }); i >= 0 {
				rep.Escapes[i].Seeds++
			} else {
				rep.Escapes = append(rep.Escapes, Escape{Warning: w, Seeds: 1, First: r.Seed})
			}
		}
		for _, n := range r.NilWorlds {
			if i := slices.IndexFunc(rep.NilWorlds, func(x NilWorld) bool { return x.Site == n.Site }); i >= 0 {
				rep.NilWorlds[i].Seeds++
				rep.NilWorlds[i].Times += n.Times
			} else {
				rep.NilWorlds = append(rep.NilWorlds, n)
			}
		}
		for k, v := range r.Coverage {
			rep.Coverage[k] += v
			if v > 0 {
				rep.CoverageSeeds[k]++
			}
		}
		for _, e := range r.Expect {
			expect[e] = true
		}
		for k := range r.FirstStates {
			states[k] = true
		}
		for k, v := range r.ProgressMax {
			if rep.Progress == nil {
				rep.Progress = map[string]int64{}
			}
			rep.Progress[k] = max(rep.Progress[k], v)
		}
		if r.Err != nil {
			rep.Failed = append(rep.Failed, r)
		}
		if divs[i] != nil {
			rep.Nondeterministic = append(rep.Nondeterministic, *divs[i])
		}
	}
	slices.SortFunc(rep.NilWorlds, func(a, b NilWorld) int { return strings.Compare(a.Site, b.Site) })
	rep.States = len(states)
	if len(rep.Failed) == 0 {
		for _, e := range slices.Sorted(maps.Keys(expect)) {
			if rep.Coverage[e] == 0 {
				rep.NeverHappened = append(rep.NeverHappened, e)
			}
		}
	}
	return rep
}

// featureList is "\nfeatures: a on, b off", or "" with no features.
// deviceList is the report's line for the test's own devices.
func deviceList(d []string) string {
	if len(d) == 0 {
		return ""
	}
	return "\ndevices: " + strings.Join(d, "; ")
}

func featureList(f map[string]bool) string {
	if len(f) == 0 {
		return ""
	}
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(f)) {
		v := "off"
		if f[k] {
			v = "on"
		}
		parts = append(parts, k+" "+v)
	}
	return "\nfeatures: " + strings.Join(parts, ", ")
}

// seedRecord is one line of -dst.json.
type seedRecord struct {
	Test     string          `json:"test"`
	Call     int             `json:"call"` // which call of Run in the test (0 is the first)
	Seed     uint64          `json:"seed"`
	Trace    string          `json:"trace"` // the run's fingerprint, in hex
	Index    int             `json:"index"` // position in the sweep (0 is the first run)
	Path     string          `json:"path"`
	Failed   bool            `json:"failed"`
	Error    string          `json:"error,omitempty"`
	Steps    uint64          `json:"steps"`
	SimNS    int64           `json:"sim_ns"`
	WallNS   int64           `json:"wall_ns"`
	Coverage map[string]int  `json:"coverage,omitempty"`
	Features map[string]bool `json:"features,omitempty"`
	// NilWorlds are the run's nil-World sites (dst.Or).
	NilWorlds []NilWorld `json:"nil_worlds,omitempty"`
}

// writeJSON appends a line per run of rep to path.
func writeJSON(path, test string, call int, rep Report) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for i, r := range rep.Results {
		rec := seedRecord{Test: test, Call: call, Trace: fmt.Sprintf("%016x", r.Fingerprint), Seed: r.Seed, Index: i, Path: r.Path.String(), Failed: r.Err != nil,
			Steps: r.Steps, SimNS: int64(r.SimTime), WallNS: int64(r.Wall), Coverage: r.Coverage, Features: r.Features, NilWorlds: r.NilWorlds}
		if r.Err != nil {
			rec.Error = strings.SplitN(r.Err.Error(), "\n", 2)[0]
		}
		if err := enc.Encode(rec); err != nil {
			f.Close()
			return err
		}
	}
	return f.Close()
}

var (
	runCallsMu sync.Mutex
	runCalls   = map[testing.TB]int{}
)

// runCall numbers the calls of Run within one execution of a test (a
// rerun with -count, or the child of the replay check, starts again at 0).
func runCall(test testing.TB) int {
	runCallsMu.Lock()
	defer runCallsMu.Unlock()
	n := runCalls[test]
	runCalls[test] = n + 1
	return n
}

// replayInChild runs seed r again in a new process of the test binary and
// checks it plays the same: a seed that replays in one process but not in
// another depends on something outside the World (keys or maps made per
// process, the environment, files), so a reported seed may not reproduce.
func replayInChild(test string, call int, r Result) error {
	dir, err := os.MkdirTemp("", "dsttest-replay-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "seed.jsonl")
	parts := strings.Split(test, "/")
	for i, p := range parts {
		parts[i] = "^" + regexp.QuoteMeta(p) + "$"
	}
	cmd := exec.Command(os.Args[0], "-test.run="+strings.Join(parts, "/"), "-test.count=1",
		"-dst.path="+r.Path.String(), "-dst.json="+out)
	cmd.Env = append(os.Environ(), childEnv+"=1")
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	runErr := cmd.Run() // fails when the seed fails: the record says how
	data, err := os.ReadFile(out)
	if err != nil && runErr == nil && strings.Contains(log.String(), "no tests to run") {
		return nil // Run under a testing.TB that isn't a test of this binary: nothing to rerun
	}
	if err != nil {
		return fmt.Errorf("replaying seed %d in a new process: no record (%v):\n%s", r.Seed, runErr, tail(log.String(), 2000))
	}
	want := fmt.Sprintf("%016x", r.Fingerprint)
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var rec seedRecord
		if json.Unmarshal([]byte(line), &rec) != nil || rec.Call != call || rec.Seed != r.Seed {
			continue
		}
		if rec.Trace != want || rec.Failed != (r.Err != nil) {
			return fmt.Errorf("seed %d plays differently in a new process (trace %s, failed %v; here %s, failed %v): "+
				"the run depends on something outside the World made per process, such as keys or maps built at init, "+
				"the environment or files; a reported seed may not reproduce", r.Seed, rec.Trace, rec.Failed, want, r.Err != nil)
		}
		return nil
	}
	return fmt.Errorf("replaying seed %d in a new process: its record is missing", r.Seed)
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// Run sweeps seeds as a test, failing t for failing seeds, nondeterminism
// and behaviours that never happened. With -dst.seed it runs one seed
// (with -dst.v, printing its event log).
func Run(t testing.TB, opts Options, setup func(h *Harness)) Report {
	t.Helper()
	if *flagSeed != 0 || *flagPath != "" {
		var logf func(string, ...any)
		if *flagVerbose {
			logf = func(format string, args ...any) { fmt.Fprintf(os.Stdout, format+"\n", args...) }
		}
		path := Path{Seed: *flagSeed}
		if *flagPath != "" {
			var err error
			if path, err = ParsePath(*flagPath); err != nil {
				t.Fatalf("%v", err)
			}
		}
		r := RunPath(path, opts, setup, logf)
		if os.Getenv(childEnv) != "" && *flagJSON != "" {
			if err := writeJSON(*flagJSON, t.Name(), runCall(t), Report{FirstSeed: r.Seed, Results: []Result{r}}); err != nil {
				t.Errorf("dsttest: -dst.json: %v", err)
			}
		}
		if len(r.Path.Forks) > 0 && r.Forked < len(r.Path.Forks) {
			t.Logf("path %v: only %d of its %d forks were reached (the code changed since it was found?)", r.Path, r.Forked, len(r.Path.Forks))
		}
		t.Logf("seed %d: %s; %v simulated in %d steps\nfaults: %s\nsettings: %v%s%s", r.Seed, outcome(r), r.SimTime, r.Steps, faultsLine(r.Faults), r.Settings, deviceList(r.Devices), featureList(r.Features))
		for _, w := range nilWorldWarnings(Report{Runs: 1, NilWorlds: r.NilWorlds}) {
			t.Logf("%s", w)
		}
		if r.Err != nil {
			t.Fatalf("seed %d: %v", r.Seed, r.Err)
		}
		return Report{Runs: 1, Coverage: r.Coverage, NilWorlds: r.NilWorlds}
	}
	call := runCall(t)
	if *flagCorpus && os.Getenv(childEnv) == "" {
		replayCorpus(t, t.Name(), opts, setup, *flagSave)
	}
	var rep Report
	rep = sweepOrExplore(opts, setup)
	if *flagSave {
		saveFailures(t, t.Name(), opts, rep)
	}
	if opts.DeterminismChecks >= 0 && *flagXProcess && os.Getenv(childEnv) == "" && len(rep.Results) > 0 {
		check := []Result{rep.Results[0]}
		if len(rep.Failed) > 0 && rep.Failed[0].Seed != check[0].Seed {
			check = append(check, rep.Failed[0])
		}
		for _, r := range check {
			if err := replayInChild(t.Name(), call, r); err != nil {
				t.Errorf("dsttest: %v", err)
			}
		}
	}
	if *flagJSON != "" {
		if err := writeJSON(*flagJSON, t.Name(), call, rep); err != nil {
			t.Errorf("dsttest: -dst.json: %v", err)
		}
	}
	t.Logf("%d seeds from %d: %v simulated in %v (%.0fx), %d steps", rep.Runs, rep.FirstSeed, rep.SimTime.Round(time.Millisecond), rep.Wall.Round(time.Millisecond), float64(rep.SimTime)/float64(max(rep.Wall, 1)), rep.Steps)
	if len(rep.Coverage) > 0 {
		t.Logf("coverage (seeds that reached it, and times summed over seeds):%s", coverageTable(rep))
	}
	if line := statesLine(rep); line != "" {
		t.Logf("%s", line)
	}
	for _, w := range nilWorldWarnings(rep) {
		t.Logf("%s", w)
	}
	for _, e := range rep.Escapes {
		hint := "a blocked goroutine waits in real time: replace the wait with the World's (w.Sleep, a World timer or channel), or -dst.strict fails it"
		if e.Kind == "busy" {
			hint = "a slow step, not an escape; raise BusyAfter on a slow machine"
		}
		t.Logf("warning, in %d seeds (first %d): %v\n%s\n%s", e.Seeds, e.First, e.Warning, hint, e.Stack)
	}
	for i, r := range rep.Failed {
		if i == 3 && !opts.KeepGoing {
			t.Errorf("... and more failing seeds (use KeepGoing to list them all)")
			break
		}
		t.Errorf("seed %d failed: %v\nfaults: %s\nsettings: %v%s%s\ntrace: %016x\nreplay: %s", r.Seed, r.Err, faultsLine(r.Faults), r.Settings, deviceList(r.Devices), featureList(r.Features), r.Fingerprint, replayCommand(t.Name(), r.Path))
	}
	for _, d := range rep.Nondeterministic {
		t.Error(d)
	}
	for _, e := range rep.NeverHappened {
		t.Errorf("no seed ever reached %q: the sweep never tested it", e)
	}
	return rep
}

// IsDeadlock reports whether err is a deadlock report: every goroutine
// blocked, or workload goroutines stuck for good (not merely slow).
func IsDeadlock(err error) bool {
	var d *sched.DeadlockError
	var s *StuckError
	return errors.As(err, &d) || (errors.As(err, &s) && len(s.Stuck) > 0)
}

// newRegistry builds a seed's fault-point registry. With fault.Points not
// enabled, every point is quiet (service outages still fail them), unless
// points.latency is on: then points add latency and never fail, so
// crashes land between a request's steps.
func newRegistry(seed uint64, opts Options, run *faultrun.Run, cover func(string), logf func(string, ...any)) *points.Registry {
	ov := map[string]points.Config{}
	for prefix, p := range opts.Points {
		ov[prefix] = points.Config(p)
	}
	slowOnly := false
	if !opts.Faults.Enables(fault.Points) {
		// E1: points are the registry's until stage 2, which makes them
		// faults of their own and removes this name.
		if run.Call(faults.PointsLatency.Name()) != nil {
			slowOnly, ov = true, nil // latency only: no overrides
		} else {
			ov = map[string]points.Config{"": {}}
		}
	}
	r := points.New(seed, ov)
	r.SlowOnly = slowOnly
	r.Cover, r.Logf = cover, logf
	return r
}

// faultStates are the run's enabled faults, on or off.
func faultStates(run *faultrun.Run) []FaultState {
	var out []FaultState
	for _, e := range run.Entries {
		st := FaultState{Name: e.Fault.Name(), On: e.Inj != nil}
		if st.On {
			st.Settings = e.Inj.Summary()
		}
		out = append(out, st)
	}
	return out
}
