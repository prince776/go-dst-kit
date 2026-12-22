package dsttest

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/injector"
	"github.com/prince776/go-dst-kit/internal/lockdep"
	"github.com/prince776/go-dst-kit/internal/points"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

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

// seedRange refuses a sweep of n seeds from first, step apart, that would
// pass 2^64-1 and wrap to 0 (which is no seed: a run not started) and on
// ([seed-range-no-wrap]).
func seedRange(first uint64, n int, step uint64) error {
	if n <= 1 {
		return nil
	}
	if span := uint64(n-1) * step; step != 0 && span/step != uint64(n-1) || first > math.MaxUint64-span {
		return fmt.Errorf("dsttest: %d seeds from %d (FirstSeed, -dst.first) pass the last seed, 2^64-1, and would wrap to 0: start the sweep at %d or lower, or run fewer seeds", n, first, uint64(math.MaxUint64)-uint64(n-1)*max(step, 1))
	}
	return nil
}

// ---- running ----

// Warning is a possible escape a run went on past (see Options.StallWarn).
type Warning struct {
	// Kind is "blocked" (waiting outside the World: an escape) or "busy"
	// (computing for long, without a World operation).
	Kind string
	// What it waits on ("time.Sleep", "select", "chan receive", "lock or
	// WaitGroup", "I/O wait", "syscall"); "" for busy.
	What string
	// Task is the goroutine; Site the first frame of the program's (not
	// the runtime's or std's) it was in; Held how long it had the baton.
	Task  string
	Site  string
	Held  time.Duration
	Stack string
}

func (w Warning) String() string { return sched.Warning(w).String() }

// EscapeError fails a run: a goroutine started outside the World called a
// simulated context's Done, Err or Deadline, or code used a handle,
// socket or session of a dead process. Stack is where.
type EscapeError struct {
	Message string
	Stack   string
}

func (e *EscapeError) Error() string { return e.Message + "\n" + e.Stack }

// StallError fails a run under StrictEscapes: a goroutine blocked outside
// the World for StallWarn.
type StallError struct{ Warning Warning }

func (e *StallError) Error() string { return e.Warning.String() + "\n" + e.Warning.Stack }

// ownErrors converts the scheduler's errors (escapes, stalls, deadlocks,
// panics) to dsttest's, so a test matches them (errors.As) by the types it
// can name, and they cross from a worker as themselves.
func ownErrors(err error) error {
	var esc *sched.EscapeError
	var st *sched.StallError
	var dl *sched.DeadlockError
	var pe *sched.PanicError
	var mis *sched.MisuseError
	var lim *sched.LimitError
	switch {
	case errors.As(err, &esc) && err == error(esc):
		return &EscapeError{Message: strings.TrimSuffix(strings.TrimSuffix(esc.Error(), esc.Stack), "\n"), Stack: esc.Stack}
	case errors.As(err, &st) && err == error(st):
		return &StallError{Warning: Warning(st.Warning)}
	case errors.As(err, &dl) && err == error(dl):
		return &DeadlockError{Message: dl.Error()}
	case errors.As(err, &pe) && err == error(pe):
		return &PanicError{Task: pe.Task, Value: pe.Value, Stack: pe.Stack}
	case errors.As(err, &mis) && err == error(mis):
		return &MisuseError{Message: strings.TrimSuffix(strings.TrimSuffix(mis.Error(), mis.Stack), "\n"), Stack: mis.Stack}
	case errors.As(err, &lim) && err == error(lim):
		return &LimitError{Message: lim.Error()}
	}
	return err
}

func ownWarnings(ws []sched.Warning) []Warning {
	out := make([]Warning, len(ws))
	for i, w := range ws {
		out[i] = Warning(w)
	}
	return out
}

// Result is one seed's run.
type Result struct {
	// notRun: dst why's wall budget ended before the run started.
	notRun bool
	Seed   uint64
	Err    error
	// Warnings are possible escapes the run went on past: a goroutine
	// blocked outside the World, or busy, for StallWarn or BusyAfter of
	// wall time (each site once).
	Warnings []Warning
	// Faults are the enabled faults, each on or off in this run, with its
	// settings; Settings the run's other settings.
	Faults   []FaultState
	Settings Settings
	// Fingerprint identifies the run's history: two runs with the same
	// one took the same steps (the determinism check compares them).
	Fingerprint uint64
	Steps       uint64
	SimTime     time.Duration
	Wall        time.Duration   // the run's wall-clock time (set by the runner: Run, Sweep, Explore)
	Features    map[string]bool // the workload features the run asked about, and whether they were on
	Coverage    map[string]int
	// Path is the run's path.
	Path Path
	// ProgressMax is each progress quantity's highest value
	// (Harness.Progress).
	// Experimental: may change in a minor release.
	ProgressMax map[string]int64
	// FaultEvents is how many fault events the injector injected (a fault
	// class's turn that found a target, or a strike; Path.Drop's left
	// out), and FaultLog those events, in order: what a shrinker drops
	// (dsttest/shrink).
	FaultEvents int
	FaultLog    []FaultEvent
	// CallLog is the call faults that fired: a per-call fault a
	// component's Happens answered yes to (a built-in device's or a
	// test's own), numbered in a sequence of their own from 1, in firing
	// order, as Path.DropCalls counts them (the event log shows "inject:
	// call fault N at T: NAME on COMPONENT"); the dropped ones left out.
	// It is kept in a run that records its events (a -dst.v replay, a
	// bundle's rerun) and in dst why's runs; a sweep's results leave it
	// empty, since a lossy link fires per-call faults thousands of times.
	// Experimental: may change in a minor release.
	CallLog []FaultEvent
	// Devices are the test's own devices' descriptions of their per-seed
	// draws (sim.Describer), "db1 disk: ...", "network: ...".
	Devices []string
	// NilWorlds are the sites where a nil World fell back to the
	// host's (dst.Or), and how often (Seeds is 1), sorted by site.
	NilWorlds []NilWorld
	// Notes are the observations the run recorded (Harness.Note), in order.
	Notes []Note
	// TLog is a failed run's last lines (up to 20) logged by its T values
	// (Harness.T), their failures included, as testing shows a failing
	// test's log; nil for a run that passed.
	TLog []string
	// Kind is the failure's kind, for the kit's own errors: "always",
	// "final", "stuck", "unfinished", "deadlock", "escape", "panic",
	// "race", "misuse", "limit", "ended" (the run ended its process),
	// "leak" (leak detection found handles) or "lockorder" (lock-order
	// detection found inversions); a seed that also failed on its own
	// keeps its own kind, the findings riding with the error; "fail" for
	// any other error, "" for a pass.
	Kind string
	// What exploration and the determinism check read; they cross the
	// worker pipe in a runRecord.
	checkpoints []uint64 // the fingerprint every CheckpointEvery steps
	expect      []string // the names the setup declared with Sometimes
	unfired     []string // the faults on in the run that never fired (unfired.go)
	// watchProblems are the warnings of the watches turned off for
	// misbehaving (a run that records events: Harness.Watch).
	watchProblems []string
	// forked is how many of Path's forks the run reached (a fork whose
	// anchor never came leaves the rest unapplied).
	forked    int
	forkSteps []uint64 // the step each reached fork was applied at
	// firstMarks is the step at which each marker was first
	// reached: where an explorer forks to go further from there.
	firstMarks map[string]uint64
	// firstPairs is the step at which each interleaving pair first ran
	// (recorded only when exploring by pairs): a pair is the code site
	// where one goroutine handed off and the site where the next resumed.
	firstPairs map[uint64]uint64
	// firstStates is the step at which each abstract state (Harness.State)
	// was first reached in the run, keyed by the state's hash.
	firstStates map[uint64]uint64
	// firstProgress is the step at which each progress quantity's
	// high-water mark (Harness.Progress) first reached each level.
	firstProgress map[levelMark]uint64
	// via is, for a run Explore forked, the feature it was forked to go on
	// from: "m:NAME" a marker, "o:A then B" an order of markers, "p:HEX" a
	// pair, "s:HEX" a state, "g:NAME at level N" a progress level; empty
	// for a fresh seed or a sweep's run.
	via string
	// detection is the detection flags the run had by flag (a replay is
	// a fresh process and needs them; [replay-command]): "-dst.leaks",
	// "-dst.leaksatexit", "-dst.useafterclose", "-dst.lockdep",
	// "-dst.lockdepmax=N". Every replay line -- go test, Bazel, the
	// corpus, the JSON output, the bundle -- appends what this recorded;
	// Options' own settings the test makes itself, so they are not here.
	detection []string
	// leaks is the seed's leak-detection numbers (Options.Leaks), zero
	// with On false when detection was off. It crosses the worker pipe
	// in a resultRecord: the sweep's summary line and the cap's note are
	// built from every seed's.
	leaks leakStats
	// uac is the seed's use-after-close record (Options.UseAfterClose),
	// reporting only: nothing in it fails the seed, changes its Kind or
	// its Signature. On is false when recording was off. It crosses the
	// worker pipe in a resultRecord.
	uac uacStats
	// lockdep is the seed's lock-order-detection numbers
	// (Options.Lockdep), zero with On false when detection was off. It
	// crosses the worker pipe in a resultRecord: the sweep's summary line
	// and the edge cap's note are built from every seed's.
	lockdep lockdep.Stats
	// race is the seed's race-detection numbers (Options.Race), zero
	// with On false when it had none. It crosses the worker pipe in the
	// result record.
	race raceStats
	// devTypes is the run's device types (race detection's filter:
	// [race-device-package]), set in a race pass only.
	devTypes []string
	// lockdepStale is the seed's excuse entries (Options.LockdepExcuse)
	// that excused nothing in it; the sweep's stale note reports an entry
	// once only when no seed used it, so lockdepUsed goes alongside.
	lockdepStale []string
	// lockdepUsed is the seed's excuse entries that excused at least one
	// cycle: the sweep's stale note is over the whole sweep, and an entry
	// any seed used is not stale.
	lockdepUsed []string
	stepLog     []sched.StepRecord // every step, when recorded (pinpoint)
	links       []bundle.Link      // what woke each goroutine whose I/O call waited, in a recording run with links on (the bundle's)
	vlog        string             // a replay's -dst.v event log, from the worker it ran in (race detection)
	checks      []string           // the Always and Final checks the harness registered
	// downed are the hosts the test itself powered off (Host.PowerOff
	// from its own code, not a fault's), for the faults line.
	downed []string
	sites  map[uint64]string // the names of stepLog's sites, from the process it ran in
}

// FaultEvent is one fault the injector injected: its number N (as
// Path.Drop counts), its class (the fault's name, or "strike"), and when,
// from the fault phase's start.
type FaultEvent struct {
	N     int
	Class string
	At    time.Duration
	// Step is the scheduler's step it fired in (or, from a timer, the
	// step before it): where dst why looks for single changes.
	// Experimental: may change in a minor release.
	Step uint64 `json:",omitempty"`
}

// RunSeed runs one seed, in this process, and returns its result. logf,
// if set, receives the event log.
//
// A run leaves the goroutines that didn't return parked for good, in the
// process it ran in: a test running many seeds runs them with Sweep, or a
// runner, whose worker processes are replaced as those pile up.
func RunSeed(seed uint64, opts Options, setup func(h *Harness), logf func(format string, args ...any)) Result {
	return RunPath(Path{Seed: seed}, opts, setup, logf)
}

// RunPath runs one path (a seed, with forks), in this process, and
// returns its result: as a runner's worker would (its Err through the
// same encoding: the kit's error types kept, the program's as text). See
// RunSeed.
func RunPath(p Path, opts Options, setup func(h *Harness), logf func(format string, args ...any)) Result {
	res := runPath(p, opts, setup, logf)
	rr, err := decodeResult(encodeResult(resultRecord{R: res, Checks: res.checks, Steps: res.stepLog}))
	if err != nil {
		panic("dsttest: a result's encoding: " + err.Error())
	}
	return rr.R
}

func runSeed(seed uint64, opts Options, setup func(h *Harness), logf func(format string, args ...any)) Result {
	return runPath(Path{Seed: seed}, opts, setup, logf)
}

// runPath runs one path. The root seed
// decides the configuration (faults, features, points, clocks); forks
// reseed only the choices.
func runPath(path Path, opts Options, setup func(h *Harness), logf func(format string, args ...any)) Result {
	return runPathRec(path, opts, setup, logf, nil)
}

// lockdepConfigErr is the error in the run's lockdep settings, if any: a
// malformed LockdepExcuse entry, or a negative edge cap
// (Options.LockdepMaxOrders; -dst.lockdepmax wins when set). It names
// the bad entry or knob. It holds whether or not detection is on: the
// settings are checked as written.
func lockdepConfigErr(opts Options) error {
	_, err := lockdep.NewWithExcuses(opts.LockdepExcuse, lockdepMaxOrders(opts))
	return err
}

// lockdepMaxOrders is the run's edge cap setting: -dst.lockdepmax when
// set, else Options.LockdepMaxOrders (0: the default).
func lockdepMaxOrders(opts Options) int {
	if *flagLockdepMax != 0 {
		return *flagLockdepMax
	}
	return opts.LockdepMaxOrders
}

// runPathRec is runPath with a recorder (a failure bundle's rerun): it
// takes the run's log in place of logf.
func runPathRec(path Path, opts Options, setup func(h *Harness), logf func(format string, args ...any), rec *recorder) Result {
	seed := path.Seed
	opts.defaults()
	if opts.atStep != 0 || opts.breakAt != 0 {
		opts.recordSteps = true // the wakers are recorded with the steps
	}
	// A malformed LockdepExcuse entry or a negative cap is also caught
	// here for a caller that runs one seed itself (RunSeed, RunPath); the
	// sweeps catch it once before any seed or worker starts, in
	// newRunner ([lockdep-excuse-malformed]).
	if err := lockdepConfigErr(opts); err != nil {
		panic("dsttest: " + err.Error())
	}
	settings := drawSettings(seed, opts.FaultPhase+opts.RecoveryPhase)
	if opts.ExactTime {
		settings.WorkChance, settings.WorkMax = 0, 0
	}
	if !opts.Start.IsZero() {
		settings.Start = opts.Start
	}
	h := &Harness{opts: opts, settings: settings, seed: seed, path: path,
		checkState: checkState{cover: map[string]int{}, rec: rec}, faultState: faultState{maxDown: -1, maxCut: -1}}
	if rec != nil {
		rec.h, logf = h, rec.logf
	}
	h.watching = logf != nil // a run that records events logs its watches' changes and its markers (Watch)
	if n, ok := opts.Faults.MaxDown(); ok {
		h.maxDown = max(n, 0)
	}
	if n, ok := opts.Faults.MaxCut(); ok {
		h.maxCut = max(n, 0)
	}
	hooks := &devenv.Hooks{
		Mark:   func(marker string) { h.Mark(marker) },
		Spared: func(name string) bool { return h.spared[name] },
		PowerLoss: func(host, fault string, call int) bool {
			m := h.hostNamed(host)
			if m == nil {
				return true
			}
			// A device's CrashSelf is a fault's: never on a NeverCrash host,
			// nor once the fault phase is over ([never-crash]), whatever the
			// device's per-call fault declares.
			if m.neverCrash || h.faults == nil || !h.faults.Active {
				h.Logf("inject: %s would lose power inside an I/O call: refused (%s)", m.Name(), map[bool]string{true: "NeverCrash", false: "the fault phase is over"}[m.neverCrash])
				return false
			}
			if !h.mayGoDown(m) {
				h.Logf("inject: %s would lose power inside an I/O call: refused (MaxDown)", m.Name())
				return false
			}
			h.inject.As(injector.Cause{Fault: fault, Call: call}, func() { h.tagHost(m) })
			h.restartAfterPowerLoss(m)
			return true
		},
	}
	if opts.breakAt != 0 && opts.onBreak == nil { // a debugger's run: its state afresh
		debugBegin()
		defer debugEnd()
	}
	if opts.envBudget > 0 && (opts.watchdog == 0 || opts.watchdog > opts.envBudget) {
		opts.watchdog = opts.envBudget // a hung step ends the capture at its budget too
	}
	started := time.Now()
	var hc *heapCheck
	if opts.heapLimit > 0 && !opts.racePass {
		hc = newHeapCheck(opts.heapLimit)
	}
	var newNet func(env *devenv.Env) device.Network
	if opts.Network != nil {
		newNet = func(env *devenv.Env) device.Network { return opts.Network(env) }
	}
	// LeaksAtExit implies Leaks: its report includes the unreachable
	// handles' ([leaks-at-exit-reports]). UseAfterClose alone only tracks.
	leaksAtExit := opts.LeaksAtExit || *flagLeaksAtExit
	leaksOn := opts.Leaks || *flagLeaks || leaksAtExit
	h.sim = simworld.New(simworld.Options{
		Hooks:            hooks,
		NewNet:           newNet,
		Seed:             seed,
		Logf:             logf,
		MaxTime:          opts.FaultPhase + opts.RecoveryPhase + time.Hour,
		MaxSteps:         opts.MaxSteps,
		StallWarn:        opts.stallAfter(opts.StallWarn),
		BusyAfter:        opts.stallAfter(opts.BusyAfter),
		StrictEscapes:    opts.StrictEscapes || *flagStrict,
		Leaks:            leaksOn,
		LeaksAtExit:      leaksAtExit,
		UseAfterClose:    opts.UseAfterClose || *flagUseAfterClose,
		Lockdep:          opts.Lockdep || *flagLockdep,
		Links:            opts.links,
		LockdepExcuse:    opts.LockdepExcuse,
		LockdepMaxOrders: lockdepMaxOrders(opts),
		Net:              settings.net(),
		Faults:           opts.Faults,
		FaultRun:         fault.Run{FaultPhase: opts.FaultPhase},
		PCTDepth:         settings.PCTDepth,
		PCTHorizon:       settings.PCTHorizon,
		WorkChance:       settings.WorkChance,
		WorkMax:          settings.WorkMax,
		Start:            settings.Start,
		Procs:            settings.GOMAXPROCS,
		CPUs:             settings.NumCPU,
		Forks:            path.schedForks(),
		Swaps:            path.schedSwaps(),
		RunnableFrom:     opts.runnableFrom,
		RunnableTo:       opts.runnableTo,
		Pairs:            opts.recordPairs,
		RecordSteps:      opts.recordSteps,
		BreakAt:          opts.breakAt,
		AtStep:           opts.atStep,
		OnAt:             func(t *sched.Task) { h.atCapture(t) },
		OnBreak:          opts.breakHook(h),
		Watchdog:         opts.watchdogFor(),
		AfterStep: betweenSteps(opts, func() error {
			if opts.envBudget > 0 && time.Since(started) > opts.envBudget {
				return errEnvBudget
			}
			if hc != nil {
				if err := hc.step(); err != nil {
					return err
				}
			}
			for _, a := range h.always {
				if err := a.fn(); err != nil {
					if h.rec != nil {
						h.rec.failing(h, funcSite(a.fn))
					}
					return &InvariantError{Name: a.name, Err: err}
				}
			}
			if h.watching {
				h.pollWatches()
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
						h.firstProgress = map[levelMark]uint64{}
					}
					h.firstProgress[levelMark{p.name, h.progressTop[i]}] = h.sim.S.Steps()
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
		}),
	})
	// Fault-point firings count as coverage, but aren't markers: they
	// look rare (the swarm turns points off) and forking from them rarely
	// leads anywhere; exploration guides on the test's own markers.
	h.faults = h.sim.Faults
	strikes := make([]bool, len(h.path.Forks))
	for i, f := range h.path.Forks {
		strikes[i] = f.Strike
	}
	h.inject = injector.NewLoop(h.sim.S, injEnv{h}, injector.Config{Phase: opts.FaultPhase, Drop: h.path.Drop, Strikes: strikes}, h.faults.Entries)
	if l, ok := dst.As[device.LatencyReporter](h.sim.Net); ok {
		if sched.RaceSim() {
			h.settings.MinLatency, h.settings.MeanLatency = devmark.Ret0x2(h.sim.S, l.Latency) // race detection: device code
		} else {
			h.settings.MinLatency, h.settings.MeanLatency = l.Latency() // a latency spike's included
		}
	}
	h.faults.Fire = func(c *injector.Call) { h.coverAdd(c.Marker) }
	if len(h.path.DropCalls) > 0 {
		h.faults.DropCalls = map[int]bool{}
		for _, n := range h.path.DropCalls {
			h.faults.DropCalls[n] = true
		}
	}
	h.faults.Numbered = h.callFault
	for _, p := range h.faults.Resolved.Problems {
		h.Fail(errors.New("dsttest: Options.Faults: " + p))
	}
	var problem string
	h.points, problem = newRegistry(seed, opts, h.faults, func(name string) { h.coverAdd(name) }, h.Logf)
	if problem != "" {
		h.Fail(errors.New(problem))
	}
	h.requirePatterns(opts.Faults)
	h.points.Gate = func(caller, svc string) points.Gate {
		if m := h.hostNamed(svc); m != nil && m.service {
			return gate{h, caller, svc, m}
		}
		return nil
	}
	h.points.NewRand = h.sim.S.Rand // per-call decisions fork with the run
	h.points.ExactWork = opts.ExactTime
	h.sim.S.Points = h.points
	h.sim.S.OnPanic = h.panicked
	h.test = h.sim.Machine("test")
	h.test.M.OnCrash(func() {
		if code, ok := h.test.M.Exited(); ok {
			h.Fail(fmt.Errorf("w.Exit(%d) from the test's own goroutines (h.Go, setup): it ends the test's process, the workload with it; exit a host's process", code))
		}
	})
	r := h.sim.RunOn(h.test, func(w *dst.World) {
		// Faulty before setup runs: a goroutine setup starts (h.Go, a
		// host's) may run before setup returns, and must find the
		// phase its loop waits for ([workload-never-sees-setup]). The
		// faults themselves start when setup returns.
		h.phase = Faulty
		h.root = sched.CurrentTask()
		h.sim.S.KeepExact()
		setup(h)
		h.setupDone = true
		h.points.SetActive(true)
		h.inject.Run(w.Sleep)
		h.points.SetActive(false) // and every outage with it
		h.faults.Active = false   // no per-call fault fires from now on
		h.phase = Recovery
		h.sim.S.StopWork()
		if sched.RaceSim() {
			devmark.Call(h.sim.S, h.sim.Net.StopFaults) // race detection: device code
		} else {
			h.sim.Net.StopFaults() // first, so the last heal resets nothing
		}
		h.Heal()
		for _, m := range h.hosts {
			for _, d := range m.m.Disks {
				if sched.RaceSim() {
					devmark.Call(h.sim.S, d.StopFaults)
				} else {
					d.StopFaults() // no more power loss inside I/O
				}
			}
			// Every process of every host that isn't lost runs again:
			// thawed, then restarted if dead, sidecars included
			// ([recovery-phase]).
			m.Resume()
			m.PowerOn()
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
		// Race detection: Final checks look at the state the workload
		// left; the kit's wait for its end is hidden, so order it here
		// (nothing without it).
		h.sim.S.RaceJoinAll()
		for _, f := range h.final {
			if err := f.fn(w); err != nil {
				if h.rec != nil {
					h.rec.failing(h, funcSite(f.fn))
				}
				h.Fail(&FinalError{Name: f.name, Err: err})
				return
			}
		}
		h.tb.cleanup() // the checks passed: the T cleanups ([tb-cleanup-lifo])
	})
	if isAtStopped(r.Err) {
		r.Err = nil // stopped on purpose at -dst.at's step: not a failure
	}
	atEnded(opts, r.Steps, h.sim.S.StepLog())
	if hc != nil && r.Err == nil {
		r.Err = hc.sample() // what the run still holds at its end
	}
	tlog := h.tb.finish()
	if rec != nil {
		rec.done(h)
	}
	res := Result{Seed: seed, Err: ownErrors(r.Err), Warnings: ownWarnings(r.Warnings), Faults: faultStates(h.faults, h.sim.S), Settings: h.settings, Fingerprint: r.Fingerprint, checkpoints: r.Checkpoints,
		Steps: r.Steps, SimTime: r.SimTime, Coverage: h.cover, expect: h.expect, Features: h.features,
		Path: path, forked: h.sim.S.ForksApplied(), forkSteps: h.sim.S.ForkSteps(), firstMarks: h.sim.S.FirstMarks(), firstPairs: h.sim.S.FirstPairs(),
		firstStates: h.firstStates, firstProgress: h.firstProgress, ProgressMax: h.progressMax,
		FaultEvents: len(h.faultsDone), FaultLog: h.faultsDone, CallLog: h.callsDone, Devices: h.describe(), NilWorlds: nilWorlds(h.sim.S.NilWorlds()), stepLog: h.sim.S.StepLog()}
	if lg := h.sim.Links(); lg != nil {
		res.links = lg.Rows()
	}
	// Lock-order detection (Options.Lockdep): the run's numbers go into
	// the seed's record (the sweep's summary line and the edge cap's note
	// are built from them), and the findings the run collected fail the
	// seed at its end. A seed that failed on its own keeps its failure: it
	// decides the Kind, and the cycles travel with it, the message showing
	// both ([lockdep-joins-seed-failure]).
	res.lockdep = h.sim.LockdepStats()
	res.lockdepStale = h.sim.LockdepStaleExcuses()
	res.lockdepUsed = h.sim.LockdepUsedExcuses()
	if report := h.sim.LockdepReport(); report != "" {
		res.Err = joinFinding(res.Err, "lockorder", report)
	}
	if res.Err != nil {
		res.Kind = failureOf(res.Err).Kind
	}
	res.unfired = unfired(h.faults, h.cover)
	res.Notes = h.notes
	res.watchProblems = h.watchProblems
	if res.Err != nil {
		res.TLog = tlog
	}
	for _, a := range h.always {
		res.checks = append(res.checks, a.name)
	}
	for _, f := range h.final {
		res.checks = append(res.checks, f.name)
	}
	res.checks = append(res.checks, h.failChecks...)
	res.downed = h.downed
	// The detection flags the run had by flag, recorded for the replay
	// lines ([replay-command]): a replay is a fresh process, and
	// the Options' own settings the test makes itself.
	// Race detection was on (a -race build's worker): the replay needs
	// -race, a build flag, which replayLine puts first.
	res.detection = detectionFlags(sched.RaceSim())
	if opts.UseAfterClose || *flagUseAfterClose {
		res.uac = uacStats{On: true, Report: h.sim.Resources().UACRecord()}
	}
	// Leak detection ([leaks-unreachable-while-open]): the end is judged
	// before Release, which drops the scheduler's pending timers: a
	// handle only a pending callback reaches (w.AfterFunc(idle, func(){
	// f.Close() }), the reaper idiom) is still reachable, as it is at an
	// incarnation's end ([leak-judged-at-end]). A run the watchdog
	// aborts (Aborted, below) isn't judged: its last goroutine may
	// still be running, and its report is dropped.
	if opts.racePass {
		res.devTypes = h.sim.DeviceTypes()
	}
	var leakReport string
	var leakSt leakStats
	if leaksOn {
		leakReport, leakSt = leakCheck(h.sim.Resources(), leaksAtExit)
	}
	// The Result is complete: parked goroutines keep shells ([released-runs-hollow]).
	if h.sim.Release() {
		for _, fn := range h.onRelease {
			fn()
		}
		h.release()
	}
	if leaksOn && !h.sim.S.Aborted() {
		res.leaks = leakSt
		if leakReport != "" {
			res.Err = joinFinding(res.Err, "leak", leakReport)
			res.Kind = failureOf(res.Err).Kind
			res.TLog = tlog
		}
	}
	return res
}

// Sweep runs the seeds of test t and returns the report (see runner for
// where they run), for a test that judges the report itself: a planted
// bug, a measurement. It runs opts as written: -dst.seeds, -dst.first and
// -dst.keepgoing shape Run alone, and Sweep logs that it kept its own
// numbers when one is set ([seed-flags-shape-run]). A sweep that checks
// the system is correct is a Run.
//
// A test may assert on one Sweep's report before its next: a planted
// bug's sweep must fail, then the fix's must pass. In the later sweep's
// workers, the earlier call returns the report it returned here
// ([worker-replays-earlier]).
func Sweep(t testing.TB, opts Options, setup func(h *Harness)) Report {
	t.Helper()
	k, skip := beginCall(t, "Sweep")
	if skip {
		return Report{}
	}
	opts.call = k
	keptOwnSeeds(t, "Sweep", opts)
	if opts.Explore.Runs > 0 || *flagExplore > 0 {
		o := opts
		o.defaults()
		t.Logf("dsttest: this Sweep sweeps its %d seeds and doesn't explore: Options.Explore.Runs and -dst.explore guide Run, Explore and Plants", o.Seeds)
	}
	r := newRunner(t, opts, setup)
	defer r.Close()
	if r.skip {
		return r.replayed()
	}
	rep := r.sweep()
	for _, d := range rep.Nondeterministic {
		t.Logf("%v", d) // the test judges the report; where the runs differed, as Run says ([nondeterminism-located])
	}
	r.surface(rep, true)
	return r.done(rep)
}

// surface gives the detectors' output of a report to the user, as Run
// does for its own: the leak, use-after-close and lock-order summary
// lines, and with
// -dst.json the seed records (use_after_close among them). Sweep,
// Explore and Plants call it for the report they return; Run has its
// own copy of the lines in its report order ([uac-reports-not-fails]).
// Plants passes stale false: each of its sweeps runs with a different
// plant, so an excuse a planted cycle uses is unused in the base sweep
// and would be called stale there when it is not.
func (r *runner) surface(rep Report, stale bool) {
	r.t.Helper()
	for _, line := range surfaceLines(rep, stale) {
		r.t.Logf("%s", line)
	}
	if *flagJSON != "" {
		if err := writeJSON(*flagJSON, r.t.Name(), r.opts.call-1, rep, nil); err != nil {
			r.t.Errorf("dsttest: -dst.json: %v", err)
		}
	}
}

// surfaceLines is surface's text: the leak, use-after-close and
// lock-order lines, without the stale-excuse notes when stale is false.
func surfaceLines(rep Report, stale bool) []string {
	var out []string
	out = append(out, leakLines(rep)...)
	out = append(out, uacLines(rep)...)
	for _, line := range lockdepLines(rep) {
		if !stale && strings.HasPrefix(line, lockdepStalePrefix) {
			continue
		}
		out = append(out, line)
	}
	return append(out, raceLines(rep)...)
}

func (r *runner) sweep() Report {
	opts := r.opts
	if err := seedRange(opts.FirstSeed, opts.Seeds, 1); err != nil {
		r.t.Fatalf("%v", err)
	}
	start := time.Now()
	paths := make([]Path, 0, r.shard.count(opts.Seeds))
	for i := range opts.Seeds {
		if r.shard.has(i) { // Bazel's shards: every seed is exactly one shard's ([shard-splits-seeds])
			paths = append(paths, Path{Seed: opts.FirstSeed + uint64(i)})
		}
	}
	results, divs := r.runAll(paths, opts.DeterminismChecks, false)
	rep := aggregate(opts, results, divs)
	if r.shard.on() || rep.Runs == 1 {
		rep.NeverHappened = dropUnsure(rep.NeverHappened)
	}
	rep.Wall = time.Since(start)
	if r.cut {
		first := uint64(0)
		for i, res := range results {
			if res.Seed == 0 {
				first = paths[i].Seed
				break
			}
		}
		// A failure that stopped the sweep is its report, unless seeds in
		// flight were cut off too.
		if first != 0 && (len(r.unfinished) > 0 || !(len(rep.Failed) > 0 && !opts.KeepGoing)) {
			rep.NotRun = len(paths) - rep.Runs
			r.t.Errorf("%s%s", cutNote(rep.Runs, len(paths), first, r.deadline), r.unfinishedNote())
		}
	}
	return rep
}

// Run sweeps seeds as a test, failing t for failing seeds, nondeterminism
// and behaviours that never happened, and returns the report. It is the
// test's sweep: -dst.seeds, -dst.first and -dst.keepgoing override its
// Options (and no other sweep's: [seed-flags-shape-run]). With -dst.seed
// or -dst.path it runs that one path instead (with -dst.v, printing its
// event log).
func Run(t testing.TB, opts Options, setup func(h *Harness)) (rep Report) {
	t.Helper()
	k, skip := beginCall(t, "Run")
	if skip {
		return Report{}
	}
	opts.call = k
	if *flagWhy != "" { // dst why: the request names the path
		return whyRun(t, opts, setup)
	}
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
		var err error
		if opts.breakAt, opts.debug, err = resolveBreakAt(*flagBreakAt, *flagMomentsFrom, *flagFrom); err != nil {
			t.Fatalf("%v", err)
		}
		opts.testName = t.Name()
		opts.envBudget = envBudgetAsked()
		if opts.breakAt != 0 { // one debugger's run at a time ([breakat-state-per-run])
			debugMu.Lock()
			defer debugMu.Unlock()
		}
		// A failing replay writes its bundle as a sweep does, unless it is
		// one of the tools' own runs (a debugger, a state capture, the
		// environment capture) or bundles are off ([replay-writes-bundle]).
		var rn *runner
		if opts.breakAt == 0 && *flagAt == 0 && opts.envBudget == 0 && bundleDir(t.Name(), k, path) != "" {
			opts.replayOf = k
			if execution.IsWorker() && os.Getenv(replayBundleEnv) == strconv.Itoa(k) {
				o := opts
				o.Parallel = 1
				newRunner(t, o, setup) // the worker of the bundle's rerun: serves, and exits
			}
		}
		t0 := time.Now()
		if *flagAt != 0 {
			chk, err := parseAtHash(*flagAtHash)
			if err != nil {
				t.Fatalf("%v", err)
			}
			opts.atStep, opts.atCheck, opts.atOut = *flagAt, chk, &bundle.At{}
		}
		failed := treeFailed(t, false)
		f0, own0 := failed(), t.Failed()
		var r Result
		if raceInWorkers(opts) && execution.Supported() && !*flagInProcess && !opts.inProcess && opts.breakAt == 0 && opts.atStep == 0 && t.Name() != "" {
			// Race detection runs in worker processes: the path runs in
			// one, as a sweep's seeds do, and its event log (-dst.v) comes
			// back with its result.
			o := opts
			o.Parallel = 1
			rn = newRunner(t, o, setup) // in the worker: serves, and exits
			defer rn.Close()
			r = rn.Run([]Path{path}, variant{})[0]
			if logf != nil {
				fmt.Fprint(os.Stdout, r.vlog)
			}
		} else {
			why := ""
			switch {
			case opts.breakAt != 0:
				why = "-dst.breakat stops this process in a debugger"
			case *flagInProcess:
				why = "-dst.inprocess"
			case !execution.Supported() || opts.inProcess || t.Name() == "":
				why = inProcessWhy(opts, t)
			}
			raceNote(t, opts, why)
			r = RunPath(path, opts, setup, logf)
			if opts.breakAt != 0 && opts.onBreak == nil && !debugTrapped {
				fmt.Fprintf(os.Stderr, "dst: the run ended before step %d: this code no longer plays the bundle's run (or the step is past its end), so there is nothing to stop at\n", opts.breakAt)
			}
		}
		if !f0 && r.Err == nil && failed() {
			r.Err = outerFailed(!own0 && t.Failed())
		}
		writeEnvSetBy()
		if opts.envBudget > 0 && time.Since(t0) >= opts.envBudget {
			// The environment capture reads this line ([env-capture-bounded]).
			fmt.Fprintf(os.Stdout, "%sthe replay stopped after %v, at step %d of the run\n", execution.EnvStoppedMark, opts.envBudget, r.Steps)
		}
		if opts.atStep != 0 {
			// -dst.at: the state at the step, not a seed's record, goes to -dst.json.
			if *flagJSON == "" {
				t.Fatalf("dsttest: -dst.at needs -dst.json: where the state at the step is written")
			}
			opts.atOut.Test = t.Name()
			if err := writeAt(*flagJSON, opts.atOut); err != nil {
				t.Fatalf("dsttest: -dst.at: %v", err)
			}
			if r.Err != nil {
				t.Fatalf("seed %d: %v", r.Seed, r.Err)
			}
			return Report{FirstSeed: r.Seed, Runs: 1, Results: []Result{r}}
		}
		if len(r.Path.Forks) > 0 && r.forked < len(r.Path.Forks) {
			t.Logf("path %v: only %d of its %d forks were reached (the code changed since it was found?)", r.Path, r.forked, len(r.Path.Forks))
		}
		t.Logf("seed %d: %s; %v simulated in %d steps\nfaults: %s\nsettings: %v%s%s\ntrace: %016x", r.Seed, outcome(r), r.SimTime, r.Steps, faultsReport(r), r.Settings, deviceList(r.Devices), featureList(r.Features), r.Fingerprint)
		for _, w := range nilWorldWarnings(Report{Runs: 1, NilWorlds: r.NilWorlds}) {
			t.Logf("%s", w)
		}
		for _, w := range r.watchProblems { // [watch-never-fails-the-run]
			t.Logf("%s", w)
		}
		one := Report{Runs: 1, Results: []Result{r}}
		for _, lines := range [][]string{leakLines(one), uacLines(one), lockdepLines(one), raceLines(one)} {
			for _, line := range lines {
				t.Logf("%s", line)
			}
		}
		where, bundles := "", map[string]string{}
		if r.Err != nil && opts.replayOf != 0 && !execution.IsWorker() {
			if rn == nil {
				o := opts
				o.Parallel = 1
				rn = newRunner(t, o, setup)
				defer rn.Close()
			}
			env, note, dir := rn.failureBundle(t.Name(), k, r)
			where = env.note + note
			if dir != "" {
				bundles[r.Path.String()] = dir
			}
		}
		if *flagJSON != "" {
			one := Report{FirstSeed: r.Seed, Runs: 1, Results: []Result{r}}
			if r.Err != nil {
				one.Failed = []Result{r}
			}
			if err := writeJSON(*flagJSON, t.Name(), k-1, one, bundles); err != nil {
				t.Errorf("dsttest: -dst.json: %v", err)
			}
		}
		if r.Err != nil {
			t.Fatalf("seed %d: %v%s", r.Seed, r.Err, where)
		}
		return Report{FirstSeed: r.Seed, Runs: 1, Coverage: r.Coverage, NilWorlds: r.NilWorlds, SimTime: r.SimTime, Steps: r.Steps, Results: []Result{r}}
	}
	if *flagAt != 0 {
		t.Fatalf("dsttest: -dst.at needs -dst.seed or -dst.path: it stops one run")
	}
	if *flagBreakAt != "" {
		t.Fatalf("dsttest: -dst.breakat needs -dst.seed or -dst.path: it stops one run")
	}
	opts.runFlags()
	cappedBy := ""
	if opts.Parallel == 0 && *flagParallel == 0 {
		if n, capped := defaultParallel(); capped {
			cappedBy = fmt.Sprintf(", %d workers, not %d: a quarter of this machine's %d MiB memory holds %d at %d MiB each (-dst.parallel overrides)", n, runtime.GOMAXPROCS(0), execution.PhysicalMemory()>>20, n, execution.WorkerHeapRef>>20)
		}
	}
	run := newRunner(t, opts, setup)
	if run.skip {
		return run.replayed() // a worker's earlier call: see runner
	}
	var why string
	if run.shard, why = processShard(); why != "" {
		t.Logf("%s", why)
	}
	defer run.Close()
	defer func() { run.done(rep) }()
	call := k - 1
	if *flagCorpus {
		replayCorpus(t, t.Name(), run, *flagSave)
	}
	rep = run.sweepOrExplore()
	if *flagSave {
		saveFailures(t, t.Name(), run.opts, rep)
	}
	if run.shard.on() {
		t.Logf("%s: the %d seeds of %d from %d that are this shard's", run.shard, rep.Runs, run.opts.Seeds, rep.FirstSeed)
	}
	for _, line := range leakLines(rep) {
		t.Logf("%s", line)
	}
	for _, line := range uacLines(rep) {
		t.Logf("%s", line)
	}
	t.Logf("%d seeds from %d: %v simulated in %v (%.0fx), %d steps%s", rep.Runs, rep.FirstSeed, rep.SimTime.Round(time.Millisecond), rep.Wall.Round(time.Millisecond), float64(rep.SimTime)/float64(max(rep.Wall, 1)), rep.Steps, cappedBy)
	if len(rep.Coverage) > 0 {
		t.Logf("coverage (seeds that reached it, and times summed over seeds):%s", coverageTable(rep))
	}
	for _, line := range emptySweepNotes(rep, run.shard.on()) {
		t.Logf("%s", line)
	}
	if line := statesLine(rep); line != "" {
		t.Logf("%s", line)
	}
	for _, line := range lockdepLines(rep) {
		t.Logf("%s", line)
	}
	for _, line := range raceLines(rep) {
		t.Logf("%s", line)
	}
	for _, w := range nilWorldWarnings(rep) {
		t.Logf("%s", w)
	}
	for _, e := range rep.Stalls {
		hint := "a blocked goroutine waits in real time: replace the wait with the World's (w.Sleep, a World timer or channel), or -dst.strict fails it"
		if e.Kind == "busy" {
			hint = "a slow step, not an escape; raise BusyAfter on a slow machine"
		}
		t.Logf("warning, in %d seeds (first %d): %v\n%s\n%s", e.Seeds, e.First, e.Warning, hint, e.Stack)
	}
	// env is this Run's, for its replay lines ([env-per-test]).
	var env testEnv
	bundles := map[string]string{} // for -dst.json
	for i, r := range rep.Failed {
		if i == 3 && !run.opts.KeepGoing { // run.opts: -dst.keepgoing too
			t.Errorf("... and more failing seeds (use KeepGoing to list them all)")
			break
		}
		where := ""
		var end *EndedError
		if i == 0 && errors.As(r.Err, &end) && end.hung() && !run.cutoff.IsZero() && !time.Now().Before(run.cutoff) {
			// Running it again would hang past the test's own deadline,
			// and lose this report.
			where = "\nbundle: none: the seed was still running when the test's time was up: no time to run it again"
		} else if i == 0 { // the first failing seed's bundle ([bundle-replays])
			var note, dir string
			env, note, dir = run.failureBundle(t.Name(), k, r)
			where = env.note + note
			if dir != "" {
				bundles[r.Path.String()] = dir
			}
		}
		byHand := bundle.SetByHand(env.vars)
		if byHand != "" {
			byHand = "\n" + byHand
		}
		t.Errorf("seed %d failed: %v\nfaults: %s\nsettings: %v%s%s\ntrace: %016x\nreplay: %s%s%s%s", r.Seed, r.Err, faultsReport(r), r.Settings, deviceList(r.Devices), featureList(r.Features), r.Fingerprint, bundle.ReplayWithEnv(env.vars, replayCommand(t.Name(), k, r.Path, r.detection)), byHand, where, tlogReport(r.TLog))
	}
	if *flagJSON != "" {
		if err := writeJSON(*flagJSON, t.Name(), call, rep, bundles); err != nil {
			t.Errorf("dsttest: -dst.json: %v", err)
		}
	}
	for _, d := range rep.Nondeterministic {
		t.Error(d)
	}
	for _, e := range rep.NeverHappened {
		t.Error(neverMsg(e))
	}
	return rep
}

// failureBundle writes the bundle of the failing res, of test's call-th
// Run: the environment its replay read, what the report says about the
// bundle, and its directory ("" if there is none).
func (r *runner) failureBundle(test string, call int, res Result) (env testEnv, note, dir string) {
	// The environment capture (the replay line names what it read:
	// [bundle-names-env]) runs beside the bundle's rerun: two replays of
	// one path, in processes of their own, at once
	// ([env-capture-bounded]).
	envc := make(chan testEnv, 1)
	go func() { envc <- recordEnv(test, call, res) }()
	dir, err := r.bundle(res)
	env = <-envc
	switch {
	case err != nil:
		return env, "\nbundle: none: " + err.Error(), ""
	case dir == "":
		return env, "", ""
	}
	if err := addEnvToBundle(dir, env); err != nil {
		note = "\nenvironment: not in the bundle: " + err.Error()
	}
	return env, note + "\nbundle: " + dir + " (dst explain " + dir + ")" + bundleNote(dir) + bundleWarnings(dir), dir
}

// tlogReport is a failing seed's T log for its report: the last lines
// its T values logged, as testing shows a failing test's log.
func tlogReport(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return fmt.Sprintf("\nT log (last %d lines):\n    %s", len(lines), strings.Join(lines, "\n    "))
}

// IsDeadlock reports whether err is a deadlock report: every goroutine
// blocked (a DeadlockError), or workload goroutines stuck for good (a
// StuckError naming them; "unfinished", merely slow, isn't one).
func IsDeadlock(err error) bool {
	var d *DeadlockError
	var s *StuckError
	return errors.As(err, &d) || (errors.As(err, &s) && len(s.Stuck) > 0)
}

// paused is how long the watchdog and stall warnings wait under
// -dst.breakat: a debugger's pause stops the simulation, not the clock.
const paused = 1000 * time.Hour

func (o Options) breakHook(h *Harness) func(ended bool) {
	var start func()
	switch {
	case o.breakAt == 0:
		return nil
	case o.onBreak != nil:
		start = o.onBreak
	default:
		start = h.debugHook(o.debug)
	}
	return func(ended bool) {
		if !ended {
			start()
		} else if o.onBreak == nil {
			debugStepEnded() // a debugger's run only ([debug-step-is-true])
		}
	}
}

func (o Options) watchdogFor() time.Duration {
	if o.breakAt != 0 {
		return paused
	}
	return o.watchdog // zero: the scheduler's default
}

func (o Options) stallAfter(d time.Duration) time.Duration {
	if o.breakAt != 0 {
		return paused
	}
	return d
}

// detectionFlags are the -dst flags a run had that decide its outcome
// (the detectors', -dst.strict, -dst.freshpools), for its replay line; race says race detection was on (a build flag: -race first).
func detectionFlags(race bool) []string {
	var d []string
	if race {
		d = append(d, "-race")
	}
	if *flagRace {
		d = append(d, "-dst.race")
	}
	if *flagLeaks {
		d = append(d, "-dst.leaks")
	}
	if *flagLeaksAtExit {
		d = append(d, "-dst.leaksatexit")
	}
	if *flagUseAfterClose {
		d = append(d, "-dst.useafterclose")
	}
	if *flagStrict {
		d = append(d, "-dst.strict")
	}
	if *flagFreshPools {
		d = append(d, "-dst.freshpools")
	}
	if *flagLockdep {
		d = append(d, "-dst.lockdep")
	}
	if n := *flagLockdepMax; n != 0 {
		d = append(d, fmt.Sprintf("-dst.lockdepmax=%d", n))
	}
	return d
}
