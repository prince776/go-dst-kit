package dsttest

import (
	"github.com/prince776/go-dst-kit/internal/execution"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/sim"
)

// Point sets a fault point's behaviour for every seed, replacing the
// per-seed draw (see Options.Points). The zero Point never fires.
type Point struct {
	Fail      float64       // chance a call fails without the operation happening
	FailAfter float64       // chance a call fails after the operation happened
	Slow      float64       // chance a call is slowed
	Latency   time.Duration // mean added latency of a slowed call
	Fire      float64       // for Buggify points: chance a call returns true
	// Stop is the chance a call whose operation takes Steps (dst.Step)
	// stops at one of them (Call returns its Errors.Before: the steps
	// before took effect); StopCrash the share of those stops that crash
	// a service host (Harness.Service) too, the caller then waiting for
	// its context. Unless set here, a point's are drawn per seed once one
	// of its calls took a Step.
	Stop, StopCrash float64
}

// ExploreOptions configure guided exploration (Explore; Run and Plants
// with Runs positive). Runs and By are stable; the rest is the
// strategy's tuning, experimental: it may change in any release.
type ExploreOptions struct {
	// Runs is how many guided runs to make: positive makes Run and Plants
	// explore instead of sweeping Seeds (-dst.explore sets it); Explore
	// runs Seeds when it is 0.
	Runs int
	// By is what guided runs steer by: "markers" (Sometimes and Mark), "order"
	// (pairs of markers in the order runs first reached them), "pairs"
	// (interleaving pairs: the code sites where one goroutine handed off
	// and the next resumed), "states" (abstract states: Harness.State) and
	// "progress" (high-water marks: Harness.Progress). Default all five
	// (-dst.exploreby).
	// Experimental: may change in a minor release.
	By []string
	// Fresh is the share of guided runs that are fresh seeds (default
	// 0.5). Experimental.
	Fresh float64
	// Strike is the share of forks that strike (Fork.Strike: a fault
	// injected just after the fork); default 0.5, negative for none.
	// Experimental.
	Strike float64
	// Budget caps the runs forked from one feature (default max(8,
	// runs/10)); RootBudget caps the forks of one root seed that find
	// nothing new (default 8); Batch is the generation size (default 32;
	// fixed, so an exploration replays on any machine). Experimental.
	Budget, RootBudget, Batch int
}

// Options configure a sweep.
type Options struct {
	// Seeds is the number of seeds to run (default 100; 10 with -short).
	// -dst.seeds overrides it for Run, the test's sweep, and for nothing
	// else ([seed-flags-shape-run]).
	Seeds int
	// FirstSeed is the first seed (default 1); -dst.first overrides it for
	// Run alone, as -dst.seeds does Seeds.
	FirstSeed uint64
	// Faults are the faults the runner injects (default none): built-in
	// ones (package faults) a Mix enables by name, and the test's own
	// (Mix.With). Each fault is off in some seeds, its settings drawn per
	// seed from its declared ranges (swarm testing). DefaultFaults() is a Mix to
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
	// Leaks turns leak detection on for the sweep (experimental;
	// -dst.leaks): every handle a process opens through its World's
	// filesystem or network -- a file, an advisory lock, a connection,
	// a listener, a UDP socket -- is tracked, and a seed fails (kind
	// "leak", a *LeakError) when, at its end, a handle was dropped
	// while still open: nothing reaches it any more, so nobody can ever
	// close it. It is judged at the seed's end and at the end of every
	// process incarnation (exit, kill, crash, power loss, termination),
	// two garbage collections each time, so a leak in an incarnation
	// that later restarts is reported. The report names each one's
	// kind, the name the program gave it, host, incarnation and open
	// site. A handle a goroutine or variable still reaches when its
	// process is killed or crashes is dropped by the crash, not a leak
	// (killed goroutines run no defers), and one still reachable is
	// never a leak, closed or not (LeaksAtExit reports those at a clean
	// exit).
	// Tracking itself never changes the schedule, and the same seed
	// gives the same report. One exception: the judging runs two full
	// garbage collections at each incarnation end that has handles
	// open, and those empty every process-wide sync.Pool, so code whose
	// behaviour depends on the collector (a library's pooled buffers,
	// weak pointers, finalizers, cleanups) can take another path with
	// Leaks on than off. FreshPools (-dst.freshpools) starts each seed
	// with empty pools, which makes a Leaks run repeatable; use dst.Pool
	// in simulated code. A seed whose
	// registry hit its cap (8192 handles at once) says so in its record
	// and the sweep's summary; the cap alone fails nothing.
	Leaks bool
	// LeaksAtExit additionally fails a seed (kind "leak") for handles a
	// process created that were still open when it exited cleanly
	// (-dst.leaksatexit), reachable or not; it implies Leaks. A clean
	// exit is w.Exit(0) or a termination (SIGTERM) that drained; not
	// w.Exit with another code, and not a kill, crash or power loss. A
	// process doesn't exit when its start function returns. An Exit runs
	// no deferred functions, so a handle behind a pending
	// "defer f.Close()" is reported: close before exiting.
	LeaksAtExit bool
	// UseAfterClose records use after close (experimental;
	// -dst.useafterclose), reporting only: it never fails a seed and
	// never changes its Kind or Signature. A call that starts on a
	// handle already closed is recorded with the closing and the using
	// site: by another goroutine (a lifecycle race), or by the same
	// goroutine (a plain bug, or the defer-plus-explicit-Close idiom),
	// counted apart; so is a second
	// Close, from another goroutine or the same one. An operation
	// already blocked in the handle when Close ran is never recorded
	// (the shutdown idiom: closing a listener to stop its Accept, a
	// reader loop ended by its conn's Close). The seed's record has the
	// counts and groups, the sweep's summary lists the counts per kind
	// and the first sites, and -dst.json carries the groups. Known blind
	// spots: a call reached through dst.As or Unwrap skips the hook, and
	// a Close through the unwrapped handle is invisible. Same seed, same
	// record; the run's schedule is unchanged (no collection runs).
	UseAfterClose bool
	// Lockdep turns lock-order-inversion detection on for the sweep
	// (experimental; -dst.lockdep): a seed whose goroutines took two
	// locks in opposite orders fails at its end with a LockOrderError
	// (Kind "lockorder"), a deadlock another schedule could reach. The
	// run itself is unchanged: same seed, same schedule, on or off.
	Lockdep bool
	// LockdepExcuse quiets the cycles Lockdep would otherwise report, for
	// orders an API contract keeps apart (a gate lock, an ownership
	// handoff): see the guide's "Excusing a known-safe cycle". Each entry
	// is the cycle's functions joined by " <-> " (two or more names; a
	// name matches a function exactly or as a suffix at a package
	// boundary, so "mypkg.(*Stream).Read" matches
	// "example.com/mod/mypkg.(*Stream).Read"). Each recorded order
	// records the pair of functions -- where the held lock was taken,
	// where the new one was -- and an entry excuses a cycle only when
	// both functions of every recorded pair of every one of the cycle's
	// orders match one of its names and every name matches a function,
	// so it never hides a different path that takes the same order (a
	// first lock taken by another function is a different path, even
	// when the same function takes the second), nor another cycle the
	// same orders close: the entry must cover every order between the
	// locks the new order can close a cycle through, not only the cycle
	// found. Excused cycles are
	// counted in the sweep's summary ("N excused"), an entry that
	// excused nothing in any seed is reported once as stale (a note, not
	// a failure -- a seed that never reaches the cycle doesn't make the
	// entry stale), and a malformed entry fails the sweep before a seed
	// runs.
	// Detection must be on for an excuse to apply.
	LockdepExcuse []string
	// LockdepMaxOrders is the per-run cap on recorded lock orders
	// (edges; -dst.lockdepmax): 0, the default, is 32768 -- measured
	// at about 330 B an order from a shallow stack and about 500 B from
	// a 40-frame one (about 30 B more with LockdepExcuse), so the
	// bookkeeping is 11 to 17 MB at the cap.
	// Raise it when a sweep's runs take far more distinct orders than
	// that (a seed that reaches the cap says so, in the sweep's note and
	// its own record; the cap alone never fails a seed, but a cycle
	// through the unrecorded orders would be missed). A negative value
	// fails the sweep before a seed runs.
	LockdepMaxOrders int
	// Race turns race detection on for the sweep (experimental;
	// -dst.race): under go test -race, the race detector reports the
	// program's data races in a simulated run as it would in the real
	// program, and none of the simulation's own. It needs a -race build:
	// without one the option is accepted, race detection is off, and the
	// test logs a line saying so. Seeds run in worker processes, where it
	// is on for the whole process; a sweep whose seeds run in the test's
	// own process (-dst.inprocess, a platform without workers) runs
	// without it, the sweep saying so; RunSeed and RunPath run without it
	// silently (they have no test to log to). A replay
	// (-dst.seed, -dst.path) runs in a worker too, and its replay line
	// asks for -race. The run itself is the same run, on or off.
	// Each seed runs twice in its worker: a race pass with no callbacks
	// between steps (Always, State, Progress, the heap check), whose
	// races fail the seed, and an invariant pass as without race
	// detection, whose failures and signals are the seed's. Measured at
	// GORACE's history_size=0, the two passes cost 1.03x to 3.1x the race
	// pass alone, and about 1.8x to 9x a -race run without race detection (a
	// program whose checks run often costs the most: the invariant pass's
	// checks are run, and reported, under the race detector).
	Race bool
	// DeterminismChecks is how many seeds (the first ones) are run twice to
	// check that the system is deterministic; failing seeds always are.
	// Default 5; -1 checks none.
	DeterminismChecks int
	// FreshPools empties the process-wide pools (sync.Pools in
	// libraries) before every seed in a worker, so a seed's schedule
	// doesn't depend on which seeds ran before it in that process
	// (-dst.freshpools). Turn it on when a library's pooled buffers decide
	// how writes are chunked (encoding/json/v2's streaming encoders do)
	// and the determinism checks report seeds whose rerun in a fresh
	// process differs. It costs two GCs per seed, about a millisecond,
	// which can be most of a small seed's time, so it is off by default.
	// Experimental: may change in a minor release.
	FreshPools bool
	// Parallel is how many seeds run at once (-dst.parallel). The default
	// is GOMAXPROCS, but no more workers than fit in a quarter of the
	// machine's memory at 512 MiB each (at least 1): up to 8 on 16 GB,
	// up to 2 on 4 GB. A run capped says so in its summary line.
	Parallel int
	// KeepGoing reports every failing seed instead of stopping after the
	// first few; -dst.keepgoing sets it for Run alone.
	KeepGoing bool
	// Clock bounds the hosts' clocks (see ClockOptions).
	Clock ClockOptions
	// ExactTime keeps simulated time exact: goroutines' work takes none,
	// and a dst.Work its typical time.
	// In half the seeds the clock otherwise moves a little while they
	// work, as it does in production, so a deadline can pass between two
	// steps, and a Sleep of 100ms may be measured as 100.02ms. Set it for
	// a test that asserts exact times; better, let the test accept a
	// later one. Two things take time all the same, or a loop that waits
	// for it would never end: polling (64 reads of
	// atomics or a w.Yield with nothing else to run, 100,000 reads of the
	// clock in one step), and each step once goroutines could run for
	// 100,000 steps on end.
	ExactTime bool
	// Points overrides fault points by name prefix, the longest matching
	// prefix winning: {"objstore.": {}} silences the objstore points,
	// {"objstore.put": {FailAfter: 0.1}} makes 10% of puts lose their
	// reply. Points no prefix matches keep their per-seed draw: quiet in a
	// third of seeds, else failing 0.1% to 20% of calls (a random share of
	// those after acting), sometimes slowed by 1ms to 1s. They apply with
	// fault.Points enabled; set with points.latency alone (which only
	// slows points), every seed fails saying so.
	Points map[string]Point
	// Features pins workload features (Harness.Feature) on or off for
	// every seed; the others are drawn per seed. The key "*" pins every
	// feature not named: a sweep of the fixed, original workload.
	Features map[string]bool
	// Explore configures guided exploration: Run explores instead of
	// sweeping when Explore.Runs is positive (or -dst.explore is set), as
	// do Explore and Plants (see ExploreOptions).
	Explore ExploreOptions
	// recordPairs makes runs record interleaving pairs (set by Explore).
	recordPairs bool
	// recordSteps makes runs record every step (Result.stepLog), to locate
	// a divergence (pinpoint).
	recordSteps bool
	// links makes a recording run keep the I/O links (Result.links): the
	// bundle rerun's, which writes links.tsv.gz. It changes no decision
	// ([links-no-schedule-change]); a run that records no steps ignores it.
	links bool
	// noLinks turns the links off in the bundle rerun (a test's check that
	// they move nothing, and the retry when a rerun with them differs).
	noLinks bool
	// breakAt stops the run at the start of that step, calling onBreak
	// (default runtime.Breakpoint) on the task taking it, with the
	// watchdog and stall warnings off: a debugger's pause isn't an escape
	// (-dst.breakat).
	breakAt uint64
	onBreak func()
	// debug is what -dst.breakat asked for (debugWhere's Asked, Resolved).
	debug *debugAsk
	// atStep stops the run at the start of that step and fills atOut with
	// the cluster's state there ([at-is-the-step], -dst.at); atCheck holds
	// the bundle's hashes there, for [at-detects-drift]. The run isn't
	// failed.
	atStep  uint64
	atCheck *atCheck
	atOut   *bundle.At
	// watchdog replaces the scheduler's (tests only; zero: its default).
	watchdog time.Duration
	// envBudget stops the run once this much wall time has passed (between
	// steps), and caps the watchdog at it: the environment capture's
	// replay (DSTTEST_ENVBUDGET), which wants the names, not the run's end.
	envBudget time.Duration
	// testName is the test's name, for T.Name ("" for RunSeed and
	// RunPath).
	testName string
	// call is which call of Run, Sweep, Explore or Plants in the test this
	// is, from 1 (calls.go): a bundle's directory, its manifest and its
	// replay line name it.
	call int
	// inProcess makes a runner run in this process (the kit's tests of
	// other things that chain sweeps: see runner).
	inProcess bool
	// callLog keeps Result.CallLog in every run (dst why's): a sweep's
	// results leave it out unless the run records its events, since a
	// lossy link fires per-call faults thousands of times.
	callLog bool
	// runnableFrom..runnableTo: with recordSteps, the steps whose records
	// list every goroutine that could take them (dst why's swaps).
	runnableFrom, runnableTo uint64
	// heapLimit is how far a run's memory in use may grow while it runs
	// ([heap-limit]); 0: no check. The runner sets it on the copy it runs.
	heapLimit uint64
	// replayOf is the number of the Run call whose replay is writing its
	// bundle (0: none).
	replayOf int
	// racePass makes the run a seed's race pass (race detection, in a
	// worker: raceverdict.go): no callbacks between steps (Always, State,
	// Progress, the heap check).
	racePass bool
	// budget replaces the workers' budget (tests only).
	budget *execution.Budget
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

// ClockOptions bound the hosts' clocks. Each host's clock starts
// within MaxOffset of true time and runs at a rate within MaxDrift of 1,
// drawn per host and seed (a quarter of the draws sit exactly at a
// bound); it keeps going across restarts. The test's host, and with it
// every invariant, uses true time.
//
// The defaults are close to NTP-synced servers: 10ms and 100ppm. Set
// MaxDrift to the bound your protocol assumes to test right up to it.
type ClockOptions struct {
	MaxOffset    time.Duration
	MaxDrift     float64
	Synchronized bool // every host reads true time
}

func (o *Options) defaults() {
	if o.Seeds == 0 {
		o.Seeds = 100
		if testing.Testing() && testing.Short() {
			o.Seeds = 10
		}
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
	if *flagFreshPools {
		o.FreshPools = true
	}
	if *flagExplore > 0 {
		o.Explore.Runs = *flagExplore
	}
	e := &o.Explore
	if e.Strike == 0 {
		e.Strike = 0.5
	}
	if e.RootBudget == 0 {
		e.RootBudget = 8
	}
	if e.Fresh == 0 {
		e.Fresh = 0.5
	}
	if e.Budget == 0 {
		e.Budget = max(8, max(e.Runs, o.Seeds)/10)
	}
	if e.Batch == 0 {
		e.Batch = 32
	}
	if *flagExploreBy != "" {
		e.By = strings.Split(*flagExploreBy, ",")
	}
	e.By = slices.DeleteFunc(slices.Clone(e.By), func(k string) bool { return k == "" })
	if len(e.By) == 0 {
		e.By = []string{"markers", "order", "pairs", "states", "progress"}
	}
	if o.Parallel == 0 {
		o.Parallel, _ = defaultParallel()
	}
	if *flagParallel > 0 {
		o.Parallel = *flagParallel
	}
}

// runFlags applies the sweep flags, -dst.seeds, -dst.first and
// -dst.keepgoing, to the options of Run, the test's sweep. Sweep, Explore
// and Plants run their options as written: a test that judges a report
// itself (a planted bug, a measurement, a wait in real time) means the
// numbers it set ([seed-flags-shape-run]).
func (o *Options) runFlags() {
	if *flagSeeds > 0 {
		o.Seeds = *flagSeeds
	}
	if *flagFirst != "" {
		o.FirstSeed = firstSeedFlag()
	}
	if *flagKeep {
		o.KeepGoing = true
	}
}

// keptOwnSeeds tells t, once, that a sweep flag is set but this sweep (a
// Sweep, Explore or Plants: what) runs its own numbers, so a test whose
// sweep that is can see why the flag didn't reach it; and the same for
// -dst.seed and -dst.path, which replay through Run alone.
func keptOwnSeeds(t testing.TB, what string, o Options) {
	sweepFlags := *flagSeeds > 0 || *flagFirst != "" || *flagKeep
	if !sweepFlags && *flagSeed == 0 && *flagPath == "" {
		return
	}
	o.defaults()
	t.Helper()
	if sweepFlags {
		t.Logf("dsttest: this %s kept its own %d seeds from %d (keep going: %v): -dst.seeds, -dst.first and -dst.keepgoing shape Run, the test's sweep, only", what, o.Seeds, o.FirstSeed, o.KeepGoing)
		return
	}
	t.Logf("dsttest: this %s ran its own %d seeds from %d: -dst.seed and -dst.path replay a path through Run only (dsttest.RunPath replays one in code)", what, o.Seeds, o.FirstSeed)
}

// defaultParallel is the worker count when none is set: GOMAXPROCS, or
// fewer where the machine's memory doesn't hold that many workers
// ([default-workers]); capped says memory set it.
func defaultParallel() (n int, capped bool) {
	return execution.DefaultWorkers(execution.PhysicalMemory(), runtime.GOMAXPROCS(0))
}
