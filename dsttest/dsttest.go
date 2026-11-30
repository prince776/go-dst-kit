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
// starts never finds another phase first. During the fault phase the runner crashes and
// restarts machines, pauses them, partitions the network and lets disks
// lose unsynced data, at rates chosen per seed (swarm testing: some seeds turn whole
// fault classes off). During the recovery phase every machine is back and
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
//   - [recovery-phase] After the fault phase, every machine is running and
//     the network is whole until the run ends.
//   - [workload-never-sees-setup] A goroutine setup starts (h.Go, a
//     machine), whenever it first runs, reads Faulty until the fault phase
//     ends: a loop `for h.Phase() == dsttest.Faulty` always does the
//     work.
//   - [io-power-loss-restarts] A machine that loses power inside an I/O
//     call during the fault phase is restarted after a downtime drawn like
//     a crash's (Swarm.Downtime, from a stream of its own), unless it is
//     already back up, as a supervisor would; it doesn't stay down for the
//     rest of the phase.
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
//   - [never-crash] The runner never crashes a NeverCrash machine.
//   - [fresh-seeds] -dst.first=random starts each sweep from a new seed,
//     and -dst.first=N from N.
//   - [skew-explores] Machine clocks stay within the Clock bounds; fast,
//     slow and at-bound clocks all occur.
//   - [pauses-explore] With Pause faults the runner pauses machines and
//     resumes every one by the recovery phase.
//   - [points-only-in-fault-phase] Fault points fail and Buggify points
//     fire only during the fault phase, and never with Faults.Points and
//     Faults.Services off.
//   - [outages-explore] With Services faults the runner takes whole
//     services down: every point of the service fails together.
//   - [fault-classes-independent] Turning on pauses, outages, fault
//     points, losses or mass restarts leaves the times of each seed's
//     crashes and partitions as they were.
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
//   - [faults-marked] Every fault the nemesis injects is a Sometimes
//     marker ("fault: a machine crashed", "... was lost for good", "...
//     paused", "fault: the network partitioned"): coverage, and anchors
//     for forks just after a fault (with a strike, a second fault).
//   - [machine-disk-stalls] Machine.DiskStalls lists every stall of each
//     of the machine's disks, overlapping ones merged and a power loss
//     ending one, as Pauses lists pauses: what a bounded-time check
//     allows for.
//   - [fork-strike-prefix] A fork that strikes replays its parent's run up
//     to the fork exactly, as any fork does: the nemesis learns of the
//     fork when it is applied (it is woken), and doesn't poll for it.
//   - [fault-event-drop] The nemesis numbers its fault events (each fault
//     class's turn, and each strike, in firing order) and leaves out the
//     effects of those a path's Drop lists, and nothing else of its own:
//     every other fault event fires at the same time, with the same
//     number and class, and a dropped one keeps its turn and its draws; so
//     the run is the same up to the first dropped event and differs after
//     it only through the system's response. A path without Drop (or one
//     dropping events that never fire) runs exactly as before. (Switching
//     a class off in Faults removes its turns, scheduling steps, so it
//     moves the rest of the run; dropping its events doesn't.)
//     Result.FaultLog lists the events that injected a fault, with the
//     numbers, classes and times the event log shows.
//   - [fork-strike] A fork that strikes (Fork.Strike) gets one fault of a
//     class its seed has on within strikePoll of the fork, during the fault
//     phase; a strike fork applied after the fault phase injects nothing
//     and leaves the recovery phase its length; a path without strikes
//     runs exactly as before, and a strike survives the path's text form.
//   - [explore-known-failures] A guided run that fails the way an earlier
//     run did (by Signature) closes its root, so forks don't keep
//     re-finding a bug decided before their fork point.
//   - [explore-spreads] Exploration mixes fresh seeds (half by default)
//     with forks, and doesn't dig into one root seed for long: forks of a
//     root that find nothing new are capped (ExploreRootBudget), and a
//     feature's carriers come from distinct roots.
//   - [gray-explores] With Gray faults, across seeds: slow links, lossy
//     links losing segments, connections reset at a heal, slow machines
//     stalling, and slow disks all occur; none of the stalls, losses or
//     resets happen after the fault phase.
//   - [timeline-is-faithful] A machine's Downtime and Pauses, and a pair's
//     Cut, are exactly the crashes and kills to their restarts, the pauses
//     to their resumes (or the crash that ended them), and the blocks to
//     their heal, at the true times they happened; no machine runs inside
//     one of its Down or Pause intervals.
//   - [gray-mild] In about a third of the Gray seeds (Swarm.MildGray),
//     only one or two of the gray kinds that would be on (slow links,
//     lossy links, resets at heal, slow machines, slow disks, UDP
//     blackholes) stay on, and the rest are off; every other field, and
//     every field of the other seeds, is what the seed draws without it.
//   - [disk-holes] With Disk, about two thirds of the seeds draw a chance
//     (Swarm.DiskHoleProb) that a crash writes a file back out of order,
//     page by page, whether the disk is ordered or not; without Disk it is
//     zero; every other field is what the seed draws without it.
//   - [disk-dirs-unordered] With Disk, about half the seeds whose disk
//     isn't ordered draw Swarm.DiskUnorderedDirs: a crash may keep a
//     directory change and drop an earlier one, per name in order
//     (simfs's UnorderedDirs); an ordered disk, or a seed without Disk,
//     never does; every other field is what the seed draws without it.
//   - [disk-meta-errors] With DiskErrors, about two thirds of the seeds
//     draw each of the error rates of directory operations
//     (Swarm.MetaErrProb, up to 0.5%), of creates and links finding no
//     space (MetaNoSpaceProb, up to 0.5%), of directory fsyncs
//     (DirSyncErrProb, up to 5%) and of closes (CloseErrProb, up to
//     0.5%); without DiskErrors they are zero; every other field is what
//     the seed draws without them.
//   - [gray-disk-stalls] With Gray, about half the seeds stall disks: a
//     share of the machines (Swarm.DiskStallShare, up to all) has a disk
//     that now and then stops answering (every DiskStallEvery on average,
//     a quarter to all of the fault phase), each stall up to
//     DiskStallMax (the fault phase, at most 30s; log-uniform from a tenth
//     of it, at most 100ms) and ending by the end of the fault phase;
//     every other field is what the seed draws without them, and nothing
//     stalls without Gray.
//   - [disk-error-latency] With DiskErrors, every seed draws how long a
//     failing disk operation takes: an injected EIO 1ms to 1s
//     (Swarm.EIOLatency, log-uniform), an ENOSPC 10µs (NoSpaceLatency);
//     without DiskErrors both are zero; every other field is what the
//     seed draws without them.
//   - [corrupt-class] With Faults.Corrupt, every seed corrupts files
//     silently every Swarm.CorruptEvery on average (1/4 to 1x of the
//     fault phase), on crashable machines, during the fault phase only,
//     telling Harness.OnCorrupt each time; without it nothing is
//     corrupted; every other field is what the seed draws without it.
//   - [gray-udp] With Gray faults, across seeds, lossy links lose datagrams
//     and some links drop all UDP while TCP flows; neither happens after
//     the fault phase, nor without Gray.
//   - [losses-are-final] A lost machine never boots again, even when a
//     restart was already scheduled; the runner loses only machines the
//     test's OnLoss accepts at that moment, and reports each loss once.
//     With Faults.Loss and no OnLoss, the seed fails.
//   - [boots-are-no-ones-work] A machine restarted from a workload
//     goroutine doesn't count as that goroutine's work.
//   - [kill-keeps-schedule] Turning Kill on changes which crashes keep the
//     page cache, not when crashes happen or to which machine; Kill alone
//     only kills; and a killed machine finds everything it wrote.
//   - [goroutines-are-the-live-ones] A machine's Goroutines are exactly
//     its current incarnation's goroutines that haven't returned: a
//     returned one isn't listed, a parked one is, a crashed incarnation's
//     aren't after a restart, and another machine's never are.
//   - [worlds-not-finds-strays] WorldsNot reports every *dst.World in
//     v's graph that isn't w, with its path, wherever it sits: behind a
//     pointer, an interface, an unexported field, in an array, a slice,
//     a map's key or value; it reports none that is w, none inside
//     the World's own types (package dst's), and it ends on cycles.
//   - [mass-restart] With Faults.MassRestart, across seeds: each mass
//     restart has at least ⌈Swarm.MassRestartShare·k⌉ of the k crashable
//     machines (not NeverCrash, not lost) down at some instant within
//     Swarm.MassRestartSpread of its start, and every one comes back;
//     it takes no NeverCrash machine, and no machine goes down in the
//     recovery phase; every machine an event takes down is killed with
//     Faults.Kill alone and loses power without it. Without the fault none
//     happens, and the four MassRestart fields are zero; every other
//     Swarm field is what the seed draws without it.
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
	"math"
	"math/bits"
	"math/rand/v2"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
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
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/points"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

var (
	flagSeed     = flag.Uint64("dst.seed", 0, "run only this seed")
	flagPath     = flag.String("dst.path", "", `run only this path (a seed with forks, as failures print it: 17/"marker"#2:99)`)
	flagSeeds    = flag.Int("dst.seeds", 0, "number of seeds to sweep (overrides Options.Seeds)")
	flagFirst    = flag.String("dst.first", "", `first seed of the sweep: a number, or "random" for a fresh one (printed)`)
	flagVerbose  = flag.Bool("dst.v", false, "print the event log (with -dst.seed)")
	flagParallel = flag.Int("dst.parallel", 0, "seeds run at once (default GOMAXPROCS)")
	flagKeep     = flag.Bool("dst.keepgoing", false, "sweep every seed, not stopping at the first failures (Options.KeepGoing)")
	flagJSON     = flag.String("dst.json", "", "append one JSON line per seed run to this file (for tools such as dstbench)")
	flagXProcess = flag.Bool("dst.xprocess", true, "rerun a seed in a new process of the test binary and check it replays the same")
)

// childEnv marks a test binary run by the cross-process replay check.
const childEnv = "DSTTEST_REPLAY_CHILD"

// Faults selects the fault classes the runner may inject. Rates are drawn
// per seed.
type Faults struct {
	Crash     bool // crash and restart machines (power loss: unsynced data may be lost)
	Partition bool // partition the network, symmetrically or one way
	Disk      bool // torn writes and power loss inside I/O calls
	Network   bool // connection resets, latency spikes, datagram loss and duplication
	Pause     bool // pause machines without crashing them (GC pauses, VM stalls)
	Points    bool // fault points (dst.Inject) and Buggify points fire
	Services  bool // service outages: every point of a service fails for a while
	// Gray is gray failure: components that are slow or flaky rather than
	// down. Some links are slow (added latency) or lossy (lost segments,
	// retransmitted after a timeout: the stream stalls); a partition's heal
	// may reset the connections that crossed it (a middlebox that forgot
	// them); some machines are slow (their goroutines keep stalling for
	// short spells, a starved CPU); some disks are slow (fsync many times
	// slower). Slow links and disks are properties of a run, so they stay
	// in the recovery phase; losses, resets and stalls stop there.
	Gray bool
	// Kill kills machines' processes (kill -9, a panic, the OOM killer)
	// and restarts them: like Crash, but the host stays up, so the disk
	// keeps everything written, synced or not (a later power loss may
	// still lose what wasn't synced). With Crash too, each crash is a kill
	// or a power loss, by a share drawn per seed (some seeds all one or
	// the other); when crashes happen doesn't change.
	Kill bool
	// Loss loses machines for good: one crashes and never restarts, with
	// its disk (a dead server, replaced by a new one). The test says which
	// machines may be lost and what happens then with Harness.OnLoss.
	Loss bool
	// DiskErrors are the errors disks return: a disk fills up and stays
	// full until the faults stop (writes that don't fit fail with ENOSPC;
	// freeing space makes room again), and fsyncs, writes and reads fail
	// with EIO, a failed fsync losing the file's unsynced writes for good
	// though the next fsync succeeds, as on Linux (docs/fault-model.md).
	// Directory operations (create, mkdir, link, rename, remove, stat,
	// readdir), directory fsyncs and closes fail too, doing nothing (a
	// failed close closes the file anyway), and a create or link may find
	// no space (ENOSPC) with bytes free ([disk-meta-errors]).
	// Machines marked NeverCrash are spared.
	DiskErrors bool
	// MassRestart takes most of the machines down at once, now and then,
	// and brings each back after its own downtime: a power event (all
	// within an instant), or a fast rolling deploy or a cluster-wide
	// restart (spread over up to 10s). Lost and NeverCrash machines are
	// spared. Each event is one kind: kills (the host stays up) with
	// Faults.Kill, power loss with Faults.Crash, and with both, kills by
	// Swarm.KillShare; with neither, power loss. Not in AllFaults, so
	// existing sweeps keep their seeds.
	MassRestart bool
	// Corrupt corrupts files silently, now and then during the fault
	// phase: a byte flips (bit rot), or a page holds another page's
	// content (a write that landed at the wrong offset), on disk and in
	// what reads see, with no error. Only for systems that check their
	// data (checksums), and whose test knows what was corrupted
	// (Harness.OnCorrupt): a corrupt record may then fail a request or
	// stop a process, but must not pass as good data. Not in AllFaults,
	// so existing sweeps keep their seeds ([corrupt-class]).
	Corrupt bool
}

// Corruption is a silent corruption the runner made (Faults.Corrupt): the
// file, as its machine names it; the kind ("bit flip" or "misdirected
// write"); the offset changed and the bytes changed; for a misdirected
// write, From, the offset of the page whose content now sits at Off.
type Corruption struct {
	File      string
	Kind      string
	Off, From int64
	Size      int
}

// AllFaults enables every fault class but Loss, which only a system that
// replaces lost machines can take (see Harness.OnLoss). Gray failure is
// in: a correct system's timeouts must outlast its slowest path, and slow
// links and disks stay slow in the recovery phase.
var AllFaults = Faults{Crash: true, Partition: true, Disk: true, Network: true, Pause: true, Points: true, Services: true, Gray: true, DiskErrors: true}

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
	// Faults are the fault classes to inject (default none).
	Faults Faults
	// FaultPhase is how long faults are injected, in simulated time
	// (default 10s). RecoveryPhase follows, with no faults (default 10s).
	FaultPhase, RecoveryPhase time.Duration
	// MaxSteps bounds each run (default 10 million).
	MaxSteps uint64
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
	// drawn per seed, see Swarm.Start).
	Start time.Time
	// Network makes the run's network (default DefaultNetwork): a test's
	// own device, or a wrapper of ours (package device).
	Network func(env device.NetEnv) device.Network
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
	canLose    func(*Machine) bool // OnLoss
	onCorrupt  func(*Machine, Corruption)
	lost       func(*Machine)
	onPanic    func(v any) bool // OnPanic
	swarm      Swarm
	phase      Phase
	machines   []*Machine
	cuts       map[[2]string][]device.Span // Block's, until Heal (for a network that doesn't report its own)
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

// Machine is a simulated machine (a process) the runner may crash,
// restart and partition.
type Machine struct {
	m          *simworld.Machine
	h          *Harness
	neverCrash bool
	lost       bool
	slow       bool // Gray: keeps stalling during the fault phase
	mounts     []string
	disk       func(env device.Env) device.Disk            // WithDisk
	mountDisks map[string]func(env device.Env) device.Disk // WithMount
}

// MachineOption configures a machine.
type MachineOption func(*Machine)

// NeverCrash exempts a machine from the runner's crashes: the nemesis never
// crashes it and its disk never loses power inside an I/O call. It can
// still be partitioned, and the test can still crash it with m.Crash.
var NeverCrash MachineOption = func(m *Machine) { m.neverCrash = true }

// Mount gives the machine a second disk (or a third, ...) at dir of its
// tree, like a server with its WAL on a disk of its own: every name at
// or under dir is on that disk. It has the machine's disk options (the
// seed's faults, and a slow disk's latency) but its own random streams,
// so it crashes, fills and stalls on its own ([mounts]). A rename or link
// between the disks fails with EXDEV.
func Mount(dir string) MachineOption {
	return func(m *Machine) { m.mounts = append(m.mounts, dir) }
}

// WithDisk gives the machine a root disk of the test's own (package
// device) instead of DefaultDisk: newDisk makes it, once, before the
// machine boots. It keeps its contents across restarts, as ours does.
func WithDisk(newDisk func(env device.Env) device.Disk) MachineOption {
	return func(m *Machine) { m.disk = newDisk }
}

// WithMount is Mount with a disk of the test's own: newDisk makes the
// disk mounted at dir. The machine's root disk must be a device.Mounter
// (DefaultDisk is).
func WithMount(dir string, newDisk func(env device.Env) device.Disk) MachineOption {
	return func(m *Machine) {
		m.mounts = append(m.mounts, dir)
		if m.mountDisks == nil {
			m.mountDisks = map[string]func(env device.Env) device.Disk{}
		}
		m.mountDisks[path.Clean(dir)] = newDisk
	}
}

// DefaultDisk is the disk dsttest gives a machine: a simdisk with this
// seed's draws (Faults.Disk, DiskErrors, Gray and the rest, a slow disk's
// latency, none of the crash faults under NeverCrash). env must be the
// one dsttest gave WithDisk's or WithMount's function, for a wrapper
// that adds to ours.
func DefaultDisk(env device.Env) device.Disk {
	e, ok := env.(*devenv.Env)
	if !ok {
		panic("dsttest: DefaultDisk needs the device.Env dsttest gave")
	}
	return simdisk.New(e, e.Defaults.(simdisk.Options))
}

// DefaultNetwork is the network dsttest gives a run: a simnet with this
// seed's draws (Faults.Network, Partition, Gray). env must be the one
// dsttest gave Options.Network, for a wrapper that adds to ours.
func DefaultNetwork(env device.NetEnv) device.Network {
	e, ok := env.(*devenv.NetEnv)
	if !ok {
		panic("dsttest: DefaultNetwork needs the device.NetEnv dsttest gave")
	}
	return simnet.New(e, e.Defaults.(simnet.Options))
}

// Machine adds a machine running start (again after each restart), and
// boots it. Its network address is its name ("db1:8080").
func (h *Harness) Machine(name string, start func(w *dst.World), opts ...MachineOption) *Machine {
	nilFunc(start == nil, "Harness.Machine("+strconv.Quote(name)+")")
	m := &Machine{h: h}
	for _, o := range opts {
		o(m)
	}
	disk := h.swarm.disk()
	if m.neverCrash {
		disk.IOCrashProb, disk.SyncErrProb, disk.WriteErrProb, disk.ReadErrProb = 0, 0, 0, 0
		disk.MetaErrProb, disk.MetaNoSpaceProb, disk.DirSyncErrProb, disk.CloseErrProb = 0, 0, 0, 0
	}
	// Gray: whether this machine, and its disk, are slow (configuration,
	// drawn per machine: kept at a fork).
	if sw := h.swarm; sw.SlowDiskShare > 0 || sw.SlowMachineShare > 0 {
		r := h.sim.S.ConfigRand("gray/" + name)
		if r.Float64() < sw.SlowDiskShare {
			disk.SyncLatency = time.Duration(float64(max(disk.SyncLatency, time.Millisecond)) * sw.SlowDiskFactor)
			h.Sometimes("a machine has a slow disk")
		}
		m.slow = r.Float64() < sw.SlowMachineShare
	}
	mo := simworld.MachineOptions{Disk: disk, Clock: h.drawClock(name)}
	if len(m.mounts) > 0 {
		mo.Mounts = map[string]simdisk.Options{}
		for _, dir := range m.mounts {
			mo.Mounts[dir] = disk
		}
	}
	if m.disk != nil || m.mountDisks != nil {
		mo.NewDisk = func(env *devenv.Env) device.Disk {
			newDisk := m.disk
			if env.Mount() != "" {
				newDisk = m.mountDisks[env.Mount()]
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
	h.machines = append(h.machines, m)
	sm.Boot()
	return m
}

// restartAfterPowerLoss restarts m, which lost power inside an I/O call,
// after a downtime drawn like a crash's ([io-power-loss-restarts]): a
// supervisor brings it back, as the nemesis does after its own crashes.
// Only in the fault phase (the runner restarts every machine when it
// ends), and only if m is still down from this loss when the time comes.
// The downtimes come from a stream of their own.
func (h *Harness) restartAfterPowerLoss(m *Machine) {
	if h.Phase() != Faulty {
		return
	}
	if h.ioLossRand == nil {
		h.ioLossRand = h.sim.S.Rand("nemesis/ioloss")
	}
	down := time.Duration(h.ioLossRand.ExpFloat64() * float64(h.swarm.Downtime))
	inc := m.m.M.Incarnation
	h.Logf("nemesis: %s lost power inside an I/O call; restart in %v", m.Name(), down)
	h.Sometimes("fault: a machine lost power inside an I/O call")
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
func (h *Harness) machineOf(sm *sched.Machine) *Machine {
	for _, m := range h.machines {
		if m.m.M == sm {
			return m
		}
	}
	return nil
}

// faultSet is a Faults as a device.FaultSet: its true fields, by name.
func faultSet(f Faults) device.FaultSet {
	c := devenv.Classes{}
	v := reflect.ValueOf(f)
	for i := range v.NumField() {
		if v.Field(i).Kind() == reflect.Bool && v.Field(i).Bool() {
			c[v.Type().Field(i).Name] = true
		}
	}
	return c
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
func (m *Machine) Clock() (offset time.Duration, rate float64) {
	c := m.m.M.Clock()
	return c.Offset, c.Rate
}

// Name is the machine's name (its network host).
func (m *Machine) Name() string { return m.m.Name }

// World is the machine's World.
func (m *Machine) World() *dst.World { return m.m.World }

// Dead reports whether the machine is crashed.
func (m *Machine) Dead() bool { return m.m.Dead() }

// Crash crashes the machine now.
func (m *Machine) Crash() {
	if !m.m.Dead() {
		m.h.Sometimes("machine crashed")
		m.m.Crash()
	}
}

// Kill kills the machine's process now: like Crash, but its host stays
// up, so its disk keeps everything written (synced or not).
func (m *Machine) Kill() {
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
func (m *Machine) Goroutines() []string { return m.m.M.Live() }

// Waiting is Goroutines with what each parked one waits for ("name: chan
// recv", "name: sleep until 12.5s"; one that can run is its name alone):
// for a liveness check's report, where the question is what a stuck
// machine is blocked on.
func (m *Machine) Waiting() []string { return m.m.M.Waiting() }

// Killed reports whether the machine's last crash was a kill (its disk
// kept everything written) rather than a power loss. A machine's start
// function reads it at boot to judge what must have survived.
func (m *Machine) Killed() bool { return m.m.M.Killed() }

// Pause stops the machine without crashing it: its goroutines don't run,
// its timers fire late, while its clock and the network carry on.
func (m *Machine) Pause() {
	if !m.m.Dead() && !m.m.Paused() {
		m.h.Sometimes("machine paused")
		m.m.Pause()
	}
}

// Resume lets a paused machine run again.
func (m *Machine) Resume() { m.m.Resume() }

// Paused reports whether the machine is paused.
func (m *Machine) Paused() bool { return m.m.Paused() }

// Restart restarts a crashed machine.
func (m *Machine) Restart() {
	if m.m.Dead() && !m.lost {
		m.m.Restart()
	}
}

// Lose loses the machine for good: it crashes (if it hasn't) and never
// restarts, with its disk; a restart already scheduled does nothing. A
// system replaces a lost machine with a new one (another Machine, empty).
func (m *Machine) Lose() {
	if m.lost {
		return
	}
	m.Crash()
	m.lost = true
	m.h.Sometimes("machine lost")
}

// Lost reports whether the machine was lost for good.
func (m *Machine) Lost() bool { return m.lost }

// Downtime is when the machine was down: each crash, kill, power loss in
// an I/O call or loss, to its restart (To zero if it hasn't restarted).
func (m *Machine) Downtime() []Interval { return m.h.intervals(spans(m.m.M.Downtime())) }

// Pauses is when the machine was paused (by the runner, the test, or a
// slow machine's stalls), each to its resume or the crash that ended it.
func (m *Machine) Pauses() []Interval { return m.h.intervals(spans(m.m.M.Pauses())) }

// spans are the scheduler's spans as device.Spans.
func spans(ss []sched.Span) []device.Span {
	out := make([]device.Span, len(ss))
	for i, sp := range ss {
		out[i] = device.Span(sp)
	}
	return out
}

// DiskStalls is when one of the machine's disks was stalled (Faults.Gray),
// each disk's stalls in turn, in the order of Disks: a check that bounds
// how long the machine takes must allow for them, as for Pauses.
func (m *Machine) DiskStalls() []Interval {
	var out []Interval
	for _, d := range m.m.Disks {
		if st, ok := d.(device.Staller); ok {
			out = append(out, m.h.intervals(st.Stalls())...)
		}
	}
	return out
}

// OpenFiles lists the files and directories the machine's process has
// open, on all its disks, by the names it opened them with (once per
// handle, sorted). A crash or kill closes them all. For checks that a
// system closes what it opens.
func (m *Machine) OpenFiles() []string {
	var names []string
	for _, d := range m.m.Disks {
		if ol, ok := d.(device.OpenFileLister); ok {
			names = append(names, ol.OpenFiles()...)
		}
	}
	slices.Sort(names)
	return names
}

// Slow reports whether the machine is slow (Faults.Gray): it stalls for
// short spells now and then, the whole fault phase.
func (m *Machine) Slow() bool { return m.slow }

// OnLoss enables permanent losses (Faults.Loss) for this test. At each loss
// the runner picks, among machines canLose accepts at that moment (lost
// ones aside, crashed ones included: a server that died and never came
// back), one to Lose, and then calls lost with it, on the runner's own
// goroutine: lost should hand the news to the system (an operator's
// ticket, say) rather than wait. canLose is where the test keeps losses
// survivable (a raft cluster: only while a majority of voters would
// remain). With Faults.Loss and no OnLoss, the seed fails: nothing says
// which machines a loss may take.
//
// A nil canLose is no OnLoss; a nil lost tells the system nothing.
func (h *Harness) OnLoss(canLose func(m *Machine) bool, lost func(m *Machine)) {
	h.canLose, h.lost = canLose, lost
}

// OnCorrupt is told of each silent corruption (Faults.Corrupt), on the
// runner's goroutine, right after it is made: a test's checks use it to
// tell a lost write the system reported (an error, a fail-stop) from one
// it let pass. A nil fn is none.
func (h *Harness) OnCorrupt(fn func(m *Machine, c Corruption)) { h.onCorrupt = fn }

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
	i := slices.IndexFunc(h.machines, func(m *Machine) bool { return m.m.M == t.Machine })
	if i < 0 || h.machines[i].neverCrash || h.machines[i].lost || !h.onPanic(v) {
		return false
	}
	m := h.machines[i]
	h.Logf("a panic killed the process of %s: %v", m.Name(), v)
	h.Sometimes("a process died of a panic")
	down := h.swarm.Downtime
	if down <= 0 {
		down = 100 * time.Millisecond
	}
	h.sim.S.SpawnRoot(h.test.M, "restart after a panic", func() {
		h.test.World.Sleep(down)
		m.Restart()
	})
	return true
}

// Machines lists the machines.
func (h *Harness) Machines() []*Machine { return h.machines }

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

// Swarm is the fault mix chosen for this seed.
func (h *Harness) Swarm() Swarm { return h.swarm }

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

// Cut is when traffic from one machine to another (by name; "test" is the
// test machine) was blocked by a partition, each to the heal that ended
// it. A one-way partition shows in one direction only.
func (h *Harness) Cut(from, to string) []Interval {
	if cr, ok := h.sim.Net.(device.CutReporter); ok {
		return h.intervals(cr.Cuts(from, to))
	}
	return h.intervals(slices.Clone(h.cuts[[2]string{from, to}]))
}

// LinkInfo is how a link (one direction between two machines) behaves in
// this run, drawn once per seed (Faults.Gray).
type LinkInfo struct {
	Extra      time.Duration // added latency: a slow link (stays slow in recovery)
	Loss       float64       // chance a segment is lost (retransmitted) or a datagram lost, in the fault phase
	UDPBlocked bool          // drops every datagram, TCP still flows, in the fault phase
}

// Link reports how the link from one machine to another behaves.
// A network without a device.LinkReporter has links that add nothing.
func (h *Harness) Link(from, to string) LinkInfo {
	lr, ok := h.sim.Net.(device.LinkReporter)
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

// ---- swarm ----

// Swarm is one seed's fault mix.
type Swarm struct {
	CrashEvery     time.Duration // mean time between crashes (0: none)
	Downtime       time.Duration // mean time a crashed machine stays down (also after a power loss inside I/O)
	KillShare      float64       // share of crashes that are kills (the host stays up)
	PartitionEvery time.Duration // mean time between partitions (0: none)
	PartitionFor   time.Duration // mean partition length
	OneWay         bool          // partitions may be one way

	DiskOrdered       bool          // writes reach the platter in order (else per-file, harsher)
	TornWriteProb     float64       // chance the first lost write is torn rather than lost whole
	IOCrashProb       float64       // chance of power loss inside each disk I/O call
	SyncLatency       time.Duration // how long an fsync takes
	DiskHoleProb      float64       // chance, per crash and file, of out-of-order page write-back (either mode; [disk-holes])
	DiskUnorderedDirs bool          // directory changes survive a crash per name, not as one journal (unordered disks only; [disk-dirs-unordered])

	MinLatency  time.Duration // network latency floor
	MeanLatency time.Duration // mean of the latency tail
	ResetProb   float64       // chance a segment resets its connection

	PCTDepth   int    // 0: uniform scheduling; else PCT with this depth
	PCTHorizon uint64 // steps PCT's priority drops are drawn from

	PauseEvery time.Duration // mean time between machine pauses (0: none)
	PauseFor   time.Duration // mean pause length

	UDPLossProb float64 // chance a datagram is lost
	UDPDupProb  float64 // chance a datagram is delivered twice

	OutageEvery time.Duration // mean time between service outages (0: none)
	OutageFor   time.Duration // mean outage length

	LossEvery time.Duration // mean time between permanent losses (0: none)

	// Gray failure (Faults.Gray).
	SlowLinkShare    float64       // share of links that are slow
	SlowLinkMean     time.Duration // a slow link's added latency (per link, half to 1.5x this)
	LossyLinkShare   float64       // share of links that are lossy
	LinkLossProb     float64       // a lossy link's chance of losing a segment
	HealResetProb    float64       // chance a connection crossing a partition is reset at heal
	SlowMachineShare float64       // share of machines that are slow
	SlowStall        time.Duration // a slow machine's mean stall
	SlowStallEvery   time.Duration // and mean time between its stalls
	SlowDiskShare    float64       // share of machines whose disk is slow
	SlowDiskFactor   float64       // a slow disk's fsync latency, as a multiple of the others' (at least 1ms)
	UDPBlockShare    float64       // share of links that drop every datagram while TCP flows (a firewall)
	MildGray         bool          // only one or two of the gray kinds above were kept on ([gray-mild])
	DiskStallShare   float64       // share of machines whose disk stalls now and then ([gray-disk-stalls])
	DiskStallEvery   time.Duration // mean time between a stalling disk's stalls: 1/4 to 1x the fault phase
	DiskStallMax     time.Duration // a stall's longest: the fault phase, at most 30s (each from a tenth of it, at most 100ms, log-uniform)

	// Disk errors (Faults.DiskErrors).
	FullEvery    time.Duration // mean time between disks filling up (0: never); a full disk stays full until the faults stop
	SyncErrProb  float64       // chance an fsync with data to write fails with EIO
	WriteErrProb float64       // chance a write fails with EIO
	ReadErrProb  float64       // chance a read fails with EIO
	// Directory operations, directory fsyncs and closes ([disk-meta-errors]).
	MetaErrProb     float64 // chance a create, mkdir, link, rename, remove, stat or readdir fails with EIO
	MetaNoSpaceProb float64 // chance a create, mkdir or link fails with ENOSPC with bytes free
	DirSyncErrProb  float64 // chance a directory fsync with changes to make durable fails with EIO
	CloseErrProb    float64 // chance a close fails with EIO (the file is closed anyway)
	// How long a failing operation takes ([disk-error-latency]).
	EIOLatency     time.Duration // an injected EIO: 1ms to 1s, log-uniform, per seed
	NoSpaceLatency time.Duration // an ENOSPC: 10µs

	// Mass restarts (Faults.MassRestart; [mass-restart]).
	MassRestartEvery  time.Duration // mean time between mass restarts (0: none)
	MassRestartShare  float64       // share of the crashable machines each takes down, 0.5 to 1
	MassRestartSpread time.Duration // the window an event's crashes fall in: 0 (a power event) to 10s
	MassRestartDown   time.Duration // mean time each machine an event takes stays down

	// Silent corruption (Faults.Corrupt; [corrupt-class]).
	CorruptEvery time.Duration // mean time between corruptions: 1/4 to 1x the fault phase

	// Start is what clocks read at the start of the run: in half the seeds
	// a random instant in 2030, in the other half just before a midnight,
	// a month or a new year, so the boundary falls inside the run.
	Start time.Time
	// CrashLatency: with crashes on and fault points off, points still add
	// latency (never failures), so crashes land between a request's steps.
	CrashLatency bool

	// GOMAXPROCS and NumCPU are what the machines' Worlds report
	// (w.GOMAXPROCS, w.NumCPU): 1, 2, 4 or 8, and at least that.
	GOMAXPROCS, NumCPU int
}

func (s Swarm) disk() simdisk.Options {
	return simdisk.Options{Ordered: s.DiskOrdered, TornWriteProb: s.TornWriteProb, IOCrashProb: s.IOCrashProb, SyncLatency: s.SyncLatency, HoleProb: s.DiskHoleProb, UnorderedDirs: s.DiskUnorderedDirs,
		SyncErrProb: s.SyncErrProb, WriteErrProb: s.WriteErrProb, ReadErrProb: s.ReadErrProb,
		MetaErrProb: s.MetaErrProb, MetaNoSpaceProb: s.MetaNoSpaceProb, DirSyncErrProb: s.DirSyncErrProb, CloseErrProb: s.CloseErrProb,
		EIOLatency: s.EIOLatency, NoSpaceLatency: s.NoSpaceLatency}
}

func (s Swarm) net() simnet.Options {
	return simnet.Options{MinLatency: s.MinLatency, MeanLatency: s.MeanLatency, ResetProb: s.ResetProb, UDPLossProb: s.UDPLossProb, UDPDupProb: s.UDPDupProb,
		Links:         simnet.LinkOptions{SlowShare: s.SlowLinkShare, SlowMean: s.SlowLinkMean, LossyShare: s.LossyLinkShare, LossProb: s.LinkLossProb, UDPBlockShare: s.UDPBlockShare},
		HealResetProb: s.HealResetProb}
}

func (s Swarm) String() string {
	return fmt.Sprintf("crash every ~%v (down ~%v), partition every ~%v (for ~%v, one-way %v), disk{ordered %v, torn %.2f, power-loss-in-io %.4f, holes %.2f, unordered dirs %v}, net{latency %v+%v, reset %.4f}",
		s.CrashEvery, s.Downtime, s.PartitionEvery, s.PartitionFor, s.OneWay,
		s.DiskOrdered, s.TornWriteProb, s.IOCrashProb, s.DiskHoleProb, s.DiskUnorderedDirs, s.MinLatency, s.MeanLatency, s.ResetProb) + s.sched() +
		fmt.Sprintf(", pause every ~%v (for ~%v), udp{loss %.3f, dup %.3f}, outage every ~%v (for ~%v), start %s, crash latency %v",
			s.PauseEvery, s.PauseFor, s.UDPLossProb, s.UDPDupProb, s.OutageEvery, s.OutageFor, s.Start.Format(time.RFC3339Nano), s.CrashLatency) +
		fmt.Sprintf(", loss every ~%v, kills %.2f", s.LossEvery, s.KillShare) +
		fmt.Sprintf(", gray{slow links %.2f (+%v), lossy links %.2f (%.3f), heal resets %.2f, slow machines %.2f (stall %v every %v), slow disks %.2f (x%.0f), udp blocked %.2f, mild %v, disk stalls %.2f every ~%v up to %v}",
			s.SlowLinkShare, s.SlowLinkMean, s.LossyLinkShare, s.LinkLossProb, s.HealResetProb, s.SlowMachineShare, s.SlowStall, s.SlowStallEvery, s.SlowDiskShare, s.SlowDiskFactor, s.UDPBlockShare, s.MildGray,
			s.DiskStallShare, s.DiskStallEvery, s.DiskStallMax) +
		fmt.Sprintf(", disk errors{full every ~%v, fsync %.3f, write %.4f, read %.4f, dir ops %.4f, no space %.4f, dir fsync %.3f, close %.4f, eio takes %v, enospc takes %v}",
			s.FullEvery, s.SyncErrProb, s.WriteErrProb, s.ReadErrProb, s.MetaErrProb, s.MetaNoSpaceProb, s.DirSyncErrProb, s.CloseErrProb, s.EIOLatency, s.NoSpaceLatency) +
		fmt.Sprintf(", mass restart every ~%v (share %.2f, spread %v, down ~%v)", s.MassRestartEvery, s.MassRestartShare, s.MassRestartSpread, s.MassRestartDown) +
		fmt.Sprintf(", corrupt every ~%v", s.CorruptEvery) +
		fmt.Sprintf(", GOMAXPROCS %d, NumCPU %d", s.GOMAXPROCS, s.NumCPU)
}

func (s Swarm) sched() string {
	if s.PCTDepth == 0 {
		return ", sched{uniform}"
	}
	return fmt.Sprintf(", sched{pct depth %d, horizon %d}", s.PCTDepth, s.PCTHorizon)
}

// sometimes returns v with probability 2/3 (swarm testing: whole fault
// classes are off for some seeds).
func sometimes[T any](r *rand.Rand, v T) T {
	var zero T
	if r.IntN(3) == 0 {
		return zero
	}
	return v
}

func newSwarm(seed uint64, f Faults, runLen time.Duration) Swarm {
	return newSwarmPhases(seed, f, runLen, 0)
}

// newSwarmPhases is newSwarm for a run with these phases: draws that
// scale with the fault phase (disk stalls) take it from here.
func newSwarmPhases(seed uint64, f Faults, fault, recovery time.Duration) Swarm {
	runLen := fault + recovery
	r := rand.New(rand.NewPCG(seed, 0x5a4f5a4f))
	s := Swarm{MinLatency: 50 * time.Microsecond}
	s.MeanLatency = time.Duration(100+r.IntN(2000)) * time.Microsecond
	s.SyncLatency = time.Duration(r.IntN(2000)) * time.Microsecond
	// Every draw happens whatever Faults says, so a seed means the same
	// mix when fault classes are switched on or off.
	crashEvery := sometimes(r, time.Duration(500+r.IntN(4000))*time.Millisecond)
	downtime := time.Duration(10+r.IntN(2000)) * time.Millisecond
	partEvery := sometimes(r, time.Duration(500+r.IntN(4000))*time.Millisecond)
	partFor := time.Duration(10+r.IntN(3000)) * time.Millisecond
	oneWay := r.IntN(2) == 0
	ordered := r.IntN(2) == 0
	torn := sometimes(r, r.Float64())
	ioCrash := sometimes(r, float64(r.IntN(20))/10000)
	reset := sometimes(r, float64(r.IntN(20))/10000)
	spike := r.IntN(4) == 0
	s.DiskOrdered = ordered
	if f.Crash || f.Kill {
		s.CrashEvery, s.Downtime = crashEvery, downtime
	}
	if f.Disk {
		s.Downtime = downtime // also how long a power loss inside I/O keeps a machine down
	}
	if f.Partition {
		s.PartitionEvery, s.PartitionFor, s.OneWay = partEvery, partFor, oneWay
	}
	if f.Disk {
		s.TornWriteProb, s.IOCrashProb = torn, ioCrash
	}
	if f.Network {
		s.ResetProb = reset
		if spike {
			s.MeanLatency *= 20
		}
	}
	// Scheduling (not a fault class: on for every test). Drawn last, so
	// adding it left every earlier knob's value unchanged for each seed.
	// Half the seeds use PCT; its horizon is log-uniform over 100 to
	// 100,000 steps, since a run's length isn't known in advance.
	if r.IntN(2) == 0 {
		s.PCTDepth = 1 + r.IntN(3)
		s.PCTHorizon = uint64(math.Pow(10, 2+float64(3*r.Float64())))
	}
	// Pauses, drawn after everything above for the same reason. Lengths
	// are log-uniform from 10ms (a GC pause) to 2s (a VM stall).
	pauseEvery := sometimes(r, time.Duration(500+r.IntN(4000))*time.Millisecond)
	pauseFor := time.Duration(math.Pow(10, 1+float64(2.3*r.Float64()))) * time.Millisecond
	if f.Pause {
		s.PauseEvery, s.PauseFor = pauseEvery, pauseFor
	}
	// UDP faults (part of Network), drawn last for the same reason: loss
	// up to 20%, duplication up to 5%.
	udpLoss := sometimes(r, 0.2*r.Float64())
	udpDup := sometimes(r, 0.05*r.Float64())
	if f.Network {
		s.UDPLossProb, s.UDPDupProb = udpLoss, udpDup
	}
	// Service outages, last again; lengths log-uniform from 10ms to 3s.
	// (Fault points draw their own settings, from streams named after
	// them.)
	outageEvery := sometimes(r, time.Duration(500+r.IntN(4000))*time.Millisecond)
	outageFor := time.Duration(math.Pow(10, 1+float64(2.5*r.Float64()))) * time.Millisecond
	if f.Services {
		s.OutageEvery, s.OutageFor = outageEvery, outageFor
	}
	// The start time, and crash latency, last again.
	s.Start = drawStart(r, runLen)
	crashLatency := r.IntN(3) != 0
	if (f.Crash || f.Kill) && !f.Points {
		s.CrashLatency = crashLatency
	}
	// Permanent losses, last: a mean of 1 to 6s between them (Harness.OnLoss
	// bounds how many a test allows).
	lossEvery := sometimes(r, time.Duration(1000+r.IntN(5000))*time.Millisecond)
	if f.Loss {
		s.LossEvery = lossEvery
	}
	// Gray failure, last again. Shares up to half the links and 40% of
	// machines; slow links add 5ms to 300ms (log-uniform); lossy links lose
	// 1% to 20% of segments; slow machines stall 2ms to 50ms every 10ms to
	// 100ms; slow disks fsync 10x to 100x slower.
	g := Swarm{
		SlowLinkShare:    sometimes(r, 0.5*r.Float64()),
		SlowLinkMean:     time.Duration(5*math.Pow(60, r.Float64())) * time.Millisecond,
		LossyLinkShare:   sometimes(r, 0.5*r.Float64()),
		LinkLossProb:     0.01 + float64(0.19*r.Float64()),
		HealResetProb:    sometimes(r, r.Float64()),
		SlowMachineShare: sometimes(r, 0.4*r.Float64()),
		SlowStall:        time.Duration(2+r.IntN(48)) * time.Millisecond,
		SlowStallEvery:   time.Duration(10+r.IntN(90)) * time.Millisecond,
		SlowDiskShare:    sometimes(r, 0.4*r.Float64()),
		SlowDiskFactor:   10 + float64(90*r.Float64()),
	}
	if f.Gray {
		s.SlowLinkShare, s.SlowLinkMean, s.LossyLinkShare, s.LinkLossProb = g.SlowLinkShare, g.SlowLinkMean, g.LossyLinkShare, g.LinkLossProb
		s.HealResetProb = g.HealResetProb
		s.SlowMachineShare, s.SlowStall, s.SlowStallEvery = g.SlowMachineShare, g.SlowStall, g.SlowStallEvery
		s.SlowDiskShare, s.SlowDiskFactor = g.SlowDiskShare, g.SlowDiskFactor
	}
	// Kills, last of all: with Crash as well, a quarter of the seeds kill
	// every time, a quarter never, the rest a uniform share.
	killShare := []float64{1, 0, r.Float64(), r.Float64()}[r.IntN(4)]
	switch {
	case f.Kill && f.Crash:
		s.KillShare = killShare
	case f.Kill:
		s.KillShare = 1
	}
	// Disk errors, last again: a disk fills every 1 to 6s on average (and
	// stays full), fsyncs with data to write fail up to 5% of the time,
	// writes and reads up to 0.5%.
	fullEvery := sometimes(r, time.Duration(1000+r.IntN(5000))*time.Millisecond)
	syncErr := sometimes(r, 0.05*r.Float64())
	writeErr := sometimes(r, 0.005*r.Float64())
	readErr := sometimes(r, 0.005*r.Float64())
	if f.DiskErrors {
		s.FullEvery, s.SyncErrProb, s.WriteErrProb, s.ReadErrProb = fullEvery, syncErr, writeErr, readErr
	}
	// UDP blackholes (Gray), last again: in a quarter of the seeds up to
	// 30% of links drop datagrams while TCP flows; lifted at recovery.
	udpBlock := 0.0
	if r.IntN(4) == 0 {
		udpBlock = 0.3 * r.Float64()
	}
	if f.Gray {
		s.UDPBlockShare = udpBlock
	}
	if !noMildGray {
		s = mildGray(s, seed, f)
	}
	if !noDiskHoles {
		s = diskHoles(s, seed, f)
	}
	if !noDiskDirs {
		s = diskDirs(s, seed, f)
	}
	if !noMetaErrors {
		s = metaErrors(s, seed, f)
	}
	if !noDiskStalls {
		s = diskStalls(s, seed, f, fault)
	}
	if !noErrLatency {
		s = errLatency(s, seed, f)
	}
	if !noCorrupt {
		s = corruptions(s, seed, f, fault)
	}
	if !noMassRestart {
		s = massRestart(s, seed, f)
	}
	s.GOMAXPROCS, s.NumCPU = drawProcs(seed)
	return s
}

// drawProcs draws a seed's GOMAXPROCS and NumCPU, from a stream of their
// own so every other draw stays what it was ([procs-drawn-per-seed]).
func drawProcs(seed uint64) (procs, cpus int) {
	r := rand.New(rand.NewPCG(seed, 0x70726f6373))
	procs = 1 << r.IntN(4)
	return procs, procs << r.IntN(2)
}

// noMassRestart skips massRestart's draws (tests of [mass-restart]
// compare with it).
var noMassRestart bool

// massRestart draws the mass restarts: in two thirds of the seeds, one
// every 2 to 8s on average; a quarter of them take every crashable
// machine, the rest a share uniform in [0.5, 1); a quarter happen in an
// instant (a power event), the rest spread over 10ms to 10s
// (log-uniform); machines stay down 10ms to 3s on average (log-uniform).
// It draws from a stream of its own, whatever Faults says, so every
// other field is what the seed draws without it.
func massRestart(s Swarm, seed uint64, f Faults) Swarm {
	r := rand.New(rand.NewPCG(seed, 0x6d617373)) // "mass"
	every := sometimes(r, time.Duration(2000+r.IntN(6000))*time.Millisecond)
	all := r.IntN(4) == 0
	share := 0.5 + float64(0.5*r.Float64())
	instant := r.IntN(4) == 0
	spread := time.Duration(10 * math.Pow(1000, r.Float64()) * float64(time.Millisecond))
	down := time.Duration(10 * math.Pow(300, r.Float64()) * float64(time.Millisecond))
	if !f.MassRestart || every == 0 {
		return s
	}
	if all {
		share = 1
	}
	if instant {
		spread = 0
	}
	s.MassRestartEvery, s.MassRestartShare, s.MassRestartSpread, s.MassRestartDown = every, share, spread, down
	return s
}

// noDiskHoles skips diskHoles's draws (tests of [disk-holes] compare with it).
var noDiskHoles bool

// diskHoles draws the chance that a crash writes a file back out of order,
// page by page (simfs's HoleProb): in two thirds of the seeds with disk
// faults, uniform in [0, 1). It draws from a stream of its own, whatever
// Faults says, so every other field is what the seed draws without it.
func diskHoles(s Swarm, seed uint64, f Faults) Swarm {
	r := rand.New(rand.NewPCG(seed, 0x686f6c65)) // "hole"
	p := sometimes(r, r.Float64())
	if f.Disk {
		s.DiskHoleProb = p
	}
	return s
}

// noDiskDirs skips diskDirs's draws (tests of [disk-dirs-unordered]
// compare with it).
var noDiskDirs bool

// diskDirs draws whether a crash keeps directory changes per name rather
// than as one journal (simfs's UnorderedDirs): in half the seeds with disk
// faults whose disk isn't ordered. It draws from a stream of its own,
// whatever Faults says, so every other field is what the seed draws
// without it.
func diskDirs(s Swarm, seed uint64, f Faults) Swarm {
	r := rand.New(rand.NewPCG(seed, 0x64697273)) // "dirs"
	on := r.IntN(2) == 0
	if f.Disk && !s.DiskOrdered {
		s.DiskUnorderedDirs = on
	}
	return s
}

// noMetaErrors skips metaErrors's draws (tests of [disk-meta-errors]
// compare with it).
var noMetaErrors bool

// metaErrors draws the error rates of directory operations, directory
// fsyncs and closes: each in two thirds of the seeds, uniform up to its
// cap. It draws from a stream of its own, whatever Faults says, so every
// other field is what the seed draws without it.
func metaErrors(s Swarm, seed uint64, f Faults) Swarm {
	r := rand.New(rand.NewPCG(seed, 0x6d657461)) // "meta"
	meta := sometimes(r, 0.005*r.Float64())
	noSpace := sometimes(r, 0.005*r.Float64())
	dirSync := sometimes(r, 0.05*r.Float64())
	closeErr := sometimes(r, 0.005*r.Float64())
	if f.DiskErrors {
		s.MetaErrProb, s.MetaNoSpaceProb, s.DirSyncErrProb, s.CloseErrProb = meta, noSpace, dirSync, closeErr
	}
	return s
}

// noCorrupt skips corruptions's draws (tests of [corrupt-class] compare
// with it).
var noCorrupt bool

// corruptions draws how often files are silently corrupted: with Corrupt,
// every 1/4 to 1x of the fault phase on average. It draws from a stream
// of its own, whatever Faults says, so every other field is what the seed
// draws without it.
func corruptions(s Swarm, seed uint64, f Faults, fault time.Duration) Swarm {
	r := rand.New(rand.NewPCG(seed, 0x63727074)) // "crpt"
	every := time.Duration((0.25 + float64(0.75*r.Float64())) * float64(fault))
	if f.Corrupt && fault > 0 {
		s.CorruptEvery = every
	}
	return s
}

// noErrLatency skips errLatency's draws (tests of [disk-error-latency]
// compare with it).
var noErrLatency bool

// errLatency draws how long failing disk operations take: with
// DiskErrors, an EIO 1ms to 1s (log-uniform, per seed), an ENOSPC 10µs.
// It draws from a stream of its own, whatever Faults says, so every other
// field is what the seed draws without it.
func errLatency(s Swarm, seed uint64, f Faults) Swarm {
	r := rand.New(rand.NewPCG(seed, 0x656c6174)) // "elat"
	eio := time.Duration(math.Pow(1000, r.Float64()) * float64(time.Millisecond))
	if f.DiskErrors {
		s.EIOLatency, s.NoSpaceLatency = eio, 10*time.Microsecond
	}
	return s
}

// noDiskStalls skips diskStalls's draws (tests of [gray-disk-stalls]
// compare with it).
var noDiskStalls bool

// diskStalls draws the disk stalls: in half the Gray seeds, a share of
// the machines (a third of those seeds all of them, the rest uniform up
// to all) has a disk that stalls every quarter to whole fault phase on
// average, each stall up to the fault phase long (and at most 30s). It
// draws from a stream of its own, whatever Faults says, so every other
// field is what the seed draws without it.
func diskStalls(s Swarm, seed uint64, f Faults, fault time.Duration) Swarm {
	r := rand.New(rand.NewPCG(seed, 0x7374616c)) // "stal"
	on := r.IntN(2) == 0
	share := []float64{1, r.Float64(), r.Float64()}[r.IntN(3)]
	every := time.Duration((0.25 + float64(0.75*r.Float64())) * float64(fault))
	if f.Gray && on && fault > 0 {
		s.DiskStallShare, s.DiskStallEvery, s.DiskStallMax = share, every, min(30*time.Second, fault)
	}
	return s
}

// noMildGray skips mildGray's draws (tests of [gray-mild] compare with it).
var noMildGray bool

// mildGray makes about a third of the Gray seeds mild: of the gray kinds
// that are on (a share above zero), only one or two, picked at random,
// stay on, so survivable gray failure is common (a test's checks that
// hold only inside an envelope of gray failure need such seeds). It draws
// from a stream of its own, whatever Faults says, so every other field is
// what the seed draws without it.
func mildGray(s Swarm, seed uint64, f Faults) Swarm {
	r := rand.New(rand.NewPCG(seed, 0x6d696c64)) // "mild"
	mild := r.IntN(3) == 0
	keep := 1 + r.IntN(2)
	kinds := []*float64{&s.SlowLinkShare, &s.LossyLinkShare, &s.HealResetProb, &s.SlowMachineShare, &s.SlowDiskShare, &s.UDPBlockShare}
	order := r.Perm(len(kinds))
	if !f.Gray || !mild {
		return s
	}
	s.MildGray = true
	for _, i := range order {
		if *kinds[i] == 0 {
			continue
		}
		if keep > 0 {
			keep--
			continue
		}
		*kinds[i] = 0
	}
	return s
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

// Result is one seed's run.
type Result struct {
	Seed        uint64
	Err         error
	Swarm       Swarm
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
// Path.Drop counts), its class ("crash", "partition", ..., "strike"), and
// when, from the fault phase's start.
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
	swarm := newSwarmPhases(seed, opts.Faults, opts.FaultPhase, opts.RecoveryPhase)
	if !opts.Start.IsZero() {
		swarm.Start = opts.Start
	}
	h := &Harness{opts: opts, swarm: swarm, cover: map[string]int{}, seed: seed, path: path}
	hooks := &devenv.Hooks{
		Mark:   func(marker string) { h.Sometimes(marker) },
		Faults: faultSet(opts.Faults),
		PowerLoss: func(sm *sched.Machine) {
			if m := h.machineOf(sm); m != nil {
				h.restartAfterPowerLoss(m)
			}
		},
	}
	var newNet func(env *devenv.NetEnv) device.Network
	if opts.Network != nil {
		newNet = func(env *devenv.NetEnv) device.Network { return opts.Network(env) }
	}
	h.sim = simworld.New(simworld.Options{
		Hooks:       hooks,
		NewNet:      newNet,
		Seed:        seed,
		Logf:        logf,
		MaxTime:     opts.FaultPhase + opts.RecoveryPhase + time.Hour,
		MaxSteps:    opts.MaxSteps,
		Net:         swarm.net(),
		PCTDepth:    swarm.PCTDepth,
		PCTHorizon:  swarm.PCTHorizon,
		Start:       swarm.Start,
		Procs:       swarm.GOMAXPROCS,
		CPUs:        swarm.NumCPU,
		Forks:       path.schedForks(),
		Pairs:       opts.recordPairs,
		RecordSteps: opts.recordSteps,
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
	h.points = newRegistry(seed, opts, swarm, func(name string) { h.cover[name]++ }, h.Logf)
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
		h.phase = Recovery
		h.sim.Net.StopFaults() // first, so the last heal resets nothing
		h.Heal()
		for _, m := range h.machines {
			for _, d := range m.m.Disks {
				d.StopFaults() // no more power loss inside I/O
			}
			m.Resume()
			m.Restart()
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
	return Result{Seed: seed, Err: r.Err, Swarm: swarm, Fingerprint: r.Fingerprint, Checkpoints: r.Checkpoints,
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
	if d, ok := h.sim.Net.(device.Describer); ok {
		out = append(out, "network: "+d.Describe())
	}
	for _, m := range h.machines {
		for i, disk := range m.m.Disks {
			if d, ok := disk.(device.Describer); ok {
				out = append(out, m.Name()+" disk"+mountNote(m.m.Dirs[i])+": "+d.Describe())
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

// strikePoll bounds how soon after a fork that strikes its fault comes
// (uniform in [0, strikePoll)).
const strikePoll = 10 * time.Millisecond

// nemesis injects faults until the fault phase ends.
func (h *Harness) nemesis(w *dst.World) {
	end := w.Now().Add(h.opts.FaultPhase)
	r := h.sim.S.Rand("nemesis")
	sw := h.swarm
	exp := func(mean time.Duration) time.Duration {
		return time.Duration(r.ExpFloat64() * float64(mean))
	}
	// Classes added later draw from their own streams, so turning them on
	// leaves the crash and partition schedule of each seed as it was.
	rp, ro, rl, rk := h.sim.S.Rand("nemesis/pause"), h.sim.S.Rand("nemesis/outage"), h.sim.S.Rand("nemesis/loss"), h.sim.S.Rand("nemesis/kill")
	expFrom := func(rr *rand.Rand, mean time.Duration) time.Duration {
		return time.Duration(rr.ExpFloat64() * float64(mean))
	}
	type event struct {
		at time.Time
		fn func()
	}
	var events []event
	schedule := func(after time.Duration, fn func()) {
		events = append(events, event{w.Now().Add(after), fn})
	}
	// Fault events ([fault-event-drop]): each fault class's turn, and each
	// strike, is numbered in firing order, whether it finds a target or
	// not. A dropped one keeps its turn (the nemesis wakes as it would),
	// makes the draws it would, and schedules its follow-ups as turns that
	// do nothing (a partition's heal excepted: it ends every partition, as
	// it would have); only its effect is left out.
	start := w.Now()
	drops := map[int]bool{}
	for _, n := range h.path.Drop {
		drops[n] = true
	}
	fire := func(class string) (drop bool) {
		h.faultsFired++
		n := h.faultsFired
		if drops[n] {
			h.Logf("nemesis: fault event %d at %v: %s, dropped", n, w.Now().Sub(start), class)
			return true
		}
		h.Logf("nemesis: fault event %d at %v: %s", n, w.Now().Sub(start), class)
		return false
	}
	done := func(class string) {
		h.faultsDone = append(h.faultsDone, FaultEvent{N: h.faultsFired, Class: class, At: w.Now().Sub(start)})
	}
	nothing := func() {}
	var crash, partition, pause, outage, loss, fill, mass func()
	// massDown: down from a mass restart, and no ordinary crash since;
	// ordinary crashes treat such a machine as up (it would be without
	// mass restarts), so they pick, and draw, as they would without them.
	massDown := map[*Machine]bool{}
	rm := h.sim.S.Rand("nemesis/mass")
	rf := h.sim.S.Rand("nemesis/full")
	filled := map[device.Disk]bool{}
	unfilled := func(m *Machine) []int { // the disks that can fill and haven't, by index
		var out []int
		for i, d := range m.m.Disks {
			if _, ok := d.(device.Filler); ok && !filled[d] {
				out = append(out, i)
			}
		}
		return out
	}
	fill = func() {
		drop := fire("disk fill")
		cands := slices.DeleteFunc(slices.Clone(h.machines), func(m *Machine) bool { return m.lost || m.neverCrash || len(unfilled(m)) == 0 })
		if len(cands) > 0 {
			m := cands[rf.IntN(len(cands))]
			disks := unfilled(m)
			i := disks[0]
			if len(m.m.Disks) > 1 { // a draw only for machines with mounts: others keep their seeds
				i = disks[rf.IntN(len(disks))]
			}
			if d := m.m.Disks[i]; !drop {
				h.Logf("nemesis: the disk of %s fills up%s", m.Name(), mountNote(m.m.Dirs[i]))
				h.Sometimes("a disk filled up")
				d.(device.Filler).Fill()
				filled[d] = true
				done("disk fill")
			}
		}
		schedule(expFrom(rf, sw.FullEvery), fill)
	}
	lossOne := func(rl *rand.Rand, drop bool, class string) {
		cands := slices.DeleteFunc(slices.Clone(h.machines), func(m *Machine) bool { return m.lost || m.neverCrash || !h.canLose(m) })
		if len(cands) > 0 {
			m := cands[rl.IntN(len(cands))]
			if drop {
				return
			}
			done(class)
			h.Logf("nemesis: lose %s for good", m.Name())
			m.Lose()
			if h.lost != nil {
				h.lost(m)
			}
			h.Sometimes("fault: a machine was lost for good")
		}
	}
	loss = func() {
		lossOne(rl, fire("loss"), "loss")
		schedule(expFrom(rl, sw.LossEvery), loss)
	}
	outage = func() {
		drop := fire("outage")
		if svcs := h.points.Services(); len(svcs) > 0 {
			svc := svcs[ro.IntN(len(svcs))]
			if drop {
				schedule(expFrom(ro, sw.OutageFor), nothing)
				schedule(expFrom(ro, sw.OutageEvery), outage)
				return
			}
			done("outage")
			h.Logf("nemesis: outage of %s", svc)
			h.Sometimes("service outage")
			h.points.SetDown(svc, true)
			schedule(expFrom(ro, sw.OutageFor), func() {
				h.Logf("nemesis: %s is back", svc)
				h.points.SetDown(svc, false)
			})
		}
		schedule(expFrom(ro, sw.OutageEvery), outage)
	}
	// crashOne, partitionOne and pauseOne inject one fault, drawing from
	// rr (and rkk); the recurring classes call them with their own streams
	// and reschedule, a strike calls them once.
	crashOne := func(rr, rkk *rand.Rand, drop bool, class string) {
		alive := slices.DeleteFunc(slices.Clone(h.machines), func(m *Machine) bool { return m.Dead() && !massDown[m] || m.lost || m.neverCrash })
		if len(alive) > 0 {
			m := alive[rr.IntN(len(alive))]
			kill := sw.KillShare > 0 && rkk.Float64() < sw.KillShare
			if drop {
				schedule(expFrom(rr, sw.Downtime), nothing)
				return
			}
			done(class)
			delete(massDown, m) // this crash's restart owns it now
			if kill {
				h.Logf("nemesis: kill %s", m.Name())
				m.Kill()
			} else {
				h.Logf("nemesis: crash %s", m.Name())
				m.Crash()
			}
			h.Sometimes("fault: a machine crashed")
			schedule(expFrom(rr, sw.Downtime), func() {
				h.Logf("nemesis: restart %s", m.Name())
				m.Restart()
			})
		}
	}
	crash = func() {
		crashOne(r, rk, fire("crash"), "crash")
		schedule(exp(sw.CrashEvery), crash)
	}
	mass = func() {
		drop := fire("mass restart")
		cands := slices.DeleteFunc(slices.Clone(h.machines), func(m *Machine) bool { return m.lost || m.neverCrash })
		n := int(math.Ceil(sw.MassRestartShare * float64(len(cands))))
		kill := sw.KillShare > 0 && rm.Float64() < sw.KillShare
		offsets := make([]time.Duration, len(cands))
		for i := range offsets {
			offsets[i] = time.Duration(rm.Float64() * float64(sw.MassRestartSpread))
		}
		picked := rm.Perm(len(cands))[:n]
		// An event that wouldn't finish in the fault phase is skipped.
		if n > 0 && !w.Now().Add(sw.MassRestartSpread).After(end) {
			kind := "power loss"
			if kill {
				kind = "kills"
			}
			if !drop {
				done("mass restart")
				h.Logf("nemesis: mass restart (%d of %d within %v, %s)", n, len(cands), sw.MassRestartSpread, kind)
				h.Sometimes("mass restart")
			}
			for _, i := range picked {
				m := cands[i]
				schedule(offsets[i], func() {
					if m.Dead() || m.lost {
						return // down already: it counts
					}
					if drop {
						schedule(expFrom(rm, sw.MassRestartDown), nothing)
						return
					}
					massDown[m] = true
					if kill {
						h.Logf("nemesis: mass: kill %s", m.Name())
						m.Kill()
					} else {
						h.Logf("nemesis: mass: crash %s", m.Name())
						m.Crash()
					}
					schedule(expFrom(rm, sw.MassRestartDown), func() {
						if massDown[m] { // else an ordinary crash's restart owns it
							delete(massDown, m)
							h.Logf("nemesis: mass: restart %s", m.Name())
							m.Restart()
						}
					})
				})
			}
		}
		schedule(expFrom(rm, sw.MassRestartEvery), mass)
	}
	partitionOne := func(r *rand.Rand, drop bool, class string) {
		names := []string{"test"}
		for _, m := range h.machines {
			names = append(names, m.Name())
		}
		r.Shuffle(len(names), func(i, j int) { names[i], names[j] = names[j], names[i] })
		k := 1 + r.IntN(len(names)-1)
		a, b := names[:k], names[k:]
		oneWay := sw.OneWay && r.IntN(2) == 0
		if drop {
			// The heal stays: it ends every partition then, as it would have.
			schedule(expFrom(r, sw.PartitionFor), func() { h.Heal() })
			return
		}
		done(class)
		if oneWay {
			h.Sometimes("network partitioned one way")
			for _, x := range a {
				for _, y := range b {
					h.block(x, y)
				}
			}
		} else {
			h.Partition(a, b)
		}
		h.Sometimes("fault: the network partitioned")
		schedule(expFrom(r, sw.PartitionFor), func() { h.Heal() })
	}
	partition = func() {
		partitionOne(r, fire("partition"), "partition")
		schedule(exp(sw.PartitionEvery), partition)
	}
	pauseOne := func(rp *rand.Rand, drop bool, class string) {
		up := slices.DeleteFunc(slices.Clone(h.machines), func(m *Machine) bool { return m.Dead() || m.Paused() })
		if len(up) > 0 {
			m := up[rp.IntN(len(up))]
			if drop {
				schedule(expFrom(rp, sw.PauseFor), nothing)
				return
			}
			done(class)
			h.Logf("nemesis: pause %s", m.Name())
			m.Pause()
			h.Sometimes("fault: a machine paused")
			schedule(expFrom(rp, sw.PauseFor), func() {
				h.Logf("nemesis: resume %s", m.Name())
				m.Resume()
			})
		}
	}
	pause = func() {
		pauseOne(rp, fire("pause"), "pause")
		schedule(expFrom(rp, sw.PauseEvery), pause)
	}
	// A strike (Fork.Strike): one fault of a class the seed has on, just
	// after its fork, from its own stream.
	var rs *rand.Rand
	strike := func() {
		drop := fire("strike")
		var kinds []func()
		if sw.CrashEvery > 0 && slices.ContainsFunc(h.machines, func(m *Machine) bool { return !m.neverCrash }) {
			kinds = append(kinds, func() { crashOne(rs, rs, drop, "strike") })
		}
		if sw.PartitionEvery > 0 && len(h.machines) > 0 {
			kinds = append(kinds, func() { partitionOne(rs, drop, "strike") })
		}
		if sw.PauseEvery > 0 && len(h.machines) > 0 {
			kinds = append(kinds, func() { pauseOne(rs, drop, "strike") })
		}
		if sw.LossEvery > 0 && h.canLose != nil {
			kinds = append(kinds, func() { lossOne(rs, drop, "strike") })
		}
		if len(kinds) == 0 {
			return
		}
		if rs == nil {
			rs = h.sim.S.Rand("nemesis/strike")
		}
		if !drop {
			h.Sometimes("a fork struck")
		}
		kinds[rs.IntN(len(kinds))]()
	}
	// A fork that strikes wakes the nemesis (Interrupt), which schedules
	// the strike a moment later. Until then the nemesis does exactly what
	// it does without strikes: a strike fork's prefix is its parent's run
	// ([fork-strike-prefix]).
	// The nemesis runs in the runner's own task, which then sleeps
	// through the recovery phase: a strike fork applied after the fault
	// phase must not wake it (no strike there, and the recovery phase
	// keeps its length).
	woke := false
	if slices.ContainsFunc(h.path.Forks, func(f Fork) bool { return f.Strike }) {
		me := h.sim.S.Current()
		h.sim.S.OnFork = func(n int) {
			if h.path.Forks[n-1].Strike {
				woke = true
				h.sim.S.Interrupt(me)
			}
		}
		defer func() { h.sim.S.OnFork = nil }()
	}
	struck := 0 // forks applied that the nemesis has handled
	if sw.CrashEvery > 0 && slices.ContainsFunc(h.machines, func(m *Machine) bool { return !m.neverCrash }) {
		schedule(exp(sw.CrashEvery), crash)
	}
	if sw.PartitionEvery > 0 && len(h.machines) > 0 {
		schedule(exp(sw.PartitionEvery), partition)
	}
	if sw.PauseEvery > 0 && len(h.machines) > 0 {
		schedule(expFrom(rp, sw.PauseEvery), pause)
	}
	if sw.OutageEvery > 0 { // after pauses, for the same reason
		schedule(expFrom(ro, sw.OutageEvery), outage)
	}
	// Slow machines stall for short spells (a starved CPU), each on its own
	// rhythm, from their own stream.
	if sw.SlowMachineShare > 0 {
		rs := h.sim.S.Rand("nemesis/slow")
		for _, m := range h.machines {
			if !m.slow {
				continue
			}
			var stall func()
			stall = func() {
				drop := fire("slow machine stall")
				if !m.Dead() && !m.Paused() {
					if drop {
						schedule(expFrom(rs, sw.SlowStall), nothing)
					} else {
						done("slow machine stall")
						h.Sometimes("a slow machine stalled")
						m.m.Pause()
						schedule(expFrom(rs, sw.SlowStall), func() {
							if !m.lost {
								m.m.Resume()
							}
						})
					}
				}
				schedule(expFrom(rs, sw.SlowStallEvery), stall)
			}
			schedule(expFrom(rs, sw.SlowStallEvery), stall)
		}
	}
	if sw.FullEvery > 0 && slices.ContainsFunc(h.machines, func(m *Machine) bool { return !m.neverCrash }) {
		schedule(expFrom(rf, sw.FullEvery), fill)
	}
	// Silent corruption ([corrupt-class]): a crashable machine's disk, from
	// a stream of its own.
	if sw.CorruptEvery > 0 && slices.ContainsFunc(h.machines, func(m *Machine) bool { return !m.neverCrash }) {
		rc := h.sim.S.Rand("nemesis/corrupt")
		var corrupt func()
		corrupt = func() {
			drop := fire("corruption")
			cands := slices.DeleteFunc(slices.Clone(h.machines), func(m *Machine) bool { return m.lost || m.neverCrash })
			if len(cands) > 0 {
				m := cands[rc.IntN(len(cands))]
				d, _ := m.m.Disks[rc.IntN(len(m.m.Disks))].(device.Corrupter)
				// A dropped corruption skips the disk's own draws for it:
				// what it would damage depends on the disk's contents.
				if drop || d == nil {
				} else if c, ok := d.Corrupt(); ok {
					done("corruption")
					h.Logf("nemesis: silent corruption on %s: %s at %d of %s (%d bytes)", m.Name(), c.Kind, c.Off, c.File, c.Size)
					h.Sometimes("fault: silent corruption (" + c.Kind + ")")
					if h.onCorrupt != nil {
						h.onCorrupt(m, Corruption{File: c.File, Kind: c.Kind, Off: c.Off, From: c.From, Size: c.Size})
					}
				}
			}
			schedule(expFrom(rc, sw.CorruptEvery), corrupt)
		}
		schedule(expFrom(rc, sw.CorruptEvery), corrupt)
	}
	// Stalling disks stop answering now and then ([gray-disk-stalls]),
	// each on its own rhythm, from their own stream; a stall ends by the
	// end of the fault phase.
	if sw.DiskStallShare > 0 {
		rd := h.sim.S.Rand("nemesis/diskstall")
		for _, m := range h.machines {
			for i, d := range m.m.Disks { // each disk on its own ([mounts])
				disk, ok := d.(device.Staller)
				if !ok {
					continue // it can't stall
				}
				if rd.Float64() >= sw.DiskStallShare {
					continue
				}
				dir := m.m.Dirs[i]
				var stall func()
				stall = func() {
					drop := fire("disk stall")
					if !m.Dead() && !m.lost {
						lo := min(100*time.Millisecond, sw.DiskStallMax/10)
						d := time.Duration(float64(lo) * math.Pow(float64(sw.DiskStallMax)/float64(lo), rd.Float64()))
						d = min(d, end.Sub(w.Now()))
						if d > 0 && !drop {
							done("disk stall")
							h.Logf("nemesis: the disk of %s%s stalls for %v", m.Name(), mountNote(dir), d)
							h.Sometimes("a disk stalled")
							disk.Stall(d)
						}
					}
					schedule(expFrom(rd, sw.DiskStallEvery), stall)
				}
				schedule(expFrom(rd, sw.DiskStallEvery), stall)
			}
		}
	}
	if sw.MassRestartEvery > 0 && slices.ContainsFunc(h.machines, func(m *Machine) bool { return !m.neverCrash }) {
		schedule(expFrom(rm, sw.MassRestartEvery), mass)
	}
	if sw.LossEvery > 0 {
		if h.canLose == nil {
			h.Fail(errors.New("dsttest: Faults.Loss is on but the test never called OnLoss to say which machines a loss may take"))
			return
		}
		schedule(expFrom(rl, sw.LossEvery), loss)
	}
	for {
		next := end
		i := -1
		for j, e := range events {
			if e.at.Before(next) {
				next, i = e.at, j
			}
		}
		if d := next.Sub(w.Now()); d > 0 {
			w.Sleep(d)
		}
		if woke {
			// Woken by a fork that strikes: schedule each new strike a
			// moment later, then plan again.
			woke = false
			for n := h.sim.S.ForksApplied(); struck < n; struck++ {
				if h.path.Forks[struck].Strike {
					if rs == nil {
						rs = h.sim.S.Rand("nemesis/strike")
					}
					schedule(time.Duration(rs.Int64N(int64(strikePoll))), strike)
				}
			}
			continue
		}
		if i < 0 {
			return
		}
		fn := events[i].fn
		events = slices.Delete(events, i, i+1)
		fn()
	}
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
	SimTime       time.Duration
	Steps         uint64
	Wall          time.Duration
	Results       []Result // every seed run, in seed order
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
		t.Logf("seed %d: %s; %v simulated in %d steps\nfaults: %v%s%s", r.Seed, outcome(r), r.SimTime, r.Steps, r.Swarm, deviceList(r.Devices), featureList(r.Features))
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
	for i, r := range rep.Failed {
		if i == 3 && !opts.KeepGoing {
			t.Errorf("... and more failing seeds (use KeepGoing to list them all)")
			break
		}
		t.Errorf("seed %d failed: %v\nfaults: %v%s%s\ntrace: %016x\nreplay: %s", r.Seed, r.Err, r.Swarm, deviceList(r.Devices), featureList(r.Features), r.Fingerprint, replayCommand(t.Name(), r.Path))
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

// newRegistry builds a seed's fault-point registry. With Faults.Points
// off, every point is quiet (service outages still fail them).
func newRegistry(seed uint64, opts Options, swarm Swarm, cover func(string), logf func(string, ...any)) *points.Registry {
	ov := map[string]points.Config{}
	for prefix, p := range opts.Points {
		ov[prefix] = points.Config(p)
	}
	slowOnly := false
	if !opts.Faults.Points {
		if swarm.CrashLatency {
			slowOnly, ov = true, nil // latency only, as when fault points are off: no overrides
		} else {
			ov = map[string]points.Config{"": {}}
		}
	}
	r := points.New(seed, ov)
	r.SlowOnly = slowOnly
	r.Cover, r.Logf = cover, logf
	return r
}
