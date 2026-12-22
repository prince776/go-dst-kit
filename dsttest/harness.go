package dsttest

import (
	"encoding/gob"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/injector"
	"github.com/prince776/go-dst-kit/internal/points"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/sim"
)

// Corruption is device.Corruption: what a silent corruption did (the
// file, the kind, the offset and bytes changed), told to OnCorrupt.
type Corruption = device.Corruption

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
	sim      *simworld.Sim
	test     *simworld.Machine // the test's own node
	opts     Options
	seed     uint64
	path     Path // the run's path (its forks' strikes and its drops: the injector's)
	phase    Phase
	settings Settings
	points   *points.Registry // the fault points (dst.Call) and services' outages
	hooks
	hostState
	faultState
	timelineState
	checkState
	exploreState
	watchState
}

// hooks are the test's callbacks.
type hooks struct {
	canLose   func(*Host) bool // OnLoss
	lost      func(*Host)
	onCorrupt func(*Host, Corruption)
	onRelease []func()
	onPanic   func(v any) bool // OnPanic
}

// hostState is the system: its hosts and the links between them.
type hostState struct {
	hosts      []*Host
	spared     map[string]bool          // NeverCrash hosts, by name (for their disks)
	svcDown    map[string]bool          // services in an outage
	ioLossRand *rand.Rand               // restartAfterPowerLoss's downtimes
	exitRand   *rand.Rand               // the exit supervisor's downtimes
	cuts       map[[2]string][]sim.Span // every block the runner made, to its heal (the timeline's Cut entries)
	cutOwners  map[[2]string]int        // how many hold each cut link (a fault's cut, the test's Partition): it heals when the last lets go
}

// faultState is the run's faults and what they did.
type faultState struct {
	faults *injector.Faults // the run's faults (the Mix resolved, each configured)
	inject *injector.Loop   // injects them; each injection's outcome and cause
	// maxDown and maxCut are the Mix's limits (-1: none).
	maxDown, maxCut int
	lossAsked       bool                       // a fault asked Losable with no OnLoss
	stepAsked       bool                       // a fault stepped a clock with none declaring StepsClocks
	hit             map[string]map[string]bool // fault -> hosts it has hit (Host.Faulted)
	faultsDone      []FaultEvent               // the fault events that injected a fault
	callsDone       []FaultEvent               // the call faults that fired, not dropped
}

// timelineState are the timeline's records (timeline.go): what each
// fault action began (h.inject.Cause), every injection that did
// something, and the services' outages.
type timelineState struct {
	tags       map[tagKey]injector.Cause
	injections []injection
	svcSpans   map[string][]svcSpan
}

// checkState are the test's checks and what they need.
type checkState struct {
	always []named[func() error]
	final  []named[func(w *dst.World) error]
	// failChecks are the names FailCheck was called with, in order.
	failChecks []string
	// downed are the hosts the test's own code powered off (Result's);
	// injecting is set while a fault acts on a host, whose power-off
	// isn't the test's.
	downed    []string
	injecting bool
	expect    []string // the names Sometimes declared
	setupDone bool     // setup has returned: Sometimes may no longer declare
	notes     []Note
	cover     map[string]int // every marker's count (coverage)
	workload  []*sched.Task  // the goroutines the test started (unfinished work)
	rec       *recorder      // a failure bundle's rerun records (nil: none)
	tb        *tbRun         // the run's T values (Harness.T; nil: none)
	root      *sched.Task    // the run's main goroutine: setup, then the Final checks
}

// exploreState is what guided exploration reads of a run.
type exploreState struct {
	// states are the abstract-state functions (State); firstStates is the
	// step at which this run first reached each state.
	states      []func() uint64
	firstStates map[uint64]uint64
	lastStates  []uint64 // each State function's value after the last step
	// progress are the progress quantities (Progress); progressTop is each
	// one's high-water level so far, firstProgress the step each level was
	// first reached at.
	progress      []named[func() int64]
	progressTop   []int
	firstProgress map[levelMark]uint64
	progressMax   map[string]int64
	features      map[string]bool // Feature's draws
}

type named[T any] struct {
	name string
	fn   T
}

// OnLoss enables permanent losses (host.lose) for this test. At each loss
// the runner picks, among hosts canLose accepts at that moment (lost
// ones aside, crashed ones included: a server that died and never came
// back), one to Lose, and then calls lost with it, on the runner's own
// goroutine: lost should hand the news to the system (an operator's
// ticket, say) rather than wait. canLose is where the test keeps losses
// survivable (a raft cluster: only while a majority of voters would
// remain). With host.lose on and no OnLoss, the seed fails: nothing says
// which hosts a loss may take.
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

// OnRelease registers fn to empty the test's own state (a fake's
// tables, a model's history) once the run is over. The runner calls each
// fn once, in the order registered, when the run's Result is complete,
// after the simulation's state and its devices are released
// (device.Releaser). A run's goroutines that are still blocked then stay
// parked for good (Go can't stop them), and any of them may hold the
// fake in its frame, keeping all it reaches alive until the process
// ends: fn empties it in place, so such a frame keeps a shell
// ([released-runs-hollow]). None of the run's goroutines runs again, so
// fn needs no locking against them; what it empties must stay safe to
// hold afterwards (nothing calls it). A run the watchdog aborted is not
// released: its last goroutine may still be running. A nil fn is none.
func (h *Harness) OnRelease(fn func()) {
	if fn != nil {
		h.onRelease = append(h.onRelease, fn)
	}
}

// release drops the test's callbacks once the run's Result is complete
// and released: a goroutine the run left parked may hold h (a setup
// closure does), and through the callbacks (checks, State and Progress
// functions, hooks) all the test state they close over, a history
// included. None is called again. The rest of h, and its hosts, stay
// readable ([released-runs-hollow]).
func (h *Harness) release() {
	h.hooks = hooks{}
	h.always, h.final, h.workload = nil, nil, nil
	h.states, h.progress, h.watches = nil, nil, nil
}

// OnPanic says which panics are a process dying on purpose (fail-stop): a
// system that panics when its disk fails, say, as hashicorp/raft does when
// it can't save its term. A panic in a host's goroutine for which
// isFailStop returns true kills that host's process (as a real panic
// kills a Go process; its disk keeps the page cache) and restarts it after
// a downtime, as a supervisor would. Any other panic, and any panic on a
// NeverCrash host, fails the run as before: keep isFailStop narrow, so
// a real bug (a nil dereference) still fails. A nil isFailStop is none:
// every panic fails the run.
func (h *Harness) OnPanic(isFailStop func(v any) bool) { h.onPanic = isFailStop }

// panicked is the scheduler's OnPanic: whether t's panic kills its process.
func (h *Harness) panicked(t *sched.Task, v any) bool {
	if h.onPanic == nil {
		return false
	}
	i := slices.IndexFunc(h.hosts, func(m *Host) bool { return m.m.M == t.Machine })
	if i < 0 || h.hosts[i].neverCrash || h.hosts[i].lost || !h.onPanic(v) {
		return false
	}
	m := h.hosts[i]
	h.Logf("a panic killed the process of %s: %v", m.Name(), v)
	h.Mark("a process died of a panic")
	down := h.settings.RestartDelay
	h.sim.S.SpawnRoot(h.test.M, "restart after a panic", func() {
		h.test.World.Sleep(down)
		m.PowerOn()
	})
	return true
}

// Hosts lists the hosts, in the order they were added.
func (h *Harness) Hosts() []*Host { return h.hosts }

// World is the World of the test's host, which never crashes and is
// where workload goroutines run.
func (h *Harness) World() *dst.World { return h.test.World }

// Go starts a workload goroutine on the test's host. Workload goroutines,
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

// FaultOn reports whether the fault name is on in this run: enabled by the
// test's Mix, and not turned off by the swarm.
func (h *Harness) FaultOn(name string) bool { return h.faults.On(name) != nil }

// FaultSettings is the fault's settings in this run as numbers (its mean
// gap, mean length, Size, Level and Rate), for a check that models it;
// zero if it is off this run or doesn't report them
// ([fault-settings-are-the-runs]). Rate is a per-call fault's chance per
// call, or a property's share of targets: a reply lost with chance
// FaultSettings("link.udp-loss").Rate ([rate-is-the-runs]).
func (h *Harness) FaultSettings(name string) fault.RunSettings {
	if sr, ok := fault.Capability[fault.SettingsReporter](h.faults.On(name)); ok {
		if sched.RaceSim() {
			return devmark.Ret0(h.sim.S, sr.Settings) // race detection: a fault's methods are device code
		}
		return sr.Settings()
	}
	return fault.RunSettings{}
}

// FaultSummary is the fault's settings in this run ("every ~1.2s, for ~480ms"),
// "" if it is off.
func (h *Harness) FaultSummary(name string) string {
	if inj := h.faults.On(name); inj != nil {
		if sched.RaceSim() {
			return devmark.Ret0(h.sim.S, inj.Summary) // race detection: device code
		}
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
// which it first reached each state (Result.firstStates), a sweep reports
// how many distinct states its runs reached (Report.States: a measure of
// how much of the state space it covers), and exploration steers toward
// rarely reached states ("states" in Explore.By), forking just after the
// step a run first reached one. Choose a state small enough to recur and
// fine enough to tell situations apart: a hash of every byte never
// recurs, a single bit tells nothing. A nil fn is none.
//
// Several State functions are kept apart: equal values from two of them
// are two states.
//
// Experimental: may change in a minor release.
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
// (Result.firstProgress; levels are the value itself up to 8, then four
// per doubling), a sweep reports the highest value each quantity reached
// (Report.Progress), and exploration ("progress" in Explore.By) forks just
// after a run sets a level, preferring progress to state novelty and both
// to markers and interleavings (see Explore). Choose quantities a bug is
// more likely after: a high-water mark that doesn't make failure likelier
// steers exploration away from it. A nil fn is none.
//
// Experimental: may change in a minor release.
func (h *Harness) Progress(name string, fn func() int64) {
	if fn == nil {
		return // none
	}
	h.progress = append(h.progress, named[func() int64]{name, fn})
}

// Elapsed is the simulated time since the run started. Unlike the World's
// clock it may be read between steps (in Always, State and Progress).
func (h *Harness) Elapsed() time.Duration { return h.sim.S.Now() }

// Note records an observation of this run under key, for the test to read
// once the sweep is done: Report.Notes (every run's, in seed order),
// NotesOf, Result.Notes. It is how a setup reports what it saw: the run
// may run in another process (a worker: see runner), where a variable of
// the test's it writes stays, and the test, reading its own, sees nothing
// ([notes-cross-processes]).
//
// value must cross processes: a gob-encodable value of a basic type, or
// of a type gob.Register registered (in the test's package, at init). A
// value that can't fails the run, saying so.
func (h *Harness) Note(key string, value any) {
	if err := gob.NewEncoder(io.Discard).Encode(&noteBox{V: value}); err != nil {
		h.Fail(fmt.Errorf("dsttest: Note(%q, %T): the value can't cross processes (%v): note a basic value, or gob.Register its type", key, value, err))
		return
	}
	h.notes = append(h.notes, Note{Key: key, Value: value})
}

// Note is an observation a run recorded (Harness.Note).
type Note struct {
	Key   string
	Value any
}

type noteBox struct{ V any }

// The std types a note most often holds cross processes unregistered.
func init() {
	gob.Register(time.Duration(0))
	gob.Register(time.Time{})
}

// Fail fails the run with err (from workload goroutines that detect a
// violation).
func (h *Harness) Fail(err error) {
	if h.rec != nil && h.sim.S.Err() == nil {
		h.rec.failing(h, "")
	}
	h.sim.S.Fail(err)
}

// FailCheck fails the run as the check name failing with err: an
// *InvariantError of that name, which Plants matches like an Always or
// Final check of the name, and the name counts as one the setup
// registers. It may be called from any goroutine of the run: the
// workload's, a Final check's, or a host's own code (a boot that finds
// its recovered state wrong). Only the run's first failure is kept.
func (h *Harness) FailCheck(name string, err error) {
	if !slices.Contains(h.failChecks, name) {
		h.failChecks = append(h.failChecks, name)
	}
	h.Fail(&InvariantError{Name: name, Err: err})
}

// Failf is Fail with a formatted error.
func (h *Harness) Failf(format string, args ...any) { h.Fail(fmt.Errorf(format, args...)) }

// Logf writes to the event log.
func (h *Harness) Logf(format string, args ...any) { h.sim.S.Logf(format, args...) }

// Partition cuts the network between two groups of hosts (by name; the
// test's host is "test").
func (h *Harness) Partition(a, b []string) {
	h.Mark("network partitioned")
	for _, x := range a {
		for _, y := range b {
			h.block(x, y)
			h.block(y, x)
		}
	}
}

// block stops traffic from one host to another, and notes when, for a
// network that doesn't report its own cuts.
func (h *Harness) block(from, to string) {
	k := [2]string{from, to}
	if h.cutOwners == nil {
		h.cutOwners = map[[2]string]int{}
	}
	h.cutOwners[k]++
	if c := h.cuts[k]; len(c) == 0 || !c[len(c)-1].Open {
		if h.cuts == nil {
			h.cuts = map[[2]string][]sim.Span{}
		}
		h.cuts[k] = append(c, sim.Span{From: h.sim.S.Now(), Open: true})
	}
	if sched.RaceSim() {
		devmark.Call2(h.sim.S, h.sim.Net.Block, from, to) // race detection: device code
	} else {
		h.sim.Net.Block(from, to)
	}
}

// Heal ends every partition.
func (h *Harness) Heal() {
	clear(h.cutOwners)
	for _, c := range h.cuts { // closing each: order doesn't matter
		if len(c) > 0 && c[len(c)-1].Open {
			c[len(c)-1].To, c[len(c)-1].Open = h.sim.S.Now(), false
		}
	}
	if sched.RaceSim() {
		devmark.Call(h.sim.S, h.sim.Net.Heal) // race detection: device code
	} else {
		h.sim.Net.Heal()
	}
}

// Interval is a stretch of a run in true time, as Harness.Now reads it.
// To is zero while it lasts.
type Interval struct{ From, To time.Time }

// Intervals are timeline intervals (Timeline.Intervals, Quiet), in true
// time.
type Intervals []Interval

// Covered is how much of [from, to] the intervals cover, overlaps counted
// once; one still lasting covers up to to. from and to are true times
// (Harness.Now): a host World's clock is skewed by its offset and rate,
// and would window the timeline wrongly ([intervals-covered]).
func (iv Intervals) Covered(from, to time.Time) time.Duration {
	type span struct{ a, b time.Time }
	var spans []span
	for _, i := range iv {
		a, b := i.From, i.To
		if b.IsZero() || b.After(to) {
			b = to
		}
		if a.Before(from) {
			a = from
		}
		if b.After(a) {
			spans = append(spans, span{a, b})
		}
	}
	slices.SortFunc(spans, func(x, y span) int { return x.a.Compare(y.a) })
	var total time.Duration
	var end time.Time
	for _, s := range spans {
		if s.a.Before(end) {
			s.a = end
		}
		if s.b.After(s.a) {
			total += s.b.Sub(s.a)
			end = s.b
		}
	}
	return total
}

// Overlaps reports whether any interval meets [from, to] (one still
// lasting reaches past to). from and to are true times (Harness.Now).
func (iv Intervals) Overlaps(from, to time.Time) bool {
	for _, i := range iv {
		if !i.From.After(to) && (i.To.IsZero() || !i.To.Before(from)) {
			return true
		}
	}
	return false
}

// Now is the run's true time, the clock the timeline is in: a check that
// windows the timeline (Intervals.Covered, Overlaps, Timeline.Quiet)
// takes its times from here, never from a host's World, whose clock is
// skewed by its offset and rate. It is not a World operation.
func (h *Harness) Now() time.Time { return h.start().Add(h.sim.S.Now()) }

// start is the run's start in true time (the test's host's clock reads
// it at time zero).
func (h *Harness) start() time.Time {
	if h.settings.Start.IsZero() {
		return simworld.Epoch
	}
	return h.settings.Start
}

// LinkInfo is device.LinkInfo: how a link behaves in this run.
type LinkInfo = device.LinkInfo

// Link reports how the link from one host to another behaves.
// A network without a device.LinkReporter has links that add nothing.
func (h *Harness) Link(from, to string) LinkInfo {
	lr, ok := dst.As[device.LinkReporter](h.sim.Net)
	if !ok {
		return LinkInfo{}
	}
	if sched.RaceSim() {
		return devmark.Ret2(h.sim.S, lr.Link, from, to) // race detection: device code
	}
	return lr.Link(from, to)
}

// intervals converts the scheduler's spans (true durations) to times on
// the test's host's clock, which is true time.
func (h *Harness) intervals(ss []sim.Span) Intervals {
	base := h.start() // true time zero
	out := make(Intervals, len(ss))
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

// newRegistry builds a seed's fault-point registry. The points the Mix
// enables (all with fault.Points, else those a pattern names, but none
// Off names) draw their behaviour, or take Options.Points's; the others are quiet (service
// outages still fail them), unless points.latency is on: then they add
// latency and never fail, so crashes land between a request's steps.
// problem is why Options.Points can't apply ("" if they can): the Mix
// enables no point ([points-overrides-not-dropped]).
func newRegistry(seed uint64, opts Options, run *injector.Faults, cover func(string), logf func(string, ...any)) (r *points.Registry, problem string) {
	ov := map[string]points.Config{}
	for prefix, p := range opts.Points {
		ov[prefix] = points.Config(p)
	}
	r = points.New(seed, ov)
	r.Cover, r.Logf = cover, logf
	r.Enabled = func(name string) bool { return pointOn(opts.Faults, name) }
	if opts.Faults.Enables(fault.Points) {
		return r, ""
	}
	// E1: points are the registry's until stage 2, which makes them
	// faults of their own and removes this name.
	latency := faults.PointsLatency().Name()
	if run.Call(latency) != nil {
		r.SlowOnly = true
		r.Slowed = func() { cover(run.Call(latency).Marker) }
	}
	some := len(pointPatterns(opts.Faults, run)) > 0
	for prefix := range opts.Points { // a fault's family (disk.*) has the test's points of that name in it too
		some = some || r.Enabled(prefix) || r.Enabled(prefix+"x")
	}
	if len(opts.Points) > 0 && !some {
		why := "fault points aren't on"
		if opts.Faults.Enables(latency) {
			why = "points.latency is on and fault.Points isn't, so the points only add latency and never fail"
		}
		problem = fmt.Sprintf("dsttest: Options.Points %q don't apply: %s. Enable fault.Points (fault.Enable(fault.Points, ...)) for the overrides to apply, or drop them ([points-overrides-not-dropped])", slices.Sorted(maps.Keys(opts.Points)), why)
	}
	return r, problem
}

// faultStates are the run's enabled faults, on or off.
func faultStates(run *injector.Faults, s *sched.Scheduler) []FaultState {
	var out []FaultState
	for _, e := range run.Entries {
		st := FaultState{Name: e.Fault.Name(), On: e.Inj != nil}
		if st.On && sched.RaceSim() {
			st.Summary = devmark.Ret0(s, e.Inj.Summary) // race detection: device code
		} else if st.On {
			st.Summary = e.Inj.Summary()
		}
		out = append(out, st)
	}
	return out
}
