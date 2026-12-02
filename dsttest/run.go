package dsttest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/injector"
	"github.com/prince776/go-dst-kit/internal/points"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// childEnv marks a test binary run by the cross-process replay check.
const childEnv = "DSTTEST_REPLAY_CHILD"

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

// ownErrors converts the scheduler's escape errors to dsttest's, so a test
// matches them (errors.As) by the types it can name.
func ownErrors(err error) error {
	var esc *sched.EscapeError
	var st *sched.StallError
	switch {
	case errors.As(err, &esc) && err == error(esc):
		return &EscapeError{Message: strings.TrimSuffix(strings.TrimSuffix(esc.Error(), esc.Stack), "\n"), Stack: esc.Stack}
	case errors.As(err, &st) && err == error(st):
		return &StallError{Warning: Warning(st.Warning)}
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
	// FaultEvents is how many fault events the injector injected (a fault
	// class's turn that found a target, or a strike; Path.Drop's left
	// out), and FaultLog those events, in order: what a shrinker drops
	// (experimental/shrink).
	FaultEvents int
	FaultLog    []FaultEvent
	// Devices are the test's own devices' descriptions of their per-seed
	// draws (sim.Describer), "db1 disk: ...", "network: ...".
	Devices []string
	// NilWorlds are the sites where a nil World fell back to the
	// machine's (dst.Or), and how often (Seeds is 1), sorted by site.
	NilWorlds []NilWorld
	stepLog   []sched.StepRecord // every step, when recorded (pinpoint)
}

// FaultEvent is one fault the injector injected: its number N (as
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
	return runPathRec(path, opts, setup, logf, nil)
}

// runPathRec is runPath with a recorder (a failure bundle's rerun): it
// takes the run's log in place of logf.
func runPathRec(path Path, opts Options, setup func(h *Harness), logf func(format string, args ...any), rec *recorder) Result {
	seed := path.Seed
	opts.defaults()
	settings := drawSettings(seed, opts.FaultPhase+opts.RecoveryPhase)
	if !opts.Start.IsZero() {
		settings.Start = opts.Start
	}
	h := &Harness{opts: opts, settings: settings, seed: seed, path: path,
		checkState: checkState{cover: map[string]int{}, rec: rec}, faultState: faultState{maxDown: -1, maxCut: -1}}
	if rec != nil {
		rec.h, logf = h, rec.logf
	}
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
				h.Logf("inject: %s would lose power inside an I/O call: refused (%s)", m.Name(), map[bool]string{true: "NeverCrash", false: "the fault phase is over"}[m.neverCrash])
				return false
			}
			if !h.mayGoDown(m) {
				h.Logf("inject: %s would lose power inside an I/O call: refused (MaxDown)", m.Name())
				return false
			}
			h.inject.As(injector.Cause{Fault: fault}, func() { h.tagHost(m) })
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
		StallWarn:     opts.stallAfter(opts.StallWarn),
		BusyAfter:     opts.stallAfter(opts.BusyAfter),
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
		BreakAt:       opts.breakAt,
		OnBreak:       opts.breakHook(),
		Watchdog:      opts.watchdogFor(),
		AfterStep: func() error {
			for _, a := range h.always {
				if err := a.fn(); err != nil {
					if h.rec != nil {
						h.rec.failing(h, funcSite(a.fn))
					}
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
	strikes := make([]bool, len(h.path.Forks))
	for i, f := range h.path.Forks {
		strikes[i] = f.Strike
	}
	h.inject = injector.NewLoop(h.sim.S, injEnv{h}, injector.Config{Phase: opts.FaultPhase, Drop: h.path.Drop, Strikes: strikes}, h.faults.Entries)
	if l, ok := h.sim.Net.(interface {
		Latency() (time.Duration, time.Duration)
	}); ok {
		h.settings.MinLatency, h.settings.MeanLatency = l.Latency() // a latency spike's included
	}
	h.faults.Fire = func(c *injector.Call) { h.cover[c.Marker]++ }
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
	h.test.M.OnCrash(func() {
		if code, ok := h.test.M.Exited(); ok {
			h.Fail(fmt.Errorf("w.Exit(%d) from the test's own goroutines (h.Go, setup): it ends the test's process, the workload with it; exit a host's process", code))
		}
	})
	r := h.sim.RunOn(h.test, func(w *dst.World) {
		// Faulty before setup runs: a goroutine setup starts (h.Go, a
		// machine's) may run before setup returns, and must find the
		// phase its loop waits for ([workload-never-sees-setup]). The
		// faults themselves start when setup returns.
		h.phase = Faulty
		setup(h)
		h.points.SetActive(true)
		h.inject.Run(w.Sleep)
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
				if h.rec != nil {
					h.rec.failing(h, funcSite(f.fn))
				}
				h.Fail(&FinalError{Name: f.name, Err: err})
				return
			}
		}
	})
	if rec != nil {
		rec.done(h)
	}
	return Result{Seed: seed, Err: ownErrors(r.Err), Warnings: ownWarnings(r.Warnings), Faults: faultStates(h.faults), Settings: h.settings, Fingerprint: r.Fingerprint, Checkpoints: r.Checkpoints,
		Steps: r.Steps, SimTime: r.SimTime, Coverage: h.cover, Expect: h.expect, Features: h.features,
		Path: path, Forked: h.sim.S.ForksApplied(), ForkSteps: h.sim.S.ForkSteps(), FirstMarks: h.sim.S.FirstMarks(), FirstPairs: h.sim.S.FirstPairs(),
		FirstStates: h.firstStates, FirstProgress: h.firstProgress, ProgressMax: h.progressMax,
		FaultEvents: len(h.faultsDone), FaultLog: h.faultsDone, Devices: h.describe(), NilWorlds: nilWorlds(h.sim.S.NilWorlds()), stepLog: h.sim.S.StepLog()}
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
		opts.breakAt = *flagBreakAt
		r := RunPath(path, opts, setup, logf)
		if os.Getenv(childEnv) != "" && *flagJSON != "" {
			if err := writeJSON(*flagJSON, t.Name(), runCall(t), Report{FirstSeed: r.Seed, Results: []Result{r}}); err != nil {
				t.Errorf("dsttest: -dst.json: %v", err)
			}
		}
		if len(r.Path.Forks) > 0 && r.Forked < len(r.Path.Forks) {
			t.Logf("path %v: only %d of its %d forks were reached (the code changed since it was found?)", r.Path, r.Forked, len(r.Path.Forks))
		}
		t.Logf("seed %d: %s; %v simulated in %d steps\nfaults: %s\nsettings: %v%s%s\ntrace: %016x", r.Seed, outcome(r), r.SimTime, r.Steps, faultsLine(r.Faults), r.Settings, deviceList(r.Devices), featureList(r.Features), r.Fingerprint)
		for _, w := range nilWorldWarnings(Report{Runs: 1, NilWorlds: r.NilWorlds}) {
			t.Logf("%s", w)
		}
		if r.Err != nil {
			t.Fatalf("seed %d: %v", r.Seed, r.Err)
		}
		return Report{Runs: 1, Coverage: r.Coverage, NilWorlds: r.NilWorlds}
	}
	if *flagBreakAt != 0 {
		t.Fatalf("dsttest: -dst.breakat needs -dst.seed or -dst.path: it stops one run")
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
		where := ""
		if i == 0 && os.Getenv(childEnv) == "" { // the first failing seed's bundle ([bundle-replays])
			switch dir, err := writeBundle(t.Name(), opts, setup, r); {
			case err != nil:
				where = "\nbundle: none: " + err.Error()
			case dir != "":
				where = "\nbundle: " + dir + " (dst explain " + dir + ")"
			}
		}
		t.Errorf("seed %d failed: %v\nfaults: %s\nsettings: %v%s%s\ntrace: %016x\nreplay: %s%s", r.Seed, r.Err, faultsLine(r.Faults), r.Settings, deviceList(r.Devices), featureList(r.Features), r.Fingerprint, replayCommand(t.Name(), r.Path), where)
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

// paused is how long the watchdog and stall warnings wait under
// -dst.breakat: a debugger's pause stops the simulation, not the clock.
const paused = 1000 * time.Hour

func (o Options) breakHook() func() {
	switch {
	case o.breakAt == 0:
		return nil
	case o.onBreak != nil:
		return o.onBreak
	}
	return runtime.Breakpoint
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
