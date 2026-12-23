// Package sched is the deterministic engine under the simulated World: a
// baton scheduler for goroutines, a virtual clock with timers, wait queues,
// and machines (groups of goroutines that crash together).
//
// Every simulated goroutine (a Task) is a real goroutine, but only one runs
// at a time. It holds the baton until it reaches a scheduling point (a World
// operation), where it hands the baton back and the seed picks which
// runnable task goes next. When none is runnable, the clock jumps to the
// next timer. Nothing else decides the order, so a seed replays exactly.
//
// Verified:
//   - [one-at-a-time] At most one task runs at any moment.
//   - [steps-name-objects] In a run recording its steps, each step's
//     record names the lock or channel the handoff before it waited at
//     (numbered in the order the run first met it, kept in the object)
//     and the goroutines made runnable since the step before, in order;
//     runs that met the same objects in the same order number them
//     alike, so two runs that took the same code's locks on different
//     objects (a map's order) differ at that step. Other runs record
//     nothing of it, and no record changes a decision.
//   - [run-outlives-watcher] Run returns only once its watcher (the
//     stall and watchdog goroutine) has stopped: after Run, nothing but
//     the run's own parked goroutines holds its Tasks, so Release can
//     clear them.
//   - [watcher-reads-concurrent-state] The watcher reads, beside the
//     baton, only what is safe to: atomics, and fields fixed before the
//     task is visible to it (a Task's ID, Name and Machine, a Machine's
//     Name). Naming a task reads the machine count from an atomic that
//     NewProcess updates, never the machines slice the baton holder
//     appends to; the name's text is unchanged.
//   - [seed-replays] The same seed and program give the same sequence of
//     scheduling decisions and the same fingerprint.
//   - [deadlock-reported] A run where nothing can run or wake fails, listing
//     each live task and what it waits for. That is: no task runnable, no
//     timer pending, and the run's goal not met.
//   - [leak-reported] A task that keeps the baton longer than the watchdog
//     (blocked outside the World) fails the run, naming the task.
//   - [panic-reported] A panic in a task fails the run with the task's name
//     and the panic site.
//   - [goexit-reported] A task that ends by runtime.Goexit (t.FailNow,
//     t.Fatal or a require.* on the test's own *testing.T, or a library's
//     Goexit) fails the run with a MisuseError naming the task and the
//     Goexit's caller, pointing at h.T: never a pass. A task ended by
//     EndGoroutine (dsttest.T's FailNow, whose failure is already
//     recorded) and one a kill stopped (parked, never ending) are not
//     reported.
//   - [loop-goexit-no-hang] A runtime.Goexit in a callback the scheduler
//     runs between steps (an Always check, a State or Progress function)
//     fails the run with a MisuseError, and Run returns:
//     it never hangs, and the goroutine that called Run goes on. A panic
//     that escapes the loop reaches that goroutine as a *LoopPanic with
//     the value and the loop's stack.
//   - [crash-is-final] A crashed machine's tasks never run again.
//   - [pct-is-legal] PCT scheduling produces only outcomes Go's channel
//     and select semantics allow.
//   - [pct-finds-starvation] PCT finds a bug needing one goroutine starved
//     for 50 steps, which uniform choice never does.
//   - [pct-no-livelock] Under PCT a polling loop can't starve the goroutine
//     it waits for: it is demoted after 100 steps.
//   - [misuse-reported] A World operation from a goroutine the World
//     didn't start, or from an invariant, fails the run with its stack.
//     A World object of another run (a channel, a timer, a context, a
//     World starting a goroutine), ended or running beside it, used by a
//     task fails the task's run, not the object's, and stops the task
//     there.
//   - [foreign-caller-survives] A World operation from a goroutine of no
//     run (a raw go statement, a finalizer, a cleanup, a C thread's
//     callback) fails the run and returns, a no-op: the goroutine goes on
//     (a later finalizer runs; a C thread's callback doesn't kill the
//     process). The kit never ends a goroutine with runtime.Goexit on its
//     own: only EndGoroutine does, when the program asks (dsttest.T's
//     FailNow), and only a task of the run; it returns to any other
//     goroutine.
//   - [foreign-reads-fail] So does a read of the run's state from one (a
//     World's clock or randomness, a channel's length, a host's or a
//     process's Dead or Paused): it gets a harmless value (the run's
//     start, 0, false; a draw of no stream, which leaves the run's
//     streams as they were) and goes on.
//   - [nothing-leaks] No goroutine of a run runs again once Run and
//     Shutdown return, and none is woken to end: one that hadn't returned
//     (blocked, crashed or killed, never started) stays parked for good,
//     forgotten by the registry and counted by Parked, and a worker
//     reclaims it (its process ends; a runner reads Parked to budget
//     one).
//   - [leak-checks-exempt-halted] Unparked, the process's goroutines but
//     those Parked counts, is what a goroutine-leak check counts: runs
//     that leave goroutines parked for good don't change it, and a real
//     leak does.
//   - [killed-runs-no-defers] A goroutine that doesn't return never runs
//     its deferred functions, during the run or after Run and Shutdown
//     return: one a crash, a kill or a power loss stops, and one still
//     running when the run ends, as a killed process runs none. A lock it
//     held stays held. That is invisible only to state the dead process
//     owned; state shared with something that outlives it (a
//     package-level variable another process uses, dsttest's
//     [globals-outlive-processes]; a device's lock taken on the process's
//     goroutine) sees it, which a real process boundary wouldn't allow
//     ([wakeup-survives-kill] and dst's [dead-holder-reported] make that
//     a reported failure rather than a hang). A goroutine that returns (a
//     SIGTERM handler's own shutdown included) runs its defers, as Go
//     does.
//   - [kill-in-run-unchanged] Mid-run, a kill stops goroutines exactly as
//     it did when the end of the run unwound them (with a panic, later
//     with Goexit), before they were left parked: every fingerprint is
//     the same (checked by comparing the adopters' sweeps, not by a test
//     here).
//   - [dead-runs-nothing] Nothing of a dead incarnation runs: a goroutine
//     started for a crashed machine (or once Shutdown has begun) never
//     starts, and a timer or callback set by an incarnation that has
//     since died neither runs nor moves the clock (a killed goroutine's
//     Sleep included). One rule, in Spawn and the event loop, not at each
//     call site.
//   - [callbacks-fail-the-run] A panic in a callback the scheduler runs
//     between steps (a timer, an invariant, a fork hook), or a World
//     operation there that would wait, fails the run (a PanicError or
//     MisuseError) and stops the run; it never escapes Run.
//   - [timer-livelock-reported] Timers that keep firing at one instant
//     with no goroutine taking a step (a ticker reset to a zero period)
//     fail the run with a LimitError instead of spinning forever.
//   - [same-instant-any-order] Events due at the same instant fire in an
//     order the seed picks, and what the first one woke may run before
//     the second fires, or not. Those of one line (AtLine, a device's
//     sim.Env.After) fire in the order they were armed.
//   - [work-takes-time] With Options.WorkChance the clock moves now and
//     then while goroutines can run: never past a pending event, at most
//     WorkMax beyond the last instant at which none could, a paused
//     machine's not counting as able to. Without it, and after StopWork,
//     it doesn't.
//   - [busy-loop-takes-time] A loop that takes steps until some time has
//     passed (yielding, locking) ends, with WorkChance zero too: after
//     100,000 steps in which something could always run, whatever timers
//     fired meanwhile, each step takes 100ns (a microsecond after a
//     million).
//   - [clock-poll-progresses] So does one that only reads the clock: after
//     100,000 reads within a step each takes 100ns. A read is no
//     scheduling point (a goroutine may make it under a raw lock), and a
//     loop that stamps 100,000 entries takes none of the run's time.
//   - [polls-ignore-addresses] What counts as polling an atomic doesn't
//     depend on where the variable is: one on a goroutine's stack moves
//     when the garbage collector shrinks it, and the seed's history stays.
//   - [wakeup-survives-kill] A wake-up WakeOne handed to a goroutine that
//     is killed before it runs passes to the next waiter on the same key:
//     a waiter of another machine isn't left parked on a free lock.
//   - [at-stops-between-steps] A run told to StopAt step N, with
//     RecordSteps, ends with ErrAtStopped between steps: step N's task is
//     picked (its decision is in the step log, N entries long) and none of
//     its code has run. A run that ends before step N reports no stop.
//   - [wakers-name-the-edge] A run that records its steps keeps, for each
//     task, how it last became runnable (Task.Woken): the step, the task
//     whose step did it (none for a timer or callback), whether it was a
//     task's wake-up, a spawn or a timer (with the step the timer was
//     armed at), and the object it waited on. A run that doesn't record
//     keeps nothing: no field of Task or Scheduler, no branch in the step
//     loop.
//   - [wake-names-its-object] A wake's Via is the object the task waits on
//     now: none for a Yield's spin (not its last Park's object); and a
//     wake-up a kill hands on (the killed waiter's, to the next) keeps the
//     original's waker (the Unlock's step and task, the lock), not the
//     killer's.
//   - [woke-how-recorded] Each step record's WokeHow has one letter per
//     Woke name saying how it became runnable (WakeLetter: a task's step,
//     a start, its own Sleep's timer, a Yield's release, a callback), and
//     a bundle keeps it (steps.tsv.gz's ninth column, Step.WokeKind) while
//     reading one without it: a reader of the log alone tells "the step
//     before woke it" from "a timer or callback after that step".
//   - [waits-name-their-object] In a run that records its steps, a task
//     parked on a Cond, a WaitGroup, a Once's lock or a channel reports
//     that object's kind and its number among that kind's
//     (Task.WaitingOn: "dst.Cond#3"); a run that doesn't record reports
//     none, and the names change no decision.
//   - [run-owns-its-goroutines] Once Run returns, no goroutine of the run
//     executes another statement of the program. A run that fails stops
//     at the next step and Shutdown parks the rest ([nothing-leaks]); a
//     misuse from a foreign goroutine no longer cuts the loop off from
//     the task holding the baton. A run the watchdog stops gives that task another
//     Watchdog to reach its next World operation, where it halts for
//     good (its defers don't run). The one exception is reported: a
//     goroutine still blocked or busy outside the World then (the
//     watchdog's failure names it) runs on only until its next World
//     operation, where it halts the same way.
//   - [dead-lock-hinted] A watchdog failure whose holder waits on a raw
//     lock or WaitGroup, in a run where a goroutine was killed or a process
//     where goroutines were left parked for good, says it is possibly a
//     lock a dead process holds (a package-level raw lock, which every
//     simulated process and seed in the process shares).
//   - [hooks-dont-wait] A crash hook (OnCrash) that makes a World
//     operation that waits or yields fails the run as misuse; it doesn't
//     unwind the crashing goroutine silently or skip the other hooks
//     unreported.
//   - [swap-changes-one-pick] A run with a Swap at step s takes steps
//     1..s-1 exactly as the run without it (the same records: task,
//     sites, fingerprint, streams); step s's record names the swap's
//     goroutine, has the same Streams (the pick's draw, if any, was made)
//     and another Hash (the fingerprint folds in the goroutine that ran).
//     Under uniform scheduling and under PCT. A run without swaps takes
//     exactly the steps it took before swaps existed.
//   - [swap-is-checked] A swap whose goroutine can't take its step (not
//     runnable there, or on a paused machine) fails the run with a
//     MisuseError naming the goroutines that could, and no step is taken;
//     a run that ends before a swap's step fails with a MisuseError
//     saying so (and how it ended). Never a silent no-op.
//   - [runnable-recorded] A run recording its steps with RunnableFrom..To
//     lists, in each of those steps' records, every goroutine that could
//     take the step (the one that did among them) and where each would
//     resume; outside the range, or without RecordSteps, it lists none,
//     and the lists change no decision.
//
// This package is single-threaded by construction: every exported method is
// called either by the task holding the baton or by the scheduler itself
// (timer callbacks), never concurrently.
package sched

import (
	"cmp"
	"container/heap"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"os"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/points"

	"github.com/prince776/go-dst-kit/internal/goid"
)

// Options configure a Scheduler.
type Options struct {
	Seed uint64
	// Watchdog is how long a task may keep the baton (in wall time) before
	// the run fails as blocked outside the World or looping; a task
	// computing must also have used CPU ([watchdog-counts-cpu]). Default
	// 10s, times raceSlowdown under -race ([watchdog-race-scaled]).
	Watchdog time.Duration
	// StallWarn is how long a task may keep the baton (in wall time)
	// before the stall watcher looks at it: blocked outside the World,
	// it warns (an escape); BusyAfter, still computing, it warns "busy"
	// (a slow step, not an escape). Defaults 250ms and 2s; negative turns
	// the watcher off. A slow CI machine may raise them.
	StallWarn, BusyAfter time.Duration
	// StrictEscapes fails the run at a blocked warning. Never at a busy
	// one: that depends on the machine's speed.
	StrictEscapes bool
	// CheckpointEvery records the fingerprint every this many steps, to
	// locate where two runs of a seed diverge. Default 1000.
	CheckpointEvery uint64
	// Logf, if set, receives a line for every scheduling event (verbose
	// replay). It must not touch the World.
	Logf func(format string, args ...any)
	// MaxTime and MaxSteps end a run that goes on too long (a livelock, or
	// a goal never reached) with an error. Zero means no limit.
	MaxTime  time.Duration
	MaxSteps uint64
	// AfterStep, if set, runs on the scheduler after every task step and
	// timer (for invariants). It must not use the World; returning an
	// error fails the run.
	AfterStep func() error
	// PCTDepth, if positive, schedules by PCT (probabilistic concurrency
	// testing) instead of uniformly: every task gets a random priority, the
	// highest-priority runnable task always runs, and at PCTDepth-1 random
	// steps the running task drops below all others. A bug that needs d
	// specific orderings is found with probability at least about
	// 1/(n*k^(d-1)) per run (n tasks, k steps), where uniform choice can
	// make one long-starved task exponentially unlikely.
	PCTDepth int
	// PCTHorizon is the step range the priority drops are drawn from
	// (default 10000).
	PCTHorizon uint64
	// WorkChance is the chance, before each step, that the clock moves
	// though goroutines can run: the work they do takes time. WorkMax
	// bounds what one stretch in which something can always run gains so.
	// Zero: such work takes none.
	WorkChance float64
	WorkMax    time.Duration
	// Forks continue the run, from each fork's anchor on, with every
	// stream of choices reseeded from the fork's seed (see Fork). They
	// apply in order: a fork whose anchor never comes leaves the rest
	// unapplied.
	Forks []Fork
	// Pairs records interleaving pairs (see FirstPairs). It costs a stack
	// walk at each scheduling point, so it is off unless exploring.
	Pairs bool
	// RecordSteps records every step (StepLog): the fingerprint after it,
	// the task it ran and the code sites around it. Like Pairs it costs a
	// stack walk per scheduling point and changes no decision; it is for
	// locating where two runs of a seed diverge.
	RecordSteps bool
	// BreakAt, with OnBreak, stops at the start of step BreakAt: the task
	// taking that step calls OnBreak on its own goroutine as it takes the
	// baton, before it runs any of the step ([breakat-stops-there]).
	// dsttest's -dst.breakat passes runtime.Breakpoint, so a debugger
	// stops there with the task's stack. Zero is off.
	BreakAt uint64
	// OnBreak(true) is the same hook as the trapped task ends the step it
	// broke at (it yields, parks or finishes, as it hands the baton on:
	// [debug-step-is-true]). It runs once, as the step count has moved on
	// after it. It is one field, tested by the step count BreakAt already
	// is, so that a plain run pays one load of BreakAt and no field.
	OnBreak func(ended bool)
	// Swaps run another goroutine than the pick at their steps (see Swap),
	// in ascending order of step, at most one per step.
	Swaps []Swap
	// RunnableFrom..RunnableTo (with RecordSteps) are the steps whose
	// records list every goroutine that could take them
	// (StepRecord.Runnable): the swaps they allow. Zero RunnableTo: none.
	RunnableFrom, RunnableTo uint64
}

// StopAt stops the run at the start of step step, on the scheduler
// between steps: the step's task is picked and no code of it has run.
// fn runs there (as an AfterStep does: it must not use the World), then
// the run ends with ErrAtStopped, not as a failure
// ([at-stops-between-steps]). Needs Options.RecordSteps, whose step loop
// it rides on: a run that doesn't record its steps pays nothing for it
// (no field of Scheduler or Task, no branch in the loop), and the wakers
// (Task.Woken) are recorded only then. Call it before Run.
func (s *Scheduler) StopAt(step uint64, fn func(t *Task)) {
	rs := s.rec()
	rs.atStep, rs.onAt = step, fn
}

// recKey keys a recording run's extra state in the scheduler's locals.
type recKey struct{}

// recState is what a run that records its steps keeps beyond the step
// log: the step to stop at, how the loop's wake-ups come, and each
// task's waker record. It lives in the scheduler's locals, so a run
// that doesn't record has no field for it.
type recState struct {
	atStep uint64
	onAt   func(t *Task)
	waking string // how the loop's wake-ups come now ("spinner"), "" if a timer's
	// passing is the wake-up a crash hands on (a killed task's, which it
	// won't take): the task it goes to was woken by that one's waker.
	passing *Wake
	// wokeHow is how each of the Scheduler's woke became runnable, a
	// letter each (WakeLetter), for the next step's record.
	wokeHow []byte
	tasks   map[*Task]*taskRec
	// named are the objects ParkOn waits named, by key, with a number per
	// kind; alias is the kind a key's waits are named by instead (NameObj).
	named map[any]string
	count map[string]int
	alias map[any]string
}

// taskRec is a task's waker record: how it last became runnable, the
// object its last YieldOn named (and the step it came back in), the
// object it parked on, and the step its Sleep was armed at.
type taskRec struct {
	woken   Wake
	obj     string
	objStep uint64
	waitOn  string
	parkKey string // the object a ParkOn is about to wait on
	armed   uint64
}

func (s *Scheduler) rec() *recState {
	if rs, ok := s.locals[recKey{}].(*recState); ok {
		return rs
	}
	if s.locals == nil {
		s.locals = map[any]any{}
	}
	rs := &recState{tasks: map[*Task]*taskRec{}}
	s.locals[recKey{}] = rs
	return rs
}

func (s *Scheduler) recOf(t *Task) *taskRec {
	rs := s.rec()
	r := rs.tasks[t]
	if r == nil {
		r = &taskRec{}
		rs.tasks[t] = r
	}
	return r
}

// ErrAtStopped is the run's error when it ended at the step StopAt named.
var ErrAtStopped = errors.New("sched: the run stopped at the step StopAt named")

// Wake is how a task last became runnable (recorded with
// Options.RecordSteps, else the zero value): the step that was running
// (a timer or callback after it counts as the step before it), the task
// that made it runnable ("" for a timer or callback), how, and the
// object it waited on.
type Wake struct {
	Step uint64
	By   string // the task whose step woke it ("host/name#id"), "" if none
	How  string // "task", "spawn", "timer", "spinner", "callback"
	Via  string // the object it waited on ("chan#7", "dst.Mutex#3"), "" if none known
	// ArmedAt is, for a woken Sleep, the step at which the timer was
	// armed.
	ArmedAt uint64
	// Owner is, for a callback, the machine ("host" or "host/process")
	// whose incarnation set it, which is all the scheduler knows of it:
	// what armed it (a device's delivery, a deadline) is its owner's.
	Owner string
}

// StepRecord is one step of a run (Options.RecordSteps): the fingerprint
// after it, when it ran, the task it ran (Task.String: "host/name#id"),
// the site that task resumed at,
// and the site where the task before it handed off (what ran between the
// two steps is the code from that task's resume site to that handoff).
type StepRecord struct {
	Hash    uint64
	Now     time.Duration
	Task    string
	Resume  uint64
	Handoff uint64
	// Streams hashes the state of every stream of choices (Rand), so two
	// runs whose code drew differently are told apart at the step, even
	// where the fingerprint (which folds in decisions, not draws) agrees.
	Streams uint64
	// Woke are the goroutines made runnable since the step before, in
	// order, each a Task.String ("+" before one started): two runs that
	// woke the same goroutines in another order (a map's order) differ
	// here, at the step after the one that woke them. A list, not a
	// joined string: a name may hold spaces ("index/serve index.add#12").
	Woke []string
	// WokeHow is how each of Woke became runnable, a letter each, in
	// Woke's order (WakeLetter: 't' a task's step, '+' started, 'z' its own
	// Sleep's timer, 'y' a Yield's release, 'c' a callback: another timer,
	// a device's delivery, a deadline), so a reader of the log alone can
	// tell "the step before woke it" from "a timer or callback right after
	// it" ([woke-how-recorded]).
	WokeHow string
	// On is the object the handoff before the step was at (YieldOn's:
	// "dst.Mutex#3", numbered as the run first met it), "" if none.
	On string
	// Runnable is, for a step inside Options.Runnable's range, every
	// goroutine that could have taken it (the one that did among them),
	// in the scheduler's order, each with the site it would resume at:
	// the swaps the step allows (Options.Swaps).
	Runnable []Runnable `json:",omitempty"`
}

// Runnable is a goroutine that could take a step (Task.String) and the
// site it would resume at (SiteName's, "go f" for one not yet started).
type Runnable struct{ Task, At string }

// streamsHash hashes every stream's state, in creation order.
func (s *Scheduler) streamsHash() uint64 {
	h := uint64(14695981039346656037)
	for _, st := range s.streams {
		b, _ := st.pcg.MarshalBinary()
		for _, c := range b {
			h = (h ^ uint64(c)) * 1099511628211
		}
	}
	if s.asked > 0 { // OneIn's
		h = (h ^ s.asked) * 1099511628211
	}
	return h
}

// SiteName is the function and line a site (StepRecord.Resume, Handoff)
// stands for, "go f" for a task's start, or "" if unknown.
func SiteName(site uint64) string {
	switch site {
	case siteFinished:
		return "(returned)"
	case siteLibrary:
		return "(inside go-dst-kit)"
	}
	if v, ok := siteNames.Load(site); ok {
		return v.(string)
	}
	return ""
}

// Fork is a point where a run continues with fresh randomness: just after
// the Nth Mark(Marker) when Marker is set, else at step Step.
type Fork struct {
	Marker string
	N      int
	Step   uint64
	Seed   uint64
}

// Swap runs the goroutine named Task (its Task.String) at step Step
// instead of the one the scheduler picks there, and changes nothing else
// ([swap-changes-one-pick]): under uniform scheduling the pick's draw is
// made as it would have been, its result replaced; under PCT the pick is
// made in full (a priority drop, the starve limit, the last pick
// remembered), as if the picked goroutine ran. If Task can't take the
// step (it isn't runnable there, or its machine is paused) the run fails
// with a MisuseError naming the goroutines that could; if the run ends
// before Step, it fails too ([swap-is-checked]).
type Swap struct {
	Step uint64
	Task string
}

// stream is a stream of choices: reseeded at a fork.
type stream struct {
	key uint64
	pcg *rand.PCG
}

// Scheduler runs tasks one at a time in an order decided by the seed.
type Scheduler struct {
	r schedRace // race detection's state (nothing without -race)
	// Resources is the run's leak registry (as any: sched can't import
	// it), nil with no leak detector on. Every World of the run finds it
	// here, a device's and the fabric's included (dst.Opened).
	Resources any
	// Points, if set, decides dst.Inject, dst.Buggify and dst.Work calls.
	Points *points.Registry
	// OnPanic, if set, is asked about each panic in a task on a machine:
	// true means the panic is the process dying (fail-stop, as a real
	// panic kills a Go process), so the machine is killed (Kill) rather
	// than the run failed. It runs with the baton held.
	OnPanic func(t *Task, v any) bool
	// OnFork, if set, is told just after each fork is applied, with its
	// number (1 for the first). It runs on the scheduler, between steps.
	OnFork func(n int)

	opts Options
	rng  *rand.Rand
	// lockObs watches the locks simulated goroutines take and release
	// (internal/lockdep, via SetLockObserver): nil when the option is
	// off. An observer runs within the step that took or released, and
	// must keep the seed's schedule (LockObserver's doc).
	lockObs LockObserver
	// shuttingDown: Shutdown has begun (nothing starts any more).
	shuttingDown bool
	st           stalls // the stall watcher's
	parkedN      int    // goroutines Shutdown left parked (Parked counts them once)
	streams      []*stream
	locals       map[any]any       // Local's values
	curSeed      uint64            // the seed streams are drawn from now (the last fork's)
	forked       int               // forks applied
	forkAt       []uint64          // the step each was applied at
	forkNow      bool              // the next fork's marker anchor has come
	marks        map[string]int    // Mark counts
	firstAt      map[string]uint64 // the step of each marker's first Mark
	pairs        map[uint64]uint64 // interleaving pair -> the step it first ran
	stepLog      []StepRecord      // every step, with Options.RecordSteps
	woke         []string          // with RecordSteps: the goroutines made runnable since the last step
	serial       uint32            // this run's, for ObjID and LockID
	asked        uint64            // OneIn's calls
	looked       uint64            // the last step that called Machine.Waiting
	checking     bool              // AfterStep is running
	objs         uint32            // with RecordSteps: the objects YieldOn has numbered
	locks        uint32            // with an observer: the locks ObserveLock has numbered
	pendingOn    string            // with RecordSteps: the object of the YieldOn under way
	lastOn       string            // with RecordSteps: the object of lastSite's handoff ("" if none)
	lastSite     uint64            // the site the last task handed off at
	now          time.Duration
	events       eventHeap
	seq          uint64
	tasks        []*Task
	runnable     []*Task
	cur          *Task
	// spinners are parked in YieldToOthers until another task takes a
	// step or a timer fires; spinStep says the step that just ended was
	// such a yield (which wakes no one).
	spinners []*Task
	spinStep bool
	// epoch moves whenever anything but one task's atomic operations
	// happens: a timer fires, or a step ends that another task took or
	// that didn't end at an atomic operation (AtomicPoint). atomicStep
	// says the step under way ended at one; lastStepper took the last
	// step. fruitless counts the times only AtomicPoint's spinners could
	// be woken, with no step or timer between that did anything else.
	epoch       uint64
	atomicStep  bool
	lastStepper *Task
	fruitless   int
	handoff     chan struct{}
	hash        uint64
	steps       uint64
	checks      []uint64
	failMu      sync.Mutex // a goroutine outside the World may report misuse
	failure     error
	machines    []*Machine
	nMachines   atomic.Int32 // len(machines), for the watcher ([watcher-reads-concurrent-state])
	foreign     atomic.Bool  // a goroutine of no run used the run while it was on: Release leaves it whole
	// PCT state.
	pctRng      *rand.Rand
	drops       []uint64 // steps at which the running task's priority drops
	dropped     int      // how many drops happened
	lastPick    *Task
	streak      int // consecutive picks of lastPick while others could run
	pausedN     int // machines paused now
	eligible    []int
	swapped     int        // Options.Swaps applied
	nextSwap    uint64     // the step of the next swap, 0 if none
	runnableNow []Runnable // with Options.RunnableTo: the step's goroutines that could take it
	swapFailed  bool       // a swap's goroutine couldn't take its step
	// loopGoid is the goroutine that runs Run's loop (0 once it has
	// ended: its goid may be reused); looping is set
	// while Run runs, for OnLoop, which any goroutine may ask.
	loopGoid atomic.Uint64
	// callerGoid is the goroutine that called Run (kept after it returns):
	// the test's own goroutine, which a World operation after the run
	// panics on, as on the loop.
	callerGoid atomic.Uint64
	looping    atomic.Bool
	// hooking: crash hooks are running ([hooks-dont-wait]).
	hooking bool
	// cbOwner is the incarnation whose callback the loop is running (the
	// zero Inc: the simulation's own, or none).
	cbOwner Inc
	// instant counts the timer events run at s.now since the last task
	// step ([timer-livelock-reported]).
	instant int
	// abort is closed by the watchdog (a step holding the baton too
	// long): the loop stops instead of waiting for a handoff that may
	// never come. over is set then, and when Shutdown abandons a task:
	// any goroutine of the run halts at its next World operation, and
	// halted tells the loop the holder did ([run-owns-its-goroutines]).
	abort     chan struct{}
	abortOnce sync.Once
	over      atomic.Bool
	halted    chan struct{}
	queues    map[any][]*Task
	nilWorlds map[string]int  // NoteNilWorld's sites, and how often each fell back
	nilCtx    map[string]bool // the sites of nilWorlds that were dst.FromContext's
	ids       int
	stopped   bool
	pids      pidState // Pid's draws
	// The watchdog (a goroutine per Run) reads these: the task holding the
	// baton (nil between steps) and a count, raised by the loop when it
	// hands the baton over (odd) and by the goroutine when it takes it
	// (even), so a step that never hands back is noticed without a timer
	// reset on every step, and timed from when its goroutine runs.
	running atomic.Pointer[Task]
	killedN atomic.Int64 // tasks a crash or kill stopped (the watchdog's dead-lock hint)
	live    atomic.Int32 // this run's goroutines alive (Live)
	ended   atomic.Bool  // Run has returned (Live)
	stepGen atomic.Uint64
	permBuf []int // Perm's scratch, reused (see Perm)
	pass    timePass
	lines   uint64 // NewLine's
}

// Machine is a group of tasks that live and die together: one process.
type Machine struct {
	ID   int
	Name string
	// World is the machine's *dst.World (as any: sched can't import dst),
	// for dst.Current.
	World any
	// Incarnation counts restarts.
	Incarnation int
	// Internal marks a machine of the simulation's own (a host's devices,
	// the network fabric), not a process of the test's.
	Internal    bool
	dead        bool
	r           machineRace // race detection's
	s           *Scheduler
	onCrash     []func()
	host        *Host
	paused      bool
	killed      bool // the last crash was a kill: the process died, the host didn't
	down, pause []Span
	// sigs are the incarnation's signal registrations (Notify); onDrain
	// runs when its last live task returns (OnDrain). A crash clears both.
	sigs    []*sigReg
	onDrain func()
	// EnvInit is the environment each incarnation starts with ("KEY=value"
	// entries): its host's setup sets it. pid, env and exit are this
	// incarnation's (process.go), valid while their *Inc is Incarnation+1.
	EnvInit        []string
	env            []string
	pid, exit      int
	pidInc, envInc int
	exitInc        int
}

type sigReg struct {
	sigs []os.Signal
	fn   func(os.Signal)
}

// Notify registers fn for sigs (every signal if none) sent to this
// incarnation of the machine (Signal), as signal.Notify does for a
// process; stop unregisters it. A crash or kill ends the registration.
func (m *Machine) Notify(sigs []os.Signal, fn func(os.Signal)) (stop func()) {
	r := &sigReg{sigs: slices.Clone(sigs), fn: fn}
	m.sigs = append(m.sigs, r)
	inc := m.Incarnation
	return func() {
		if m.Incarnation == inc {
			m.sigs = slices.DeleteFunc(m.sigs, func(x *sigReg) bool { return x == r })
		}
	}
}

// Signal delivers sig to the machine's registrations for it, in the
// order they were made, and reports whether any took it: with none, Go's
// default for a terminating signal is that the process dies.
func (m *Machine) Signal(sig os.Signal) bool {
	took := false
	for _, r := range slices.Clone(m.sigs) {
		if len(r.sigs) == 0 || slices.Contains(r.sigs, sig) {
			took = true
			r.fn(sig)
		}
	}
	return took
}

// OnDrain runs fn (once, from the task that returns last) when the
// machine's last live task returns: the process has exited on its own.
// nil cancels it; a crash or kill does too.
func (m *Machine) OnDrain(fn func()) { m.onDrain = fn }

// SatSub is a - b, saturating at the Durations' bounds as time.Time.Sub
// does.
func SatSub(a, b time.Duration) time.Duration {
	d := a - b
	switch {
	case b > 0 && d > a:
		return math.MinInt64
	case b < 0 && d < a:
		return math.MaxInt64
	}
	return d
}

// SatAdd is a + b, saturating at the Durations' bounds the way the Go
// runtime's timer `when` saturates: a timer that far out never fires in
// a run's lifetime, so the exact bound doesn't matter, but overflow must
// not wrap it into the past ([huge-durations-saturate]).
func SatAdd(a, b time.Duration) time.Duration {
	d := a + b
	switch {
	case b > 0 && d < a:
		return math.MaxInt64
	case b < 0 && d > a:
		return math.MinInt64
	}
	return d
}

// An Era is a stretch of a machine's wall clock between two steps: the
// sum of the steps before it, and the Location its times carry (each
// era's own pointer, named "UTC" at offset 0).
type Era struct {
	Steps time.Duration
	Loc   *time.Location
}

// TagEras makes the machine's wall readings carry their era (in a run
// where a fault may step clocks), from era 0 on: before it, its times are
// in time.UTC and its clock can't be stepped.
func (m *Machine) TagEras() {
	if m.host.eras == nil {
		m.host.eras = []Era{{0, time.FixedZone("UTC", 0)}}
	}
}

// Step moves the machine's wall clock by d (an NTP step, a snapshot
// restore), opening a new era; its local clock, which timers and
// deadlines follow, doesn't move. False if the eras aren't tagged.
func (m *Machine) Step(d time.Duration) bool {
	if m.host.eras == nil {
		return false
	}
	m.host.eras = append(m.host.eras, Era{m.host.eras[len(m.host.eras)-1].Steps + d, time.FixedZone("UTC", 0)})
	return true
}

// Era is the clock's current era (the zero Era when untagged).
func (m *Machine) Era() Era {
	if m.host.eras == nil {
		return Era{}
	}
	return m.host.eras[len(m.host.eras)-1]
}

// StepsOf is the sum of the steps behind a wall reading of this clock in
// loc: its era's, or, for a Location of none of its eras (a time stripped
// by UTC or In, parsed, or another machine's), the current era's, which
// is wall arithmetic, as Go does for a time without a monotonic reading.
func (m *Machine) StepsOf(loc *time.Location) time.Duration {
	for i := len(m.host.eras) - 1; i >= 0; i-- {
		if m.host.eras[i].Loc == loc {
			return m.host.eras[i].Steps
		}
	}
	return m.Era().Steps
}

// Span is a stretch of true time; Open while it lasts (To is then 0).
type Span struct {
	From, To time.Duration
	Open     bool
}

func open(ss []Span, now time.Duration) []Span { return append(ss, Span{From: now, Open: true}) }

func closeLast(ss []Span, now time.Duration) {
	if n := len(ss); n > 0 && ss[n-1].Open {
		ss[n-1].To, ss[n-1].Open = now, false
	}
}

// Downtime is when the machine was crashed or killed, each crash to its
// restart (Open if it hasn't restarted).
func (m *Machine) Downtime() []Span { return slices.Clone(m.down) }

// Pauses is when the machine was paused, each pause to its resume or the
// crash that ended it.
func (m *Machine) Pauses() []Span { return slices.Clone(m.pause) }

// Paused reports whether the machine is paused.
func (m *Machine) Paused() bool { return m.paused }

// Clock is a machine's clock: its local time is Offset + Rate x the
// simulation's true time. It belongs to the machine, not the process, so
// it carries on across restarts. The zero Clock is true time.
type Clock struct {
	Offset time.Duration
	Rate   float64 // 1 + drift; 0 means 1
}

// SetClock sets the machine's clock (before it runs).
func (m *Machine) SetClock(c Clock) {
	if c.Rate == 0 {
		c.Rate = 1
	}
	m.host.clock = c
}

// Clock returns the machine's clock.
func (m *Machine) Clock() Clock {
	if m.host.clock.Rate == 0 {
		return Clock{Offset: m.host.clock.Offset, Rate: 1}
	}
	return m.host.clock
}

// Local converts true time to the machine's local time. The conversion
// saturates at the Durations' bounds: a clock with an offset and drift
// can read beyond them for a true time that fits ([huge-durations-saturate]).
func (m *Machine) Local(t time.Duration) time.Duration {
	c := m.Clock()
	if c.Rate == 1 {
		return SatAdd(c.Offset, t)
	}
	return SatAdd(c.Offset, durationOf(float64(t)*c.Rate))
}

// durationOf is time.Duration(f), with the out-of-range cases pinned:
// converting a float64 too big for an int64 is undefined by Go, and a
// huge one must not wrap to a negative Duration ([huge-durations-saturate]).
func durationOf(f float64) time.Duration {
	switch {
	case f >= float64(math.MaxInt64):
		return math.MaxInt64
	case f <= float64(math.MinInt64):
		return math.MinInt64
	case math.IsNaN(f):
		return 0
	}
	return time.Duration(f)
}

// LocalNow is the machine's local time now.
func (m *Machine) LocalNow() time.Duration { return m.Local(m.s.now) }

// TrueAt is the earliest true time, not before now, at which the machine's
// clock reads at least local: when a timer set for local should fire.
// A local reading no true time ever reaches (past the Duration bound, as
// std's timers past maxWhen are) is pinned to the latest true time, so
// the timer waits out the run instead of firing at once
// ([huge-durations-saturate]).
func (m *Machine) TrueAt(local time.Duration) time.Duration {
	c := m.Clock()
	var t time.Duration
	if c.Rate == 1 {
		t = SatSub(local, c.Offset)
	} else {
		if m.Local(math.MaxInt64) < local {
			// No true time reaches this reading (a clock behind and fast,
			// a "never" timer armed after time 0): pin it here, since the
			// rounding loop below would step towards 2^63 one nanosecond
			// at a time and never return.
			return math.MaxInt64
		}
		t = durationOf(math.Ceil(float64(SatSub(local, c.Offset)) / c.Rate))
		for t < math.MaxInt64 && m.Local(t) < local { // float rounding
			t++
		}
	}
	return max(t, m.s.now)
}

// TrueAfter is the true time at which d of the machine's local time will
// have passed. A duration std's runtime would saturate (a keepalive of
// "never", as grpc's math.MaxInt64) stays a timer that doesn't fire
// within the run, not one that fires at once ([huge-durations-saturate]).
func (m *Machine) TrueAfter(d time.Duration) time.Duration { return m.TrueAt(SatAdd(m.LocalNow(), d)) }

// Dead reports whether the machine is crashed (and not yet restarted).
func (m *Machine) Dead() bool { return m.dead }

// Alive reports whether incarnation inc of the machine is still running:
// timers and callbacks created by an earlier incarnation must not fire.
func (m *Machine) Alive(inc int) bool { return !m.dead && m.Incarnation == inc }

// Inc is one incarnation of a machine: what a goroutine, a timer or a
// callback belongs to. Nothing of an Inc that has died runs
// ([dead-runs-nothing]). The zero Inc belongs to no machine (the
// simulation's own) and is always alive.
type Inc struct {
	m *Machine
	n int
}

// Inc is the machine's current incarnation.
func (m *Machine) Inc() Inc { return Inc{m, m.Incarnation} }

// Alive reports whether the incarnation is still running.
func (i Inc) Alive() bool { return i.m == nil || i.m.Alive(i.n) }

// OnCrash registers fn to run when the machine crashes (e.g. its disk loses
// unsynced data). Hooks run in registration order; Killed tells them
// whether this crash is a kill.
func (m *Machine) OnCrash(fn func()) { m.onCrash = append(m.onCrash, fn) }

// Killed reports whether the machine's last crash was a kill (Kill): its
// process died but its host stayed up, so the host's page cache, and
// everything written to it, survived.
func (m *Machine) Killed() bool { return m.killed }

// Live returns the names of m's live tasks, sorted: those not finished
// and not killed. A crash kills every task of the incarnation it ends, so
// these are the current incarnation's.
func (m *Machine) Live() []string {
	var names []string
	for _, t := range m.s.tasks {
		if t.Machine == m && t.state != finished && !t.killed {
			names = append(names, t.Name)
		}
	}
	slices.Sort(names)
	return names
}

// Waiting is Live with what each parked goroutine waits for ("name:
// chan recv"; a goroutine that can run has no wait): for liveness
// failures, where the question is what a stuck machine is blocked on.
func (m *Machine) Waiting() []string {
	m.s.look() // who asks knows that they wait (LookedSince)
	var out []string
	for _, t := range m.s.tasks {
		if t.Machine == m && t.state != finished && !t.killed {
			if w := t.Blocked(); w != "" {
				out = append(out, t.Name+": "+w)
			} else {
				out = append(out, t.Name)
			}
		}
	}
	slices.Sort(out)
	return out
}

type state int

const (
	parked state = iota
	runnable
	running
	finished
)

// Task is one simulated goroutine.
type Task struct {
	ID      int
	Name    string
	Machine *Machine
	// Parent is the task that spawned this one (nil if spawned from
	// outside any task).
	Parent     *Task
	s          *Scheduler
	wake       chan struct{}
	state      state
	killed     bool
	blocked    string
	r          taskRace // race detection's state (nothing without -race)
	sleepTimer Timer    // the wake-up of the current Sleep (Interrupt stops it)
	steps      uint64   // steps this task ran (a run past its limits names the busiest)
	goid       uint64
	goidShared atomic.Uint64 // goid, for goroutines other than the scheduler's (HeldByCaller); 0 once it exits
	prio       float64       // PCT priority (higher runs first)
	sleepUntil time.Duration // with blocked == sleeping
	work       string        // the Work it sleeps for, if any
	site       uint64        // where it last handed off, or started (Options.Pairs)
	// wokenBy is the wait queue whose WakeOne made the task runnable, until
	// it runs: a kill before then passes the wake-up on
	// ([wakeup-survives-kill]).
	wokenBy any
	// heldBy, while the task waits in ParkOnLock, says whether what it
	// waits for (the queue's key) is held by a goroutine of another run
	// ([shared-lock-is-misuse]).
	heldBy  func(key any, s *Scheduler) string
	parkKey any
	// call is the dst.Call whose operation the task is running (dst.Step
	// finds it here), or nil.
	call any
	// spinN is the task's atomic reads since the run's epoch was
	// spinEpoch (AtomicPoint).
	spinEpoch uint64
	spinN     int32
	softSpin  bool  // parked in spinners by spin, not YieldToOthers
	rounds    int32 // of polling atomics since it last did anything else
	yields    int32 // of a Yield's spin since it last waited for anything else
	reads     int32 // of the clock, in step readStep
	readStep  uint64
	polls     bool // the clock: ClockRead made it yield, and it did nothing else since
	// exiting is set by EndGoroutine: the task's runtime.Goexit is on purpose
	// (dsttest.T's FailNow), not a stray one ([goexit-reported]).
	exiting bool
}

// SetCall sets the call whose operation the task runs (dst.Call's, for
// dst.Step), returning the one it replaces: a call made inside another's
// operation restores the outer one when it returns.
func (t *Task) SetCall(c any) (prev any) {
	prev, t.call = t.call, c
	return prev
}

// Call is the call whose operation the task runs, or nil.
func (t *Task) Call() any { return t.call }

// Sched returns the task's scheduler.
//
//go:norace
func (t *Task) Sched() *Scheduler { return t.s }

// awaitBaton waits for the baton, and counts the step as begun once the
// goroutine has it ([stall-counts-from-the-baton]): the loop's count of
// steps is odd from its handoff until then, which the watchdog doesn't
// time, so a goroutine the OS hasn't run yet is never held to account.
// It is the scheduler's own wait, which the stall watcher never samples
// as blocked.
func (t *Task) awaitBaton() {
	raceOff()
	<-t.wake
	t.s.stepGen.Add(1)
	raceOn()
	t.s.raceTaskWoke() // the loop's clock (and no task's)
	if t.goid != 0 {   // a new task breaks once registered (main)
		t.breakHere()
	}
}

// breakHere calls Options.OnBreak when the task takes step BreakAt
// ([breakat-stops-there]).
func (t *Task) breakHere() {
	if o := &t.s.opts; o.BreakAt != 0 && t.s.steps == o.BreakAt && o.OnBreak != nil {
		o.OnBreak(false)
	}
}

// end stops a killed task's goroutine for good, holding the baton: it
// hands the baton back and blocks forever, running nothing more, not even
// its deferred functions ([killed-runs-no-defers]). (A killed task is
// never woken, so a goroutine gets here only by a wake-up sent before
// the kill.)
func (t *Task) end() {
	t.state = parked
	t.blocked = "killed"
	t.s.handOff(t)
	select {}
}

// New returns a scheduler for one run.
func New(opts Options) *Scheduler {
	if opts.Watchdog == 0 {
		opts.Watchdog = 10 * time.Second * raceSlowdown
	}
	if opts.CheckpointEvery == 0 {
		opts.CheckpointEvery = 1000
	}
	if opts.StallWarn == 0 {
		opts.StallWarn = 250 * time.Millisecond
	}
	if opts.BusyAfter == 0 {
		opts.BusyAfter = 2 * time.Second
	}
	s := &Scheduler{serial: serials.Add(1),
		epoch:   1, // a task's spinEpoch 0 is "no count"
		opts:    opts,
		handoff: make(chan struct{}),
		abort:   make(chan struct{}),
		halted:  make(chan struct{}, 1),
		hash:    14695981039346656037,
		queues:  map[any][]*Task{},
		curSeed: opts.Seed,
		marks:   map[string]int{},
		firstAt: map[string]uint64{},
		pairs:   map[uint64]uint64{},
	}
	s.initStalls()
	if len(opts.Swaps) > 0 {
		s.nextSwap = opts.Swaps[0].Step
	}
	s.rng = s.Rand("sched")
	s.initTime()
	if opts.PCTDepth > 0 {
		s.pctRng = s.Rand("pct")
		h := opts.PCTHorizon
		if h == 0 {
			h = 10000
		}
		for range opts.PCTDepth - 1 {
			s.drops = append(s.drops, 1+s.pctRng.Uint64N(h))
		}
		slices.Sort(s.drops)
	}
	return s
}

// starveLimit is how many steps in a row PCT lets one task run while
// others are runnable before demoting it, so a polling loop with the
// highest priority can't starve the goroutine it waits for.
const starveLimit = 100

// pick removes and returns the next task to run, or nil if every
// runnable task is on a paused machine.
//
//go:norace
func (s *Scheduler) pick() *Task {
	// The candidates: runnable tasks whose machine isn't paused.
	s.eligible = s.eligible[:0]
	for i, t := range s.runnable {
		if s.pausedN == 0 || !t.Machine.paused {
			s.eligible = append(s.eligible, i)
		}
	}
	n := len(s.eligible)
	if n == 0 {
		return nil
	}
	if s.opts.RunnableTo != 0 && s.opts.RecordSteps && s.steps+1 >= s.opts.RunnableFrom && s.steps+1 <= s.opts.RunnableTo {
		s.runnableNow = make([]Runnable, 0, n)
		for _, i := range s.eligible {
			t := s.runnable[i]
			site := t.site
			if site == 0 {
				site = startSite(t.Name)
			}
			s.runnableNow = append(s.runnableNow, Runnable{Task: t.String(), At: SiteName(site)})
		}
	}
	if s.pctRng == nil {
		i := s.eligible[s.rng.IntN(n)]
		if s.steps+1 == s.nextSwap { // the draw is made; its result replaced
			j, ok := s.swapTo()
			if !ok {
				return nil
			}
			i = j
		}
		t := s.runnable[i]
		s.runnable = slices.Delete(s.runnable, i, i+1)
		return t
	}
	best := func() int {
		b := s.eligible[0]
		for _, i := range s.eligible {
			if s.runnable[i].prio > s.runnable[b].prio {
				b = i
			}
		}
		return b
	}
	i := best()
	t := s.runnable[i]
	if s.dropped < len(s.drops) && s.steps+1 >= s.drops[s.dropped] {
		// A priority drop: the task about to run falls below every
		// starting priority (they are in (1, 2)).
		s.dropped++
		t.prio = 1 - float64(s.dropped)/float64(len(s.drops)+1)
		i = best()
		t = s.runnable[i]
	}
	if t == s.lastPick && n > 1 {
		s.streak++
		if s.streak >= starveLimit {
			low := t.prio
			for _, j := range s.eligible {
				low = min(low, s.runnable[j].prio)
			}
			t.prio = low - 1
			s.streak = 0
			i = best()
			t = s.runnable[i]
		}
	} else {
		s.streak = 0
	}
	s.lastPick = t
	if s.steps+1 == s.nextSwap { // PCT's state as if t ran; another runs
		j, ok := s.swapTo()
		if !ok {
			return nil
		}
		i = j
		t = s.runnable[i]
	}
	s.runnable = slices.Delete(s.runnable, i, i+1)
	return t
}

// swapTo is the runnable index of the next swap's goroutine among the
// eligible ones; if it isn't one, the run fails and ok is false.
func (s *Scheduler) swapTo() (i int, ok bool) {
	sw := s.opts.Swaps[s.swapped]
	s.swapped++
	s.nextSwap = 0
	if s.swapped < len(s.opts.Swaps) {
		s.nextSwap = s.opts.Swaps[s.swapped].Step
	}
	var names []string
	for _, i := range s.eligible {
		name := s.runnable[i].String()
		if name == sw.Task {
			s.Logf("swap %d: step %d runs %s", s.swapped, sw.Step, name)
			return i, true
		}
		names = append(names, strconv.Quote(name))
	}
	s.swapFailed = true
	s.Fail(&MisuseError{msg: fmt.Sprintf("the path's swap at step %d: %q can't take the step, it isn't runnable there (runnable: %s)", sw.Step, sw.Task, strings.Join(names, ", "))})
	return 0, false
}

// swapsUnreached is the error of a run that ended before its next swap's
// step, or nil.
func (s *Scheduler) swapsUnreached(err error) error {
	if s.swapped >= len(s.opts.Swaps) || s.swapFailed {
		return err
	}
	how := "passed"
	if err != nil {
		how = "failed: " + strings.SplitN(err.Error(), "\n", 2)[0]
	}
	return &MisuseError{msg: fmt.Sprintf("the path's swap at step %d never came: the run ended at step %d (it %s)", s.opts.Swaps[s.swapped].Step, s.steps, how)}
}

// Rand returns a generator for one named consumer, derived from the seed
// and the label only. Adding a consumer never changes another's stream.
func (s *Scheduler) Rand(label string) *rand.Rand { return rand.New(quietPCG{s.stream(label)}) }

// quietPCG is a stream as a rand.Source whose draws the race detector
// doesn't instrument (go:norace, with PCG.Uint64 inlined into it): a
// stream's state is the kit's, drawn by whichever task or the loop holds
// the baton. The draws are the PCG's, unchanged.
type quietPCG struct{ p *rand.PCG }

//go:norace
func (q quietPCG) Uint64() uint64 { return q.p.Uint64() }

//go:norace
func (s *Scheduler) stream(label string) *rand.PCG {
	k := labelKey(label)
	st := &stream{key: k, pcg: rand.NewPCG(s.curSeed^k, s.curSeed*0x9e3779b97f4a7c15+k)}
	s.streams = append(s.streams, st)
	return st.pcg
}

// OwnedRand is Rand for code the run's tasks call (a World's Rand): a
// draw, or a new stream, from a goroutine that may not read the run's
// state fails the run (Owns) and gets a value of no stream, which leaves
// every stream as it was ([foreign-reads-fail]).
func (s *Scheduler) OwnedRand(label string) *rand.Rand {
	if !s.Owns() {
		return rand.New(ownedSource{s, rand.NewPCG(0, 0)}) // none of the run's
	}
	return rand.New(ownedSource{s, s.stream(label)})
}

type ownedSource struct {
	s   *Scheduler
	pcg *rand.PCG
}

func (o ownedSource) Uint64() uint64 {
	if !o.s.Reads() {
		return rand.Uint64() // not a stream's: the run's draws stay as they were
	}
	return quietDraw(o.pcg)
}

// quietDraw is a stream's draw the race detector doesn't see (quietPCG).
//
//go:norace
func quietDraw(p *rand.PCG) uint64 { return p.Uint64() }

// Local is the run's value for key, made by mk on first use: state a
// package-level object (a dst.Pool) keeps per simulation, so parallel
// simulations never share it. Only the task holding the baton may call it.
func (s *Scheduler) Local(key any, mk func() any) any {
	if v, ok := s.locals[key]; ok {
		return v
	}
	if s.locals == nil {
		s.locals = map[any]any{}
	}
	v := mk()
	s.locals[key] = v
	return v
}

// ConfigRand is a stream for the run's configuration (a machine's clock,
// say): drawn from the root seed, and never reseeded at a fork.
func (s *Scheduler) ConfigRand(label string) *rand.Rand {
	k := labelKey(label)
	return rand.New(rand.NewPCG(s.opts.Seed^k, s.opts.Seed*0x9e3779b97f4a7c15+k))
}

func labelKey(label string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(label))
	return h.Sum64()
}

// fork reseeds every stream of choices from seed, each by its label.
func (s *Scheduler) fork(seed uint64) {
	s.curSeed = seed
	for _, st := range s.streams {
		st.pcg.Seed(seed^st.key, seed*0x9e3779b97f4a7c15+st.key)
	}
	s.forked++
	s.forkAt = append(s.forkAt, s.steps)
	s.forkNow = false
	s.Logf("fork %d: seed %d (step %d)", s.forked, seed, s.steps)
	if s.OnFork != nil {
		s.OnFork(s.forked)
	}
}

// Mark records that the marker name was reached (a marker): it anchors
// forks, and its first step is reported by FirstMarks.
//
// Mark itself is race-instrumented and never inlined, its bookkeeping in
// mark (go:norace): a race report's stack shows a caller's frame only
// through its callee's instrumented entry, so a go:norace function called
// directly leaves its caller (Harness.Mark, the kit's) out of the report,
// and its own frame, given only by the access's caller pc, is lost on Go
// 1.27 for a single-result map read (runtime.mapaccess1_faststr reports
// itself as its caller): the race between two sides of the kit's
// bookkeeping then read as the program's ([race-mark-bookkeeping]).
//
//go:noinline
func (s *Scheduler) Mark(name string) { s.mark(name) }

//go:norace
func (s *Scheduler) mark(name string) {
	s.marks[name]++
	if s.marks[name] == 1 {
		s.firstAt[name] = s.steps
	}
	if s.forked < len(s.opts.Forks) {
		f := s.opts.Forks[s.forked]
		if f.Marker == name && s.marks[name] == f.N {
			s.forkNow = true // after the current step
		}
	}
}

// FirstMarks is the step at which each marker was first reached.
func (s *Scheduler) FirstMarks() map[string]uint64 { return s.firstAt }

// FirstPairs is the step at which each interleaving pair first ran, when
// Options.Pairs is set. A pair is two code sites: where one task handed
// the baton back (parked or yielded), and where the task that ran next
// resumes (its own last handoff, or its start). Sites are the first frame
// outside go-dst-kit, as function and line, so a pair names the same
// handoff in every process and run. A pair the run hasn't seen before is
// an ordering of the program's goroutines it hasn't tried: what the
// explorer steers by.
//
// Verified:
//   - [pairs-name-program-lines] Every pair is two of the program's own
//     scheduling points (or a start, a finished task, or the run's first
//     step), never a go-dst-kit frame; its seed run again records the
//     same pairs at the same steps; recording pairs doesn't change the
//     run, and nothing is recorded when Pairs is off.
//   - [kit-frames-arent-sites] Through dsttest too (its harness, the
//     fault injector, the faults), no site is a frame of go-dst-kit's
//     own code: a pair names only the program's lines, so a guided
//     exploration doesn't change with a kit release that moves a line of
//     its own. (A program's own sites are function and line: guided
//     results move when its code moves.)
//   - [pairs-same-in-every-process] A seed records the same pairs, at the
//     same steps, in a new process.
func (s *Scheduler) FirstPairs() map[uint64]uint64 { return s.pairs }

// ForkSteps is the step each applied fork was applied at.
func (s *Scheduler) ForkSteps() []uint64 { return s.forkAt }

// ForksApplied is how many of Options.Forks the run reached.
func (s *Scheduler) ForksApplied() int { return s.forked }

// Seed returns the run's seed.
func (s *Scheduler) Seed() uint64 { return s.opts.Seed }

// NewMachine adds a machine.
func (s *Scheduler) NewMachine(name string) *Machine {
	return s.NewProcess(&Host{Name: name}, name)
}

// A Host is a box that processes (Machines) run on: they share its clock
// (offset, drift and eras). Power is the runner's: it crashes each of a
// host's processes.
type Host struct {
	Name  string
	clock Clock
	// eras are the clock's wall eras (TagEras), each with the steps taken
	// before it and its Location; nil: untagged, no steps.
	eras  []Era
	procs []*Machine
}

// Processes are the machines on the host, in the order they were made.
func (h *Host) Processes() []*Machine { return h.procs }

// NewProcess makes a machine (a process) on host h, sharing its clock.
func (s *Scheduler) NewProcess(h *Host, name string) *Machine {
	m := &Machine{ID: len(s.machines), Name: name, s: s, host: h}
	h.procs = append(h.procs, m)
	s.machines = append(s.machines, m)
	raceOff() // race detection: the kit's sync hidden ([race-loop-no-task-clock], kit-newprocess)
	s.nMachines.Store(int32(len(s.machines)))
	raceOn()
	if s.lockObs != nil {
		// A crash or kill ends the machine's tasks where they are (they
		// run no defers): the lock observer drops what they held
		// (LockObserver's doc: keep the schedule).
		m.OnCrash(func() { s.lockObs.MachineCrashed(m) })
	}
	return m
}

// Host is the host the machine runs on.
func (m *Machine) Host() *Host { return m.host }

// OnLoop reports whether the caller is this scheduler's loop goroutine
// while Run runs: a callback between steps (a timer, a hook a timer
// triggers, an invariant). With HeldByCaller and CurrentTask it says
// whether a goroutine is within a step of the run. Any goroutine may ask.
func (s *Scheduler) OnLoop() bool {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	r := s.looping.Load() && s.loopGoid.Load() == goid.Cheap()
	raceOn()
	return r
}

// NextID returns a fresh identifier for diagnostics (channel numbers etc.).
//
//go:norace
func (s *Scheduler) NextID() int { s.ids++; return s.ids }

// Now is the virtual time since the start of the run.
func (s *Scheduler) Now() time.Duration { return s.now }

// Steps is the number of baton handoffs so far.
func (s *Scheduler) Steps() uint64 { return s.steps }

// Fingerprint is a hash of every scheduling decision, timer and traced
// value so far.
func (s *Scheduler) Fingerprint() uint64 { return s.hash }

// StepLog is every step so far, with Options.RecordSteps (else nil).
func (s *Scheduler) StepLog() []StepRecord { return s.stepLog }

// Checkpoints are the fingerprints recorded every CheckpointEvery steps.
func (s *Scheduler) Checkpoints() []uint64 { return s.checks }

// Trace folds values into the fingerprint.
//
//go:norace
func (s *Scheduler) Trace(vals ...uint64) {
	for _, v := range vals {
		s.hash = (s.hash ^ v) * 1099511628211
	}
}

// TraceString folds a string into the fingerprint.
func (s *Scheduler) TraceString(str string) {
	s.Trace(uint64(len(str)))
	for i := 0; i < len(str); i++ {
		s.Trace(uint64(str[i]))
	}
}

// Logf writes a verbose line, if enabled.
func (s *Scheduler) Logf(format string, args ...any) {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	if s.opts.Logf != nil {
		s.opts.Logf("%12v %s", s.now, fmt.Sprintf(format, args...))
	}
	raceOn()
}

// Verbose reports whether Logf output goes anywhere.
func (s *Scheduler) Verbose() bool { return s.opts.Logf != nil }

// Fail ends the run with err (the first failure wins). Fail and Err are
// go:norace (race detection): the failure is the kit's state, written by
// whichever goroutine fails the run (a task, the loop, a fire goroutine,
// whose clock the loop never takes) and read by the loop.
//
//go:norace
func (s *Scheduler) Fail(err error) {
	raceOff() // race detection: the kit's sync hidden, the Unlock's too (nothing without it)
	s.failMu.Lock()
	if s.failure == nil {
		s.failure = err
	}
	s.failMu.Unlock()
	raceOn()
}

// Err returns the run's failure, if any.
//
//go:norace
func (s *Scheduler) Err() error {
	raceOff() // race detection: the kit's sync hidden, the Unlock's too (nothing without it)
	s.failMu.Lock()
	r := s.failure
	s.failMu.Unlock()
	raceOn()
	return r
}

func (s *Scheduler) failed() bool { return s.Err() != nil }

// Spawn starts fn as a new task on machine m. It runs when the seed picks
// it; Spawn itself doesn't yield.
func (s *Scheduler) Spawn(m *Machine, name string, fn func()) *Task {
	return s.spawn(m.Inc(), name, s.cur, fn, nil)
}

// SpawnAfter is Spawn for a timer's callback (dst's AfterFunc) under race
// detection: the task's first act acquires tok, which the timer's arming
// released (Go's timer edge: runtime/time.go releases in newTimer and
// Reset, and the callback acquires it). Without race detection it is
// Spawn. No closure of the caller's runs below fn: the callback's stack
// is the one Spawn gives.
func (s *Scheduler) SpawnAfter(m *Machine, name string, fn func(), tok unsafe.Pointer) *Task {
	return s.spawn(m.Inc(), name, s.cur, fn, tok)
}

// SpawnRoot is Spawn with no parent: work that belongs to no task -- a
// machine's boot, wherever it is started from, or work another task hands
// off and may give up on (dst's callService runs a service's side of a
// call on one), which the run reports as leftover work of its own rather
// than the spawner's.
func (s *Scheduler) SpawnRoot(m *Machine, name string, fn func()) *Task {
	return s.spawn(m.Inc(), name, nil, fn, nil)
}

// SpawnFor is Spawn for incarnation i, from a callback that incarnation
// set (a timer's AfterFunc, a context's AfterDone): if i has died since,
// the goroutine never starts.
func (s *Scheduler) SpawnFor(i Inc, name string, fn func()) *Task {
	return s.spawn(i, name, s.cur, fn, nil)
}

// spawn makes the task. For a dead incarnation, or once Shutdown has
// begun, it is born finished and killed and its goroutine never starts
// ([dead-runs-nothing], [nothing-leaks]): nothing could ever run it, or
// end it.
//
// Under race detection the kit's work here, the go statement included,
// is hidden from the race detector: the child gets the spawner's clock
// by raceSpawned only, and then what it acquires at acq (SpawnAfter), if
// not nil.
//
//go:norace
func (s *Scheduler) spawn(i Inc, name string, parent *Task, fn func(), acq unsafe.Pointer) *Task {
	raceOff()
	if !s.Owns() {
		t := &Task{ID: -1, Name: name, Machine: i.m, s: s, state: finished, killed: true} // never starts
		raceOn()
		return t
	}
	t := &Task{ID: len(s.tasks), Name: name, Machine: i.m, Parent: parent, s: s, state: runnable}
	t.raceSetAcq(acq)
	if s.pctRng != nil {
		t.prio = 1 + s.pctRng.Float64()
	}
	s.tasks = append(s.tasks, t)
	if s.shuttingDown || !i.Alive() {
		t.state, t.killed = finished, true
		s.Logf("spawn %s: not started (its process is dead, or the run is over)", t)
		raceOn()
		return t
	}
	t.wake = make(chan struct{})
	s.runnable = append(s.runnable, t)
	s.noteWoke("+", t)
	s.Logf("spawn %s", t)
	raceSpawned(t)
	raceRebornSpawn(t)
	labels := s.st.labels
	if s.opts.BreakAt != 0 {
		// Under -dst.breakat only: the debugger's "goroutines -l" reads like the timeline.
		labels = pprof.WithLabels(labels, pprof.Labels("dst", t.String()))
	}
	go t.main(fn, labels) // the labels now: a task the run never starts may first run after Release
	raceOn()
	return t
}

// internal reports whether t is the simulation's own (a device's, the
// fabric's), not the program's: its steps make no pairs.
func (t *Task) internal() bool { return t.Machine != nil && t.Machine.Internal }

// machines is the scheduler's machine count, the load hidden under race
// detection (NewProcess's store too): kit bookkeeping, never a program
// edge.
func (t *Task) machines() int32 {
	raceOff()
	n := t.s.nMachines.Load()
	raceOn()
	return n
}

func (t *Task) String() string {
	if t.Machine != nil && t.machines() > 1 {
		return fmt.Sprintf("%s/%s#%d", t.Machine.Name, t.Name, t.ID)
	}
	return fmt.Sprintf("%s#%d", t.Name, t.ID)
}

func (t *Task) main(fn func(), labels context.Context) {
	raceFirst(unsafe.Pointer(t))     // the spawner's clock (raceSpawned)
	raceFirstAcq(t)                  // a timer callback's arming (SpawnAfter)
	raceReborn(t)                    // a restarted process's first task: its earlier incarnations' clocks
	raceOff()                        // the task's goroutine runs the kit hidden; only fn runs with its sync seen
	pprof.SetGoroutineLabels(labels) // the stall watcher finds the run's goroutines by it
	t.awaitBaton()
	t.goid = goid.Cheap()
	t.goidShared.Store(t.goid)
	register(t)
	t.breakHere()
	returned := false
	inUser := false
	defer func() {
		if inUser {
			raceOff() // fn panicked or called Goexit
		}
		// nil for a runtime.Goexit too, which never comes from the kit: a
		// kill parks the goroutine for good instead and never gets here.
		r := recover()
		// Still registered while it ends: what its end runs (OnPanic's
		// kill and its crash hooks, OnDrain) is within its step, as any
		// of its code is (a Cond it signals, a lock it releases).
		defer t.finish()
		if r == nil && !returned && !t.exiting {
			t.s.Fail(&MisuseError{msg: fmt.Sprintf("goroutine %s ended with runtime.Goexit: t.FailNow, t.Fatal, t.SkipNow or a require.* on the test's own *testing.T, "+
				"or a library calling runtime.Goexit. Inside a simulation, assert with h.T(check), whose failures fail the seed ([goexit-reported])", t), Stack: goexitStack()})
		}
		if r != nil {
			if t.Machine != nil && t.s.OnPanic != nil && t.s.OnPanic(t, r) {
				t.state = finished // this goroutine is ending already
				if t.s.Verbose() { // the log isn't in the fingerprint; the stack costs a walk
					t.s.Logf("goroutine %s panicked, killing its process: %v\n%s", t, r, userStack())
				}
				t.s.Kill(t.Machine)
			} else {
				t.s.Fail(&PanicError{Task: t.String(), Value: r, Stack: userStack()})
			}
		}
		t.state = finished
		if t.s.opts.Pairs && !t.internal() {
			t.s.lastSite, t.s.lastOn = siteFinished, ""
		}
		if m := t.Machine; m != nil && m.onDrain != nil && !t.killed && !m.dead && len(m.Live()) == 0 {
			fn := m.onDrain
			m.onDrain = nil
			fn()
		}
	}()
	if t.killed {
		returned = true
		return
	}
	inUser = true
	raceOn()
	fn()
	raceOff()
	inUser = false
	returned = true
}

// EndGoroutine ends the calling goroutine on purpose, as dsttest.T's FailNow
// does: runtime.Goexit for a task of this run holding the baton (its
// deferred calls run, and the run doesn't report it as a stray Goexit),
// and a panic that the callback guard takes as a failure already recorded
// on the loop (an Always check, a timer callback: a Goexit there would end
// the loop). Any other goroutine (a raw go statement's, a finalizer, a
// task of another run) isn't the run's to end: EndGoroutine returns to
// it, doing nothing ([foreign-caller-survives]).
func (s *Scheduler) EndGoroutine() {
	if s.OnLoop() {
		panic(loopExit{})
	}
	t := CurrentTask()
	if t == nil || t.s != s || !s.HeldByCaller() {
		return
	}
	t.exiting = true
	runtime.Goexit()
}

// loopExit is EndGoroutine's panic on the loop goroutine.
type loopExit struct{}

// finish is the last of a task's goroutine: it forgets the goroutine and
// hands the baton back. A panic in the ending itself (a crash hook run by
// OnPanic's kill, an OnDrain function) fails the run rather than the
// process.
func (t *Task) finish() {
	if r := recover(); r != nil {
		t.s.Fail(&PanicError{Task: t.String(), Value: r, Stack: userStack()})
	}
	t.state = finished
	unregister(t)
	if t.s.lockObs != nil {
		// The goroutine is ending, holding what it may: its locks'
		// bookkeeping goes with it (LockObserver's doc: keep the schedule).
		t.s.lockObs.TaskEnd(t)
	}
	// The goroutine's g is about to be free for reuse, before the
	// scheduler, taking the baton back, clears running: no goroutine may
	// then match this task in HeldByCaller (a g is never 0).
	t.goidShared.Store(0)
	t.s.handOff(t)
}

// PanicError is a panic in a simulated goroutine.
type PanicError struct {
	Task  string
	Value any
	Stack string
}

func (e *PanicError) Error() string {
	return fmt.Sprintf("goroutine %s panicked: %v\n%s", e.Task, e.Value, e.Stack)
}

// Current returns the task holding the baton, for an operation it is
// about to make. It checks that the caller is that task's goroutine: a
// World operation from anywhere else fails a run with a MisuseError
// (stranger). Current then returns nil, to a goroutine of no run (a raw go
// statement, a finalizer or a cleanup, a C thread's callback), which the
// caller lets go on with its operation a no-op
// ([foreign-caller-survives]); it doesn't return to a goroutine of a run.
//
// The caller must be the task's goroutine, compared on every call with
// two atomic loads, so a goroutine of no run reads nothing the loop
// writes: a few nanoseconds where goid is cheap (amd64 and arm64), about
// 2µs and a process-wide lock elsewhere (the purego build, 386), where
// simulations run slower for it. And the task must still be in the
// running state.
//
//go:norace
func (s *Scheduler) Current() *Task {
	raceOff()          // race detection: the kit's sync hidden (nothing without it)
	if s.over.Load() { // the run is over: a goroutine of it stops here
		if t := CurrentTask(); t != nil && t.s == s {
			s.halt(t)
		}
	}
	// Every call, on every platform: a caller passed as the holder would
	// park the holder's task from its own goroutine and take its wake-up
	// ([foreign-caller-survives]).
	t := s.running.Load()
	if t == nil || t.goidShared.Load() != goid.Cheap() {
		s.stranger()
		raceOn()
		return nil
	}
	if s.hooking {
		s.raise(&MisuseError{msg: hookMisuse, Stack: callerStack()})
	}
	if t.killed {
		t.end()
	}
	if t.state != running {
		// Our caller is the task, but another goroutine made an operation
		// on its behalf earlier in this step.
		s.raise(&MisuseError{msg: "a World operation was made on behalf of " + t.Name + " by another goroutine earlier in its step", Stack: callerStack()})
	}
	r := t
	raceOn()
	return r
}

const hookMisuse = "a crash hook (OnCrash: a component's ProcessGone, Crash) made a World operation that waits or yields: a hook may only release state (non-blocking channel operations, Cond.Broadcast)"

// loopOrCaller reports whether the calling goroutine is the run's loop, or
// the goroutine that called Run (the test's own, during or after it).
func (s *Scheduler) loopOrCaller() bool {
	g := goid.Cheap()
	return g == s.loopGoid.Load() || g == s.callerGoid.Load()
}

// stranger reports a World operation of this run made by a goroutine that
// isn't the task holding its baton, and returns only to a goroutine of no
// run:
//   - the loop (an invariant or another callback between steps, or the
//     test's own goroutine after Run) panics with the failure;
//   - a task of another run (an object of this run kept in a package-level
//     variable or a sync.Once cache) fails its own run, not this one, and
//     halts ([misuse-reported]);
//   - a goroutine of this run that doesn't hold the baton fails the run
//     and stops;
//   - any other goroutine (raw, a finalizer, a cleanup, a C thread's
//     callback) fails this run and goes on, its operation a no-op: ending
//     it would end every later finalizer in the process, or the process
//     itself on a C thread ([foreign-caller-survives]).
func (s *Scheduler) stranger() {
	stack := callerStack()
	if s.loopOrCaller() {
		if s.hooking {
			s.raise(&MisuseError{msg: hookMisuse, Stack: stack})
		}
		s.raise(&MisuseError{msg: "an invariant (Always) or a callback run between steps (a timer, a crash hook) used the World: it may only read state, or release it without waiting", Stack: stack})
	}
	if t := CurrentTask(); t != nil {
		if t.s != s {
			t.s.raise(&MisuseError{msg: "a World object (a channel, a timer, a context, a World) of another run was used: one kept across runs in a package-level variable or a sync.Once cache? Make it per run (built in the run's setup or start function)", Stack: stack})
		}
		s.raise(&MisuseError{msg: "a World operation was made by " + t.Name + " while it didn't hold the baton", Stack: stack}) // it halts
	}
	msg := "a World operation was made from a goroutine this World didn't start (a raw go statement, a finalizer or cleanup, a C thread's callback, or the test's own goroutine?)"
	if h := s.running.Load(); h != nil {
		msg += " while " + h.Name + " was running"
	}
	s.noteForeign()
	s.Fail(&MisuseError{msg: msg, Stack: stack})
}

// Owns reports whether the calling goroutine may change or read the
// run's state directly (At, Spawn, a timer's Stop; a clock, a stream, a
// channel's length), without Current: the task
// holding the baton, the loop (a callback), or, while the run isn't
// running (setup before Run, the test after it), a goroutine of no other
// run. For any other caller it reports the misuse (stranger) and returns
// false, and the caller makes its operation a no-op. It reads nothing the
// run's goroutines write but atomics, so another run's goroutine may ask.
//
//go:norace
func (s *Scheduler) Owns() bool {
	raceOff()          // race detection: the kit's sync hidden (nothing without it)
	if s.over.Load() { // the run is over: a goroutine of it stops here
		if t := CurrentTask(); t != nil && t.s == s {
			s.halt(t)
		}
	}
	if s.HeldByCaller() || s.OnLoop() {
		r := true
		raceOn()
		return r
	}
	if !s.looping.Load() {
		if t := CurrentTask(); t == nil || t.s == s {
			r := true
			raceOn()
			return r
		}
	}
	s.stranger()
	r := false
	raceOn()
	return r
}

// Reads is Owns for a read of the run's state (a clock, a stream, a
// channel's length), with its common case, the task holding the baton
// in a live run, first ([foreign-reads-fail]).
//
//go:norace
func (s *Scheduler) Reads() bool {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	if t := s.running.Load(); t != nil && t.goidShared.Load() == goid.Cheap() && !s.over.Load() {
		r := true
		raceOn()
		return r
	}
	r := s.Owns()
	raceOn()
	return r
}

// InRun is Reads, but false too while the run isn't running: before it
// and after it any number of goroutines may ask at once, a failed run's
// leftover raw ones among them, and what only a run's own may touch is
// not theirs ([foreign-caller-survives]).
//
//go:norace
func (s *Scheduler) InRun() bool {
	if !s.Reads() {
		return false
	}
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	r := s.HeldByCaller() || s.OnLoop()
	raceOn()
	return r
}

// handOff gives the baton back to the loop (unless the run was aborted).
func (s *Scheduler) handOff(t *Task) {
	if o := &s.opts; o.BreakAt != 0 && s.steps == o.BreakAt && o.OnBreak != nil {
		o.OnBreak(true)
	}
	s.raceTaskJoin(t) // for Run's caller only
	raceOff()
	select {
	case s.handoff <- struct{}{}:
	case <-s.abort: // the watchdog stopped the run
		s.halt(t)
	}
	raceOn()
}

// halt stops, for good, a goroutine of a run that is over (stopped by the
// watchdog): it tells the loop, which may be
// waiting for it, forgets the goroutine, and blocks forever, running
// nothing more of the program, not even its defers
// ([run-owns-its-goroutines]).
//
// From a task's finish (it has forgotten itself already, and has nothing
// left to run) it returns instead, and the goroutine ends.
func (s *Scheduler) halt(t *Task) {
	ending := t == nil || t.goidShared.Load() == 0
	if !ending {
		unregister(t)
		t.goidShared.Store(0)
	}
	select {
	case s.halted <- struct{}{}:
	default:
	}
	if ending {
		return
	}
	select {}
}

// forgetParked unregisters the run's goroutines left parked for good
// (at Shutdown, or when the watchdog stopped the run), all but except
// (which halts, and unregisters, at its next World operation): they never
// run again, and while registered they would make every process-wide
// check (Active) think a simulation runs. It returns how many goroutines
// it left parked, except aside (those never started included).
func (s *Scheduler) forgetParked(except *Task) int {
	n := 0
	for _, t := range s.tasks {
		if t == except || t.state == finished {
			continue
		}
		n++
		if t.goidShared.Load() != 0 {
			unregister(t)
			t.goidShared.Store(0)
		}
	}
	return n
}

// abortRun stops the run at once (the watchdog: a step holds the baton
// too long): Run gives the holder a grace to reach its next World
// operation, where it halts, then returns.
func (s *Scheduler) abortRun() {
	s.abortOnce.Do(func() {
		s.over.Store(true)
		close(s.abort)
	})
}

// MisuseError reports a World operation made from a goroutine the World
// didn't start, or from an invariant run between steps.
type MisuseError struct {
	msg   string
	Stack string
}

func (e *MisuseError) Error() string { return e.msg + "\n" + e.Stack }

// HeldByCaller reports whether the calling goroutine is the task holding
// the baton now. Any goroutine may ask, while the run goes on: a real
// goroutine, or one of another simulation, using a primitive this
// scheduler's goroutines used (a package-level lock shared by parallel
// seeds). It compares goroutine identities (goid: a few nanoseconds on
// amd64 and arm64, runtime.Stack elsewhere).
func (s *Scheduler) HeldByCaller() bool {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	t := s.running.Load()
	r := t != nil && t.goidShared.Load() == goid.Cheap()
	raceOn()
	return r
}

// noteForeign records that a goroutine of no run used the run while it was
// on. One that comes after Run returned (a finalizer the leak check's
// collection ran) doesn't count: that run has its outcome, and is
// released.
func (s *Scheduler) noteForeign() {
	if !s.ended.Load() {
		s.foreign.Store(true)
	}
}

// Aborted reports whether the watchdog gave up on the run: its last
// goroutine may still be running.
func (s *Scheduler) Aborted() bool { return s.over.Load() }

// Live reports whether goroutines of this run may still run: some are
// alive and Run hasn't returned (an aborted run's parked goroutines stay
// alive, but never run again). Any goroutine may ask.
func (s *Scheduler) Live() bool {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	r := s.live.Load() > 0 && !s.ended.Load()
	raceOn()
	return r
}

// Misuse fails the run with msg as a misuse of the World, from the
// running task, which it ends: it returns only to a goroutine of no run
// ([foreign-caller-survives]).
func (s *Scheduler) Misuse(msg string) {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	s.raise(&MisuseError{msg: msg, Stack: callerStack()})
	raceOn()
}

// KitBugError is a failure of the kit's own invariants: a bug in
// go-dst-kit, not in the program under test.
type KitBugError struct {
	msg   string
	Stack string
}

func (e *KitBugError) Error() string {
	return "go-dst-kit bug (not your program's; please report it): " + e.msg
}

// KitBug fails the run with a KitBugError, without stopping the caller:
// the kit's code that found it finishes what it was doing.
func (s *Scheduler) KitBug(msg string) {
	s.Fail(&KitBugError{msg: msg, Stack: callerStack()})
}

// raise is how every failure the run's own code causes ends that code:
// it fails the run with err, then stops the caller. On the loop goroutine
// (a callback between steps) it panics with err, which the loop's guard
// (callback) recovers: the loop goes on to stop the run, and Run returns
// ([callbacks-fail-the-run]). The task holding the baton hands it back
// and stops there for good, running none of its defers
// ([killed-runs-no-defers]): the run stops at the next step and Shutdown
// parks the rest. Another goroutine of a run (one without the baton)
// halts for good the same way. To a goroutine of no run (raw, a
// finalizer or cleanup, a C thread's callback) it returns: ending it
// would end every later finalizer in the process, or the process itself
// on a C thread ([foreign-caller-survives]). The kit never ends a
// goroutine with runtime.Goexit on its own (EndGoroutine is the
// program's).
func (s *Scheduler) raise(err error) {
	s.Fail(err)
	if s.loopOrCaller() {
		panic(err)
	}
	t := CurrentTask()
	if t == nil {
		s.noteForeign()
		return
	}
	if t.s.running.Load() == t {
		t.end()
	}
	t.s.halt(t)
}

// loopFailure reports whether a value a callback panicked with is a
// failure raise already recorded.
func loopFailure(r any) bool {
	switch r.(type) {
	case *MisuseError, *EscapeError, loopExit:
		return true
	}
	return false
}

// callback runs fn on the loop goroutine, between steps, guarded: a panic
// in it, or a failure it raised, fails the run instead of escaping Run
// ([callbacks-fail-the-run]). what names it in a PanicError.
// what "" is a timer callback, named by when it ran only if it panics:
// building the name costs two allocations, on every timer.
//
//go:norace
func (s *Scheduler) callback(what string, owner Inc, fn func()) {
	s.cbOwner = owner
	at := s.now
	defer func() { s.callbackEnd(recover(), what, at) }()
	fn()
}

// callbackEnd is callback's deferred half: the panic fn raised, if any,
// fails the run. (A function of its own, go:norace: race detection runs
// callbacks on two goroutines, the loop and a device timer's, and a deferred
// closure's accesses to the scheduler's state would be instrumented.)
//
//go:norace
func (s *Scheduler) callbackEnd(r any, what string, at time.Duration) {
	s.cbOwner = Inc{}
	if r != nil {
		if what == "" {
			what = fmt.Sprintf("a timer callback at t=%v", at)
		}
		if !loopFailure(r) {
			s.Fail(&PanicError{Task: what, Value: r, Stack: userStack()})
		}
	}
}

// EscapeError reports code that did what the real system can't: a
// goroutine started outside the World waiting on a simulated context, or
// a dead process's handle used (sim.Env.Misuse). A hard failure.
type EscapeError struct {
	msg   string
	Stack string
}

func (e *EscapeError) Error() string { return e.msg + "\n" + e.Stack }

// Escape fails the run with an EscapeError and ends the calling task
// (raise: a goroutine of no run goes on), unless the run is over (Run
// returned: the test after the run), where it returns. Any goroutine may
// call it.
//
// It doesn't abort: the run stops at the next handoff, which a task
// caller makes as it ends, and the task holding the baton (when the
// caller is foreign) at its next World operation. Aborting would let the
// loop clear its state under a task still running.
func (s *Scheduler) Escape(msg string) {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	if !s.Live() {
		raceOn()
		return
	}
	s.raise(&EscapeError{msg: msg, Stack: callerStack()})
	raceOn()
}

// InTask reports whether a task holds the baton (false inside timer
// callbacks).
func (s *Scheduler) InTask() bool { return s.cur != nil }

// Running is the task holding the baton (nil between steps). Only the
// scheduler's own goroutines may ask.
func (s *Scheduler) Running() *Task { return s.cur }

// LockKind says what a lock acquisition takes: a Mutex, an RWMutex's
// write lock, or its read lock.
type LockKind int

const (
	LockPlain LockKind = iota // a dst.Mutex
	LockWrite                 // an RWMutex's write lock
	LockRead                  // an RWMutex's read lock
)

// LockObserver watches the locks simulated goroutines take and release,
// for lock-order detection (internal/lockdep is its one user). Set with
// SetLockObserver while the option is on; nil: no observing, and the
// Observe methods below are one nil check.
//
// A lock is known to the observer by its LockID's number in the run
// (the id ObserveLock/ObserveUnlock hand it), never by the lock itself:
// the detector's bookkeeping must not keep a locked object alive past
// its use (a per-request object's mutex would otherwise live for the
// whole run).
//
// Determinism: an observer runs on the scheduler's goroutine, within the
// step that took or released the lock. The seed's schedule is the
// observer's to keep: it must not draw (Rand, a choice, a fault point),
// log, trace, yield, or touch the run's queues and events -- bookkeeping
// only, so the same seed runs the same with an observer set as without.
type LockObserver interface {
	// Acquire reports a lock t has just taken, by its id in this run
	// (a LockID's number): kind says which, tried whether it was a
	// TryLock that succeeded (it adds no edge into the lock: it could
	// not have blocked).
	Acquire(t *Task, id uint64, kind LockKind, tried bool)
	// Release reports an unlock of the lock id, by t: who may be no task
	// (a callback between steps) and not the holder's goroutine (Go lets
	// another goroutine unlock it).
	Release(t *Task, id uint64)
	// TaskEnd reports t's goroutine ending: it may hold locks (another
	// goroutine may release them), and its bookkeeping goes with it.
	TaskEnd(t *Task)
	// MachineCrashed reports m's crash or kill (its Exit too): its
	// goroutines run no more defers, so what they held is gone with them.
	MachineCrashed(m *Machine)
}

// SetLockObserver sets the run's lock observer, before the run's
// machines are made (each machine's crash hook goes on as it's made).
// The observer must keep the seed's schedule (LockObserver's doc).
func (s *Scheduler) SetLockObserver(o LockObserver) { s.lockObs = o }

// ObserveLock reports that the running task (nil between steps) has
// just taken the lock lid: kind says which, tried whether it was a
// TryLock that succeeded. dst's lock primitives call it after the
// acquisition, in the simulated path only, and never for a callback
// between steps. It numbers the lock in this run the first time it is
// met (LockID.get), and is a no-op without an observer.
func (s *Scheduler) ObserveLock(lid *LockID, kind LockKind, tried bool) {
	if s.lockObs != nil {
		s.lockObs.Acquire(s.cur, lid.get(s), kind, tried)
	}
}

// ObserveUnlock reports an unlock of the lock lid by the running task
// (nil between steps: a callback, or a goroutine of no run). dst's lock
// primitives call it after the double-unlock check, whether or not the
// caller is the holder. A lock this run has not numbered at an
// acquisition has no holds of its own to release (a release never
// numbers), and is not reported. A no-op without an observer.
func (s *Scheduler) ObserveUnlock(lid *LockID) {
	if s.lockObs != nil {
		if v := lid.v.Load(); v>>32 == uint64(s.serial) {
			s.lockObs.Release(s.cur, v)
		}
	}
}

// CallbackMachine is the machine whose callback the loop is running (a
// timer it set, its context's deadline), or nil for the simulation's own
// callbacks. Only the loop goroutine may ask.
func (s *Scheduler) CallbackMachine() *Machine { return s.cbOwner.m }

// Park hands the baton back until Ready(t) is called. why describes the
// wait, for deadlock reports.
//
//go:norace
func (s *Scheduler) Park(why string) {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	t := s.Current()
	if t == nil {
		raceOn()
		return // a goroutine of no run ([foreign-caller-survives])
	}
	t.state = parked
	t.blocked = why
	t.yields = 0
	if t == s.pass.exact {
		s.pass.parked = s.steps
	}
	if s.opts.RecordSteps {
		r := s.recOf(t)
		r.waitOn = ""
		switch {
		case r.parkKey != "": // ParkOn's key
			r.waitOn, r.parkKey = r.parkKey, ""
		case r.objStep == s.steps: // the YieldOn of this step named it
			r.waitOn = r.obj
		}
	}
	s.noteSite(t)
	s.handOff(t)
	t.awaitBaton()
	t.blocked = ""
	if t.killed {
		t.end()
	}
	raceOn()
}

// spinReads is how often a task may read atomic variables, with
// nothing else happening, before AtomicPoint parks it as spinning;
// spinLimit is how many times in a row only such spinners may be woken
// before the run is a livelock.
const (
	spinReads = 64
	spinLimit = 30_000
)

// AtomicPoint is the scheduling point before an atomic operation (dst's
// typed atomics) by the task holding the baton;
// write says it writes (a compare-and-swap reads, and reports a write
// with AtomicWrote). The caller is a task of this run (dst calls it only
// for one: from the loop or a goroutine of no run an atomic operation is
// a plain one, [atomic-plain-off-task]); Current's rules apply to it (a
// goroutine of a run that is over halts here). In a crash hook it
// returns at once.
//
// Another task may run first, as at Yield ([atomic-is-a-scheduling-
// point]), unless no other task is runnable: then nothing could run in
// between, and the task goes on without a step ([atomic-skip-when-
// alone]). A task that reads atomics spinReads times
// with nothing else happening (the epoch unmoved) is spinning: it parks
// until another task takes a step or a timer fires, so time advances
// under a spin-wait; when nothing else can happen it goes on instead of
// a deadlock ([atomic-spin-progresses]).
//
//go:norace
func (s *Scheduler) AtomicPoint(write bool) {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	if s.hooking {
		raceOn()
		return // a crash hook's: it only releases state
	}
	t := s.Current()
	if t == nil {
		raceOn()
		return
	}
	if write {
		t.spinEpoch, t.rounds = 0, 0 // progress: its next read starts a count
	} else {
		// Of any variable: their addresses may not decide, as one on the
		// goroutine's stack moves when the collector shrinks it.
		if t.spinEpoch != s.epoch {
			t.spinEpoch, t.spinN = s.epoch, 0
		}
		if t.spinN++; t.spinN >= spinReads {
			t.spinN = 0
			s.spin(t)
			raceOn()
			return
		}
	}
	if len(s.runnable) == 0 && !s.interrupts() {
		raceOn()
		return // no one else could run first ([atomic-skip-when-alone])
	}
	s.atomicStep = true
	t.state = runnable
	s.runnable = append(s.runnable, t)
	s.noteSite(t)
	s.handOff(t)
	t.awaitBaton()
	if t.killed {
		t.end()
	}
	raceOn()
}

// AtomicWrote tells the scheduler that the task holding the baton wrote
// with an atomic operation whose AtomicPoint said it only reads (a
// compare-and-swap that swapped): it isn't spinning.
func (s *Scheduler) AtomicWrote() {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	if t := s.cur; t != nil && s.HeldByCaller() {
		t.spinEpoch, t.rounds = 0, 0
	}
	raceOn()
}

// Yield is a scheduling point: the current task stays runnable, but the
// seed may run another first. It reports whether the caller is the run's
// task: false only to a goroutine of no run, whose operation (the one
// the Yield begins) must then do nothing ([foreign-caller-survives]).
// YieldOn is Yield at an operation on an object (a lock, a channel)
// whose ObjID is id, kind naming its type: in a run that records its
// steps, the step's record names the object, numbered in the order the
// run first met it, so two runs that took the same code's locks on
// different objects (a map's order) differ at that step. Other runs
// only Yield.
//
//go:norace
func (s *Scheduler) YieldOn(kind string, id *ObjID) bool {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	name := ""
	if s.opts.RecordSteps && s.Current() != nil {
		v := id.v.Load()
		if v>>32 != uint64(s.serial) { // first met in this run
			s.objs++
			v = uint64(s.serial)<<32 | uint64(s.objs)
			id.v.Store(v)
		}
		name = kind + "#" + strconv.FormatUint(v&(1<<32-1), 10)
		s.pendingOn = name
	}
	r := s.Yield()
	if s.opts.RecordSteps && s.cur != nil { // back with the baton: the object this step works on
		r := s.recOf(s.cur)
		r.obj, r.objStep = name, s.steps
	}
	raceOn()
	return r
}

// ObjID is an object's number in the run that records its steps
// (YieldOn): kept in the object, so it lives and dies with it, and a run
// numbers what it meets in the order it meets it.
type ObjID struct{ v atomic.Uint64 }

// serials numbers schedulers, for ObjID and LockID: an object's number is its run's.
var serials atomic.Uint32

// LockID is a lock's number in the run its scheduler observes (a
// LockObserver's input): kept in the lock, so the detector's
// bookkeeping keys on the number, never on the lock, and nothing it
// keeps holds a lock object alive past its use. The number is the run's:
// a lock met in another run (a package-level lock shared between runs)
// keeps its old number until this run's first acquisition renumbers it.
type LockID struct{ v atomic.Uint64 }

// get returns the lock's number in s, numbering it on first observation
// (0-based, in the order the run first meets them).
func (id *LockID) get(s *Scheduler) uint64 {
	v := id.v.Load()
	if v>>32 != uint64(s.serial) { // not numbered in this run
		v = uint64(s.serial)<<32 | uint64(s.locks)
		s.locks++
		id.v.Store(v)
	}
	return v
}

//go:norace
func (s *Scheduler) Yield() bool {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	t := s.Current()
	if t == nil {
		r := false
		raceOn()
		return r
	}
	t.state = runnable
	s.runnable = append(s.runnable, t)
	s.noteSite(t)
	s.handOff(t)
	t.awaitBaton()
	if t.killed {
		t.end()
	}
	r := true
	raceOn()
	return r
}

// YieldToOthers is World.Yield: the current task waits until another task
// has taken a step (one that didn't end in YieldToOthers) or a timer has
// fired, then becomes runnable again. A loop spinning on it therefore
// lets the task it waits for run, lets time advance while that task
// sleeps, and, when nothing else can ever happen, is a deadlock rather
// than a loop that never ends.
//
//go:norace
func (s *Scheduler) YieldToOthers() {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	t := s.Current()
	if t == nil {
		raceOn()
		return
	}
	t.state = parked
	t.blocked = "Yield (spinning: waiting for another goroutine to make progress)"
	if s.opts.RecordSteps {
		s.recOf(t).waitOn = "" // a spin waits on no object: not its last Park's ([wake-names-its-object])
	}
	s.spinners = append(s.spinners, t)
	s.spinStep = true
	s.noteSite(t)
	s.handOff(t)
	t.awaitBaton()
	t.blocked = ""
	if t.killed {
		t.end()
	}
	raceOn()
}

// wakeSpinners makes every task waiting in YieldToOthers runnable.
//
//go:norace
func (s *Scheduler) wakeSpinners() {
	if len(s.spinners) == 0 {
		return
	}
	if s.opts.RecordSteps {
		s.rec().waking = "spinner"
	}
	for _, t := range s.spinners {
		t.softSpin = false
		s.Ready(t)
	}
	if s.opts.RecordSteps {
		s.rec().waking = ""
	}
	s.spinners = s.spinners[:0]
}

// Ready makes a parked task runnable. It does nothing for a task that isn't
// parked, is killed, or whose machine is dead.
//
//go:norace
func (s *Scheduler) Ready(t *Task) {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	if t.state != parked || t.killed || t.Machine.dead {
		raceOn()
		return
	}
	t.state = runnable
	s.runnable = append(s.runnable, t)
	s.noteWoke("", t)
	raceOn()
}

// noteWoke records, in a run that records its steps, that t became
// runnable (started, with how "+"): the next step's record carries what
// the steps and callbacks before it woke, in order, so a different order
// (a map ranged over, waking goroutines) shows where it happens, not
// where its effect is seen.
func (s *Scheduler) noteWoke(how string, t *Task) {
	if s.opts.RecordSteps {
		s.woke = append(s.woke, how+t.String())
		r := s.recOf(t)
		w := Wake{Step: s.steps, How: "callback", Via: r.waitOn}
		switch {
		case how == "+":
			w.How, w.Via = "spawn", ""
			if t.Parent != nil {
				w.By = t.Parent.String()
			}
		case s.cur != nil:
			w.How, w.By = "task", s.cur.String()
		case t.blocked == sleeping:
			w.How, w.Via, w.ArmedAt = "timer", "", r.armed
		case s.rec().waking != "":
			w.How = s.rec().waking
		}
		if w.How == "callback" && s.cbOwner.m != nil {
			w.Owner = s.cbOwner.m.Name
		}
		if p := s.rec().passing; p != nil && how != "+" {
			// A wake-up a crash handed on: its waker is the one that woke
			// the killed task (the Unlock), not the killer.
			w = *p
			if r.waitOn != "" {
				w.Via = r.waitOn
			}
		}
		r.woken = w
		rs := s.rec()
		rs.wokeHow = append(rs.wokeHow, WakeLetter(w.How))
	}
}

// WakeLetter is a Wake's How as StepRecord.WokeHow writes it: 't' task,
// '+' spawn, 'z' timer (its own Sleep's), 'y' spinner, 'c' callback.
func WakeLetter(how string) byte {
	switch how {
	case "task":
		return 't'
	case "spawn":
		return '+'
	case "timer":
		return 'z'
	case "spinner":
		return 'y'
	}
	return 'c'
}

// Woken is how the task last became runnable, when the run records
// its steps (else the zero Wake).
func (t *Task) Woken() Wake {
	if !t.s.opts.RecordSteps {
		return Wake{}
	}
	return t.s.recOf(t).woken
}

// Runnable reports whether the task is woken and waits for its step.
func (t *Task) Runnable() bool { return t.state == runnable }

// WaitingOn is the object the task is parked on, when the run records
// its steps and the wait named one ("chan#7"), else "".
func (t *Task) WaitingOn() string {
	if !t.s.opts.RecordSteps {
		return ""
	}
	return t.s.recOf(t).waitOn
}

// ParkOn parks the current task on a wait queue keyed by key (usually a
// pointer to a mutex or wait group).
//
//go:norace
func (s *Scheduler) ParkOn(key any, why string) {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	t := s.Current()
	if t == nil {
		raceOn()
		return
	}
	s.setQueue(key, append(s.queueOf(key), t))
	if s.opts.RecordSteps {
		s.recOf(t).parkKey = s.nameKey(key)
	}
	s.Park(why)
	raceOn()
}

// nameKey is the name a wait on key shows in a run that records its steps:
// the key's type and its number among that type's keys the run has
// waited on ("dst.Cond#3"), or its alias (NameObj).
//
//go:norace
func (s *Scheduler) nameKey(key any) string {
	rs := s.rec()
	if n, ok := rs.named[key]; ok {
		return n
	}
	kind := strings.TrimPrefix(fmt.Sprintf("%T", key), "*")
	if k, ok := rs.alias[key]; ok {
		kind = k
	}
	if rs.named == nil {
		rs.named, rs.count = map[any]string{}, map[string]int{}
	}
	rs.count[kind]++
	n := kind + "#" + strconv.Itoa(rs.count[kind])
	rs.named[key] = n
	return n
}

// NameObj makes the waits on key (a lock, a Cond) show as kind in a run
// that records its steps ("dst.Once#2" for the mutex inside a Once). It
// does nothing in any other run.
//
//go:norace
func (s *Scheduler) NameObj(key any, kind string) {
	if !s.opts.RecordSteps {
		return
	}
	raceOff()
	rs := s.rec()
	if rs.alias == nil {
		rs.alias = map[any]string{}
	}
	rs.alias[key] = kind
	raceOn()
}

// ParkOnLock is ParkOn for a wait on a lock: if the run deadlocks while
// the task waits there, heldBy(key, s) is asked whether a goroutine of
// another run holds the lock (a message, else ""), and if one does the
// run fails as misuse with that message, not as a deadlock
// ([shared-lock-is-misuse]). heldBy is a plain function, not a
// closure, so a wait allocates nothing more.
//
//go:norace
func (s *Scheduler) ParkOnLock(key any, why string, heldBy func(key any, s *Scheduler) string) {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	t := s.Current()
	if t == nil {
		raceOn()
		return
	}
	t.heldBy, t.parkKey = heldBy, key
	s.setQueue(key, append(s.queueOf(key), t))
	if s.opts.RecordSteps {
		if r := s.recOf(t); r.objStep == s.steps { // the YieldOn's number, under the key's alias
			if k, ok := s.rec().alias[key]; ok {
				_, num, _ := strings.Cut(r.obj, "#")
				r.parkKey = k + "#" + num
			}
		}
	}
	s.Park(why)
	t.heldBy, t.parkKey = nil, nil
	raceOn()
}

// WakeOne readies the longest-waiting live task parked on key.
//
//go:norace
func (s *Scheduler) WakeOne(key any) bool {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	q := s.queueOf(key)
	for len(q) > 0 {
		t := q[0]
		q = q[1:]
		if t.state == parked && !t.killed && !t.Machine.dead {
			s.setQueue(key, q)
			s.Ready(t)
			t.wokenBy = key // until it runs: a kill before then passes it on
			r := true
			raceOn()
			return r
		}
	}
	s.setQueue(key, q)
	r := false
	raceOn()
	return r
}

// queueOf is the tasks parked on key, in order.
//
//go:norace
func (s *Scheduler) queueOf(key any) []*Task {
	if raceSim {
		return s.raceQueueOf(key)
	}
	return s.queues[key]
}

// WakeAll readies every task parked on key.
//
//go:norace
func (s *Scheduler) WakeAll(key any) {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	for s.WakeOne(key) {
	}
	raceOn()
}

//go:norace
func (s *Scheduler) setQueue(key any, q []*Task) {
	if raceSim {
		s.raceSetQueue(key, q)
		return
	}
	if len(q) == 0 {
		delete(s.queues, key)
	} else {
		s.queues[key] = q
	}
}

// Timer is a pending callback.
type Timer struct{ e *event }

// Stop cancels the callback. It reports whether it was still pending.
func (t Timer) Stop() bool {
	if t.e == nil || t.e.fn == nil && t.e.f == nil {
		return false
	}
	t.e.fn, t.e.f = nil, nil
	return true
}

// At runs fn on the scheduler (not in a task) at virtual time when. fn may
// ready tasks and use the non-blocking channel operations, nothing else.
//
//go:norace
func (s *Scheduler) At(when time.Duration, fn func()) Timer {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	r := s.AtFor(Inc{}, when, fn)
	raceOn()
	return r
}

// AtFor is At for a callback incarnation i set (a timer of its, a
// deadline of its contexts): if i has died by then, fn doesn't run and the
// clock doesn't move to it ([dead-runs-nothing]).
//
//go:norace
func (s *Scheduler) AtFor(i Inc, when time.Duration, fn func()) Timer {
	return s.AtLine(0, i, when, fn)
}

// AtLine is AtFor for an event of a line (NewLine): it keeps its place
// among the line's ([same-instant-any-order]). Line 0 is none.
//
//go:norace
func (s *Scheduler) AtLine(line uint64, i Inc, when time.Duration, fn func()) Timer {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	if !s.Owns() {
		r := Timer{} // never fires
		raceOn()
		return r
	}
	if when < s.now {
		when = s.now
	}
	s.seq++
	e := &event{at: when, tie: s.tie(line, when, s.seq), seq: s.seq, fn: fn, owner: i}
	heap.Push(&s.events, e)
	r := Timer{e}
	raceOn()
	return r
}

// AtGo is AtFor for a callback that runs code other than the kit's own
// bookkeeping: the context package's (a deadline's cancel), a harness's,
// the program's. Under race detection it runs as Go runs a
// time.AfterFunc callback, on a goroutine of its own ordered after its
// arming and before nothing (fireGo), so the loop never takes the clock
// of a task whose sync that code shares (rule L,
// [race-loop-no-task-clock]). Without race detection it is AtFor.
func (s *Scheduler) AtGo(i Inc, when time.Duration, fn func()) Timer {
	if raceSim {
		return s.DevAfter(0, i, when, fn)
	}
	return s.AtFor(i, when, fn)
}

// A Firer is a timer callback held as a value (a pointer whose type has
// Fire), not a closure: AtFire costs no allocation for it, where At and
// AtFor cost one for each closure. Fire runs as At's fn does.
type Firer interface{ Fire() }

// AtFire is AtFor with the callback f.Fire.
//
//go:norace
func (s *Scheduler) AtFire(i Inc, when time.Duration, f Firer) Timer { return s.atFire(0, i, when, f) }

//go:norace
func (s *Scheduler) atFire(line uint64, i Inc, when time.Duration, f Firer) Timer {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	if !s.Owns() {
		r := Timer{} // never fires
		raceOn()
		return r
	}
	if when < s.now {
		when = s.now
	}
	s.seq++
	e := &event{at: when, tie: s.tie(line, when, s.seq), seq: s.seq, f: f, owner: i}
	heap.Push(&s.events, e)
	r := Timer{e}
	raceOn()
	return r
}

// sleepWake is a sleeping task's wake-up, as a Firer.
type sleepWake Task

//go:norace
func (w *sleepWake) Fire() { t := (*Task)(w); t.s.Ready(t) }

// Sleep parks the current task for d of virtual time.
//
//go:norace
func (s *Scheduler) Sleep(d time.Duration) {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	t := s.Current()
	if t == nil {
		raceOn()
		return
	}
	if d <= 0 {
		s.Yield()
		raceOn()
		return
	}
	t.sleepTimer = s.AtFire(t.Machine.Inc(), SatAdd(s.now, d), (*sleepWake)(t))
	t.sleepUntil = SatAdd(s.now, d)
	if s.opts.RecordSteps {
		s.recOf(t).armed = s.steps
	}
	s.Park(sleeping)
	raceOn()
}

// Work keeps the current task busy for d of true time in which its
// machine isn't paused: a paused process gets no work done.
//
//go:norace
func (s *Scheduler) Work(name string, d time.Duration) {
	t := s.Current()
	if t == nil {
		return
	}
	t.work = name
	defer func() { t.work = "" }()
	for d > 0 {
		from := s.now
		s.Sleep(d)
		d -= s.now - from
		// It runs, so each pause since from has ended.
		for i := len(t.Machine.pause) - 1; i >= 0 && t.Machine.pause[i].From >= from; i-- {
			d += t.Machine.pause[i].To - t.Machine.pause[i].From
		}
	}
}

// Interrupt ends t's Sleep now, if t is sleeping: its Sleep returns
// early. Anything else t is blocked on, it leaves alone.
func (s *Scheduler) Interrupt(t *Task) {
	raceOff() // race detection: the kit's sync hidden (nothing without it)
	if t.state != parked || t.blocked != sleeping {
		raceOn()
		return
	}
	t.sleepTimer.Stop()
	s.Ready(t)
	raceOn()
}

// Crash kills every task of m: they never run again, their deferred
// functions don't run (a process that loses power runs no defers), and
// the machine's OnCrash hooks run. If the current task is on m, Crash
// doesn't return.
func (s *Scheduler) Crash(m *Machine) { s.crash(m, false) }

// Kill is Crash for the process alone (kill -9, a panic, the OOM killer):
// its tasks die the same way, and the crash hooks run with m.Killed() true
// (the disk keeps what was written, unsynced or not).
func (s *Scheduler) Kill(m *Machine) { s.crash(m, true) }

//go:norace
func (s *Scheduler) crash(m *Machine, kill bool) {
	if m.dead {
		return
	}
	m.dead, m.killed = true, kill
	m.sigs, m.onDrain = nil, nil
	m.down = open(m.down, s.now)
	if m.paused { // a crash ends a pause (and Restart starts unpaused)
		m.paused = false
		s.pausedN--
		closeLast(m.pause, s.now)
	}
	if kill {
		s.Logf("kill %s (its host stays up)", m.Name)
		s.Trace(0x4b11, uint64(m.ID))
	} else {
		s.Logf("crash %s", m.Name)
		s.Trace(0xc7a5, uint64(m.ID))
	}
	type passed struct {
		key  any
		wake Wake // how the killed task was woken (a run that records its steps)
	}
	var passOn []passed // wake-ups handed to m's tasks that they won't take
	s.runnable = slices.DeleteFunc(s.runnable, func(t *Task) bool {
		if t.Machine != m {
			return false
		}
		if t.wokenBy != nil {
			p := passed{key: t.wokenBy}
			if s.opts.RecordSteps {
				p.wake = s.recOf(t).woken
			}
			passOn = append(passOn, p)
			t.wokenBy = nil
		}
		return true
	})
	var rw []any // the RWMutexes m's tasks waited for that readers wait for too
	for _, t := range s.tasks {
		if t.Machine == m && t.state != finished {
			t.killed = true
			s.killedN.Add(1)
			if t.parkKey != nil && !slices.Contains(rw, t.parkKey) && s.rwClaimed(t.parkKey) {
				rw = append(rw, t.parkKey)
			}
		}
	}
	for _, p := range passOn { // [wakeup-survives-kill]
		if s.opts.RecordSteps && p.wake.How != "" {
			s.rec().passing = &p.wake // the waker is the original's ([wake-names-its-object])
		}
		s.WakeOne(p.key)
		if s.opts.RecordSteps {
			s.rec().passing = nil
		}
	}
	for _, key := range rw { // a dead writer's or reader's claim is gone: the others look again
		s.WakeAll(key)
	}
	s.runHooks(m.onCrash)
	if s.cur != nil && s.cur.Machine == m && s.cur.state != finished {
		// Stop here for good, running none of its defers
		// ([killed-runs-no-defers]). (A finished task is a panic killing
		// its own process: it returns to its deferred cleanup.)
		t := s.cur
		t.state = parked
		t.blocked = "crashed"
		s.handOff(t)
		t.awaitBaton()
		t.end()
	}
}

// runHooks runs crash hooks. A World operation in one that waits or
// yields is misuse ([hooks-dont-wait]): Current reports it while hooking.
func (s *Scheduler) runHooks(hooks []func()) {
	s.hooking = true
	defer func() { s.hooking = false }()
	for _, fn := range hooks {
		fn()
	}
}

// Restart brings a crashed machine back with no tasks; the caller starts
// its new ones.
func (s *Scheduler) Restart(m *Machine) {
	if !m.dead {
		return
	}
	m.dead = false
	closeLast(m.down, s.now)
	m.Incarnation++
	raceRestarted(m)
	s.Logf("restart %s (incarnation %d)", m.Name, m.Incarnation)
	s.Trace(0x2e57, uint64(m.ID))
}

// Pause stops a machine without crashing it (SIGSTOP, a long GC pause, a
// VM stall): its goroutines don't run until Resume, so its timers fire
// late, while its clock, its disk and the network carry on (data sent to
// it waits in its socket buffers).
func (s *Scheduler) Pause(m *Machine) {
	if m.dead || m.paused {
		return
	}
	m.paused = true
	s.pausedN++
	m.pause = open(m.pause, s.now)
	s.Logf("pause %s", m.Name)
	s.Trace(0x9a05e, uint64(m.ID))
}

// Resume lets a paused machine run again.
func (s *Scheduler) Resume(m *Machine) {
	if !m.paused {
		return
	}
	m.paused = false
	s.pausedN--
	closeLast(m.pause, s.now)
	s.Logf("resume %s", m.Name)
	s.Trace(0x7e50e, uint64(m.ID))
}

// Run runs tasks until done reports true, a task fails, or the run
// deadlocks. done is checked between steps.
//
// The loop runs on a goroutine of its own, which Run waits for: a
// callback between steps (an Always check) that ends
// its goroutine with runtime.Goexit (t.FailNow on the test's
// *testing.T) ends that one, and Run reports it as a failure of the run
// and returns, rather than hanging or ending the caller's goroutine
// ([loop-goexit-no-hang]). A panic that escapes the loop goes on in the
// caller, as it did when the loop ran there, as a *LoopPanic that keeps
// the loop's stack.
func (s *Scheduler) Run(done func() bool) error {
	var (
		err      error
		returned bool
		panicked any
	)
	s.callerGoid.Store(goid.Cheap())
	ended := make(chan struct{})
	go func() {
		raceDepthReset()
		defer close(ended)
		defer s.raceLoopWake() // its last clock, for the caller
		defer func() {
			if r := recover(); r != nil {
				panicked = &LoopPanic{Value: r, Stack: string(debug.Stack())}
				return
			}
			if !returned {
				s.Fail(&MisuseError{msg: "a callback run between steps (an Always check, a State or Progress function) ended the scheduler's goroutine with runtime.Goexit: " +
					"t.FailNow, t.Fatal, t.SkipNow or a require.* on the test's own *testing.T, or a library calling runtime.Goexit. Inside a simulation, assert with h.T(check), whose failures fail the seed ([loop-goexit-no-hang])", Stack: goexitStack()})
			}
		}()
		// The loop's goroutine ends with Run: its goid may be reused by any
		// goroutine after, which must not pass for this run's loop.
		defer s.loopGoid.Store(0)
		err = s.loop(done)
		returned = true
	}()
	<-ended
	s.raceRunJoined()
	if panicked != nil {
		panic(panicked) // a *LoopPanic: the value, with the loop's stack
	}
	if !returned {
		s.cur = nil // between steps: no task holds the baton; Shutdown parks them all
		return s.Err()
	}
	return err
}

// LoopPanic is a panic that escaped Run's loop, raised again in the
// goroutine that called Run: the value, and the loop goroutine's stack
// where it panicked (the caller's own says only that Run re-raised it).
type LoopPanic struct {
	Value any
	Stack string
}

func (p *LoopPanic) Error() string {
	return fmt.Sprintf("%v\n\n[the scheduler's loop, where it panicked]\n%s", p.Value, p.Stack)
}

// Unwrap is the value when it is an error.
func (p *LoopPanic) Unwrap() error {
	err, _ := p.Value.(error)
	return err
}

// loop is Run's loop, on its own goroutine.
//
//go:norace
func (s *Scheduler) loop(done func() bool) error {
	stopWatch, watched := make(chan struct{}), make(chan struct{})
	defer func() {
		close(stopWatch)
		<-watched // nothing of the run is read once Run returns ([run-outlives-watcher])
	}()
	// The shared labelled-profile sampler runs while this run's watcher
	// may want samples; it stops when the last run's watcher is gone.
	deregister := samplerRegister()
	defer deregister()
	defer s.ended.Store(true) // Live: none of its goroutines runs again
	s.raceWatchGoing()
	go func() {
		s.raceWatchFirst()
		defer close(watched)
		s.watch(stopWatch)
	}()
	g := goid.Cheap()
	s.loopGoid.Store(g)
	s.looping.Store(true)
	defer s.looping.Store(false)
	enterLoop(g, s)
	defer leaveLoop(g)
	racePlantRun()
	for !s.failed() && !done() {
		if s.opts.MaxSteps > 0 && s.steps >= s.opts.MaxSteps {
			s.Fail(&LimitError{fmt.Sprintf("the run didn't finish within %d steps (t=%v); busiest: %s", s.opts.MaxSteps, s.now, s.busiest())})
			break
		}
		if s.forked < len(s.opts.Forks) {
			if f := s.opts.Forks[s.forked]; s.forkNow || (f.Marker == "" && s.steps >= f.Step) {
				s.callback("the fork hook (OnFork)", Inc{}, func() { s.fork(f.Seed) })
			}
		}
		var t *Task
		if !s.eventFirst() {
			t = s.pick()
		}
		if t != nil {
			t.wokenBy = nil // it takes its wake-up now
			s.instant = 0
			s.Trace(uint64(t.ID))
			s.steps++
			t.steps++
			if s.opts.Pairs || s.opts.RecordSteps {
				if t.site == 0 {
					t.site = startSite(t.Name)
				}
			}
			if s.opts.Pairs && !t.internal() {
				if p := pairKey(s.lastSite, t.site); s.pairs[p] == 0 {
					s.pairs[p] = s.steps
				}
			}
			if s.opts.RecordSteps {
				rs := s.rec()
				s.stepLog = append(s.stepLog, StepRecord{Hash: s.hash, Now: s.now, Task: t.String(), Resume: t.site, Handoff: s.lastSite, Streams: s.streamsHash(), Woke: slices.Clone(s.woke), WokeHow: string(rs.wokeHow), On: s.lastOn, Runnable: s.runnableNow})
				s.runnableNow = nil
				s.woke = s.woke[:0]
				rs.wokeHow = rs.wokeHow[:0]
				if rs.atStep == s.steps { // [at-stops-between-steps]
					if rs.onAt != nil {
						s.callback("the capture at -dst.at", Inc{}, func() { rs.onAt(t) })
					}
					s.Fail(ErrAtStopped)
					break
				}
			}
			if s.steps%s.opts.CheckpointEvery == 0 {
				s.checks = append(s.checks, s.hash)
			}
			t.state = running
			s.cur = t
			s.stepGen.Add(1)
			s.running.Store(t)
			s.raceLoopWake()
			select {
			case t.wake <- struct{}{}:
			case <-s.abort:
				s.running.Store(nil)
				s.stopped, s.cur = true, nil
				return s.Err()
			}
			select {
			case <-s.abort:
				// The watchdog: the task still holds the baton. Run doesn't
				// return while it may run on: it gets another Watchdog to
				// reach its next World operation or handoff, where it halts
				// for good. Past that it is the reported exception (blocked
				// or busy outside the World, named by the watchdog's
				// failure), and halts whenever it gets there
				// ([run-owns-its-goroutines]). Run forgets the rest, parked
				// for good, and Shutdown has nothing left to do.
				grace := time.NewTimer(s.opts.Watchdog)
				still := (*Task)(nil) // the holder, past the grace
				select {
				case <-s.handoff: // it handed off just then: it waits for a wake never sent
				case <-s.halted:
				case <-grace.C:
					still = t
				}
				grace.Stop()
				s.parkedN = s.forgetParked(still)
				if still != nil {
					s.parkedN++
				}
				s.running.Store(nil)
				// s.cur stays: the holder may still read it, and nothing
				// orders this write after its reads.
				s.stopped = true
				return s.Err()
			case <-s.handoff:
			}
			s.running.Store(nil)
			s.cur = nil
			if t != s.lastStepper || !s.atomicStep {
				s.epoch++
			}
			if !s.spinStep {
				s.fruitless = 0
				if !s.atomicStep {
					t.rounds = 0
				}
			}
			s.lastStepper, s.atomicStep = t, false
			if !s.spinStep {
				s.wakeSpinners()
			}
			s.spinStep = false
			racePlantStep()
			s.afterStep()
			continue
		}
		if s.swapFailed { // the swap's goroutine couldn't take the step: no step is taken
			break
		}
		next := s.head()
		if !s.busy() && s.creep(next) {
			continue
		}
		if next != nil {
			e := heap.Pop(&s.events).(*event) // next
			if s.opts.MaxTime > 0 && e.at > s.opts.MaxTime {
				s.Fail(s.timeLimit())
				break
			}
			if !s.busy() {
				s.pass.quiet, s.pass.idle = e.at, s.steps
			}
			if e.at == s.now {
				s.instant++
			} else {
				s.instant = 1
			}
			if s.instant > instantLimit { // [timer-livelock-reported]
				s.Fail(&LimitError{fmt.Sprintf("timers fired %d times at t=%v with no goroutine taking a step: a timer that re-arms itself at the same instant (a ticker reset to a zero period?)", instantLimit, s.now)})
				break
			}
			s.now = e.at
			s.Trace(uint64(e.at))
			fn, f := e.fn, e.f
			e.fn, e.f = nil, nil
			if f != nil {
				fn = f.Fire
			}
			s.callback("", e.owner, fn)
			s.epoch++
			s.fruitless = 0
			s.wakeSpinners()
			s.afterStep()
			continue
		}
		s.Fail(s.deadlock())
	}
	if err := s.Err(); s.swapped < len(s.opts.Swaps) && !s.swapFailed && !errors.Is(err, ErrAtStopped) {
		s.failMu.Lock()
		s.failure = s.swapsUnreached(err) // the run's own end is in its text
		s.failMu.Unlock()
	}
	return s.Err()
}

// watch is the watchdog: it fails the run when one step has held the baton
// for opts.Watchdog of real time (its goroutine is blocked outside the
// World, or loops without a World operation). It samples every quarter of
// the limit, so it notices within 1.25 times it. A holder computing must
// also have used half the limit in CPU, or have held it watchdogBackstop
// times the limit ([watchdog-counts-cpu]).
func (s *Scheduler) watch(stop <-chan struct{}) {
	every := s.opts.Watchdog / 4
	if s.opts.StallWarn > 0 {
		every = min(every, max(s.opts.StallWarn/5, 10*time.Millisecond))
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	var gen uint64
	var since time.Time
	var first sample       // at StallWarn
	var looked, busy bool  // looked at StallWarn; looked at BusyAfter
	var cpu0 time.Duration // the process's CPU when the step was first seen
	var cpuOK bool
	var lastWD time.Time // the watchdog's last sample of this step
	for {
		select {
		case <-stop:
			return
		case now := <-tick.C:
			racePlantWatch()
			t, g := s.running.Load(), s.stepGen.Load()
			if t == nil || g != gen || g%2 == 1 { // odd: handed over, not yet taken
				gen, since, first, looked, busy = g, now, sample{}, false, false
				cpu0, cpuOK = cpuNow()
				lastWD = time.Time{}
				continue
			}
			held := now.Sub(since)
			if s.opts.StallWarn > 0 && (!looked && held >= s.opts.StallWarn || looked && !busy && first.found && !first.blocked && !first.inC && held >= s.opts.BusyAfter) {
				sm := s.sampleHolder()
				if s.running.Load() != t || s.stepGen.Load() != g {
					continue // the step ended while sampling ([sample-is-the-step])
				}
				if !looked {
					// A sample that finds nothing is not the step's: the
					// holder took the baton and the OS hasn't run it past
					// the scheduler's own resume path (a loaded machine),
					// which is the scheduler's wait, not the step's
					// ([stall-counts-from-the-baton]). Don't spend the
					// step's one look on it: look again next tick, rather
					// than give a stalled step up unsampled.
					if sm.found {
						looked, first = true, sm
					}
				} else {
					busy = true
				}
				w := Warning{Kind: "blocked", What: sm.what, Task: t.String(), Site: sm.site, Held: held, Stack: sm.stack}
				switch {
				case !sm.found:
				case sm.inC: // [in-c-is-escape]
					busy = true
					w.Kind, w.What = "in C", "C call"
					s.warn(w)
					if s.opts.StrictEscapes {
						s.Fail(&StallError{Warning: w})
					}
				case sm.blocked:
					busy = true // nothing more to learn this step
					s.warn(w)
					if s.opts.StrictEscapes {
						// The run stops at the task's next handoff, once
						// its wait ends; a wait that never ends, at the
						// watchdog (an abort is only safe then).
						s.Fail(&StallError{Warning: w})
					}
				case busy: // computing in both samples
					w.Kind, w.What = "busy", ""
					s.warn(w)
				}
			}
			if held >= s.opts.Watchdog && now.Sub(lastWD) >= s.opts.Watchdog/4 {
				lastWD = now
				sm := s.sampleHolder()
				if s.running.Load() != t || s.stepGen.Load() != g {
					continue // the step ended while sampling ([sample-is-the-step])
				}
				cpu, ok := cpuNow()
				used := cpu - cpu0
				ok = ok && cpuOK
				computing := !(sm.found && (sm.inC || sm.blocked))
				if computing && ok && used < s.opts.Watchdog/2 && held < time.Duration(watchdogBackstop)*s.opts.Watchdog {
					// Held, but hardly run: starved on a loaded machine,
					// not looping ([watchdog-counts-cpu]).
					continue
				}
				how := "probably blocked outside the World (a raw channel, sync primitive, time.Sleep, or I/O) or looping forever"
				switch {
				case sm.found && sm.inC:
					how = fmt.Sprintf("in a C call (cgo), at %s", sm.site)
				case sm.found && sm.blocked:
					how = fmt.Sprintf("blocked outside the World, in %s at %s", sm.what, sm.site)
					if sm.what == "lock or WaitGroup" && (s.killedN.Load() > 0 || parkedGoroutines.Load() > 0) {
						// [dead-lock-hinted]
						how += "; possibly a lock a dead process holds (a raw sync.Mutex in a package-level variable, which every simulated process and seed in this process shares, held by a goroutine killed or left parked: make it per process, or a dst.Mutex, which reports this)"
					}
				case sm.found && sm.kit:
					// [watchdog-names-kit-code]
					how = fmt.Sprintf("busy computing in go-dst-kit's own code, %s, not the test's: please report it", sm.site)
				case sm.found:
					how = fmt.Sprintf("busy computing, in %s (looping forever?)", sm.site)
				}
				cpuNote := "CPU not measured on this platform"
				if ok {
					cpuNote = fmt.Sprintf("%v of CPU in this process", used.Round(time.Millisecond))
				}
				s.Fail(fmt.Errorf("goroutine %s kept running for %v of real time (%s) without reaching a World operation: %s", t, held.Round(time.Millisecond), cpuNote, how))
				s.abortRun()
				return
			}
		}
	}
}

func (s *Scheduler) afterStep() {
	if s.opts.AfterStep == nil || s.failed() {
		return
	}
	s.setChecking(true)
	defer s.setChecking(false)
	if s.raceAfterStep() {
		return // race detection: on a goroutine of its own (rule L)
	}
	s.callback("an invariant (AfterStep)", Inc{}, func() {
		if err := s.opts.AfterStep(); err != nil {
			s.Fail(err)
		}
	})
}

// deadlock is the run's failure when no goroutine can run and no timer
// is pending. It is misuse instead when a goroutine waits for a lock a
// goroutine of another run holds ([shared-lock-is-misuse]): the
// checks made as it began to wait can miss such a holder (a lock knows
// the run that used it last, not the one holding it), and the deadlock
// isn't this run's.
func (s *Scheduler) deadlock() error {
	for _, t := range s.tasks {
		if t.state == parked && !t.killed && t.heldBy != nil {
			if msg := t.heldBy(t.parkKey, s); msg != "" {
				return &MisuseError{msg: fmt.Sprintf("goroutine %s waits for a lock no goroutine of this run holds: %s", t, msg)}
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "deadlock at t=%v: no goroutine can run and no timer is pending", s.now)
	for _, t := range s.tasks {
		if t.state != finished && !t.killed {
			why := t.why()
			if t.Machine.paused {
				why = "paused (never resumed)"
			}
			fmt.Fprintf(&b, "\n  %s: %s", t, why)
		}
	}
	return &DeadlockError{msg: b.String()}
}

// LimitError reports a run that went on past its time or step limit.
type LimitError struct{ msg string }

// busiest names the five tasks that ran the most steps, with their share:
// what a run past its limits was doing.
func (s *Scheduler) busiest() string {
	ts := slices.Clone(s.tasks)
	slices.SortStableFunc(ts, func(a, b *Task) int { return cmp.Compare(b.steps, a.steps) })
	var parts []string
	for _, t := range ts[:min(5, len(ts))] {
		if t.steps == 0 {
			break
		}
		parts = append(parts, fmt.Sprintf("%s %d%%", t, 100*t.steps/max(s.steps, 1)))
	}
	return strings.Join(parts, ", ")
}

func (e *LimitError) Error() string { return e.msg }

// DeadlockError reports a deadlock.
type DeadlockError struct{ msg string }

func (e *DeadlockError) Error() string { return e.msg }

// Shutdown ends the run: every goroutine of it that hasn't returned
// (blocked, crashed or killed, never started) stays parked for good and is
// never woken, so none runs its deferred functions
// ([killed-runs-no-defers]) or anything else ([nothing-leaks]), as a
// process that is killed runs none. They are forgotten (no process-wide
// check thinks a simulation still runs) and counted in Parked: their
// stacks, and whatever they reference, the run's state included, stay in
// memory until the process ends.
func (s *Scheduler) Shutdown() {
	if s.shuttingDown {
		return
	}
	s.shuttingDown = true // nothing starts any more ([dead-runs-nothing])
	if !s.stopped {       // stopped: Run counted and forgot them, the holder aside
		s.stopped = true
		for _, t := range s.tasks {
			if t.state != finished {
				t.killed = true
			}
		}
		s.parkedN = s.forgetParked(nil)
	}
	if s.parkedN > 0 {
		parkedGoroutines.Add(int64(s.parkedN))
		parkedRuns.Add(1)
	}
}

// Release lets go of what the run owns, once its Result is complete:
// the goroutines Shutdown left parked never run again, but each still
// holds its Task, so a Task that pointed at the Scheduler (and through
// it every task, timer, log and machine of the run) kept all of it alive
// until the process ended. After Release a parked goroutine's Task is a
// shell: no Scheduler, no Machine state, no timer ([released-runs-hollow]).
// A World a goroutine of no run still holds stays usable: its operations
// do nothing and its clock stands still ([late-callers-survive]).
// A run such a goroutine used while it was on is left as it is too: it
// has failed, the goroutine may be inside a device at this moment, and
// emptying the device under it would crash the process.
// A run the watchdog aborted is left as it is: the goroutine that held
// the baton may still be running, and will halt at its next World
// operation, through the Scheduler. Release reports whether it let go,
// so the caller leaves the run's devices whole too when it didn't.
func (s *Scheduler) Release() bool {
	if !s.shuttingDown || s.over.Load() || s.foreign.Load() {
		return false
	}
	for _, t := range s.tasks {
		t.s, t.sleepTimer, t.wokenBy, t.call, t.Parent = nil, Timer{}, nil, nil, nil
		if t.state == finished {
			t.Machine = nil
		}
	}
	for _, m := range s.machines {
		// It keeps the Scheduler (emptied below) and a host with no steps
		// or drift: a goroutine of no run may still read the clock
		// ([late-callers-survive]).
		m.onCrash, m.sigs, m.onDrain, m.World, m.host = nil, nil, nil, nil, releasedHost
	}
	s.tasks, s.runnable, s.cur, s.spinners, s.lastStepper, s.lastPick = nil, nil, nil, nil, nil, nil
	s.events, s.machines, s.queues, s.locals, s.streams = nil, nil, nil, nil, nil
	s.marks, s.firstAt, s.pairs, s.stepLog, s.checks, s.forkAt = nil, nil, nil, nil, nil, nil
	s.nilWorlds, s.drops, s.eligible, s.permBuf, s.woke = nil, nil, nil, nil, nil
	s.Points, s.OnPanic, s.OnFork = nil, nil, nil
	s.opts.Logf, s.opts.AfterStep, s.opts.OnBreak = nil, nil, nil // the runner's, and through them the test's state
	s.lockObs = nil                                               // the run's detection goes with it: no lock the run touched keeps the detector reachable
	s.raceRelease()
	s.running.Store(nil)
	return true
}

// releasedHost is every released machine's host: a clock that was never
// touched.
var releasedHost = &Host{}

// parkedGoroutines and parkedRuns are Parked's counts.
var parkedGoroutines, parkedRuns atomic.Int64

// Parked reports how many goroutines the runs in this process have left
// parked for good at their end ([nothing-leaks]), and how many runs left
// any. Nothing reclaims them but the end of the process: a runner that
// sweeps seeds in a worker process reads these to decide when to replace
// the worker.
func Parked() (goroutines, runs int64) { return parkedGoroutines.Load(), parkedRuns.Load() }

// Unparked is the process's goroutines but those runs left parked for
// good (Parked): what a goroutine-leak check counts, so the goroutines
// the kit halts by design aren't leaks ([leak-checks-exempt-halted]).
func Unparked() int { return runtime.NumGoroutine() - int(parkedGoroutines.Load()) }

type event struct {
	at    time.Duration
	tie   uint64 // its place among those due at at (Scheduler.tie)
	seq   uint64
	fn    func()
	f     Firer // fn's alternative: AtFire's
	owner Inc   // the incarnation that set it (zero: the simulation's own)
}

// instantLimit is how many timer events may run at one instant with no
// task step between them before the run is a livelock
// ([timer-livelock-reported]): far more than any legitimate burst.
const instantLimit = 100000

type eventHeap []*event

func (h eventHeap) Len() int { return len(h) }

//go:norace
func (h eventHeap) Less(i, j int) bool {
	if h[i].at != h[j].at {
		return h[i].at < h[j].at
	}
	if h[i].tie != h[j].tie {
		return h[i].tie < h[j].tie
	}
	return h[i].seq < h[j].seq
}

//go:norace
func (h eventHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

//go:norace
func (h *eventHeap) Push(x any) { *h = append(*h, x.(*event)) }

//go:norace
func (h *eventHeap) Pop() any {
	old := *h
	e := old[len(old)-1]
	*h = old[:len(old)-1]
	return e
}

// Done reports whether the task has returned.
//
//go:norace
func (t *Task) Done() bool { return t.state == finished }

// Killed reports whether its machine's crash or kill ended t (it stays
// parked for good, not finished: [killed-runs-no-defers]).
//
//go:norace
func (t *Task) Killed() bool { return t.killed }

// Choose returns a seeded choice in [0, n), for nondeterminism the World
// resolves (which ready select arm runs).
//
//go:norace
func (s *Scheduler) Choose(n int) int { return s.rng.IntN(n) }

// Perm returns a seeded permutation of [0, n).
//
// It draws exactly what (*rand.Rand).Perm draws, into a slice the
// scheduler reuses: the result is valid until the next Perm (a caller uses
// it before its next scheduling point).
//
//go:norace
func (s *Scheduler) Perm(n int) []int {
	if cap(s.permBuf) < n || raceSim {
		// Under race detection, a slice per call: a shared scratch is
		// the kit's memory, written by every task that selects.
		s.permBuf = make([]int, n)
	}
	p := s.permBuf[:n]
	for i := range p {
		p[i] = i
	}
	s.rng.Shuffle(n, func(i, j int) { p[i], p[j] = p[j], p[i] })
	return p
}

// Blocked describes what a parked task waits for ("" if not parked).
func (t *Task) Blocked() string {
	if t.state != parked {
		return ""
	}
	return t.why()
}

// sleeping is Sleep's wait: Blocked formats it with the wake-up time only
// when asked (deadlock reports), not on every Sleep.
const sleeping = "sleep until"

func (t *Task) why() string {
	if t.blocked == sleeping {
		if t.work != "" {
			return fmt.Sprintf("working (%s) until %v", t.work, t.sleepUntil)
		}
		return fmt.Sprintf("sleep until %v", t.sleepUntil)
	}
	if f := t.raceBlockedFn(); t.blocked == "" && f != nil {
		return f()
	}
	return t.blocked
}

// Tasks returns every task spawned so far, in spawn order.
func (s *Scheduler) Tasks() []*Task { return s.tasks }

// DescendsFrom reports whether t is a or was spawned, transitively, by a.
func (t *Task) DescendsFrom(a *Task) bool {
	for ; t != nil; t = t.Parent {
		if t == a {
			return true
		}
	}
	return false
}
