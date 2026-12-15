package dsttest

import (
	"flag"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/moment"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// -dst.breakat takes a step number or a moment (see internal/moment). A
// moment is resolved here, in the test binary, against the bundle that
// -dst.momentsfrom names, by the resolver dst explain uses
// ([breakat-takes-moments]). -dst.from is the step "prev G", "waker" and
// "+3" are relative to: the one the debugger session is at.
var (
	flagMomentsFrom = flag.String("dst.momentsfrom", "", "with -dst.breakat=MOMENT: the failure bundle (a directory) the moment is resolved in")
	flagFrom        = flag.Uint64("dst.from", 0, "with -dst.breakat=MOMENT: the step relative moments (prev G, waker, +3) count from (default: the failing step)")
)

// debugAsk is what -dst.breakat asked for, and what came of it.
type debugAsk struct {
	asked    string
	resolved string // how the moment resolved
	err      string // the resolver's error, with candidates: the run stops at -dst.from instead
	b        *bundle.Bundle
	from     uint64
}

// resolveBreakAt turns -dst.breakat's value into the step to stop at. A
// moment that doesn't resolve is not fatal: the run stops where the
// session was (-dst.from, else the failing step) with the error in
// debugWhere, so a failed goto leaves the session where it was.
func resolveBreakAt(v, dir string, from uint64) (uint64, *debugAsk, error) {
	if v == "" {
		return 0, nil, nil
	}
	if n, err := strconv.ParseUint(v, 10, 64); err == nil {
		a := &debugAsk{asked: v, from: from}
		if dir != "" {
			a.b, _ = bundle.Read(dir) // for the events, if it reads
		}
		if a.b != nil {
			// A step outside the run is refused as dst explain refuses it, and the
			// session stays where it was (the run would never trap and end).
			if _, err := moment.Resolve(a.b, v, from); err != nil {
				a.err = err.Error()
				step := from
				if step == 0 {
					step = a.b.Manifest.Failure.Step
				}
				return step, a, nil
			}
		}
		return n, a, nil
	}
	if dir == "" {
		return 0, nil, fmt.Errorf("dsttest: -dst.breakat=%q is a moment: it needs -dst.momentsfrom=DIR, the failure bundle to resolve it in", v)
	}
	b, err := bundle.Read(dir)
	if err != nil {
		return 0, nil, fmt.Errorf("dsttest: -dst.momentsfrom: %v", err)
	}
	a := &debugAsk{asked: v, b: b, from: from}
	r, err := moment.Resolve(b, v, from)
	if err != nil {
		a.err = err.Error()
		step := from
		if step == 0 {
			step = b.Manifest.Failure.Step
		}
		return step, a, nil
	}
	a.resolved = r.How
	return r.Step, a, nil
}

// debugState is what the debugger session reads at the trap: the script
// prints it, and "print dsttest.debugWhere" shows it as it is.
type debugState struct {
	Step     uint64
	Time     string // simulated time since the run's start
	Asked    string // the -dst.breakat given
	Resolved string // what the moment named ("" for a step number)
	Error    string // the moment didn't resolve: the session is where it was
	Host     string
	Process  string
	// Goroutine is the task that takes the step ("host/name#id").
	Goroutine string
	Waker     string
	// Frames are the goroutine's program frames where it waits (the
	// kit's and the runtime's cut away) as short sites: the code the
	// step resumes. FramesFull has the full paths.
	Frames     []string
	FramesFull []string
	// CodeFrame is the frame the session selects ("function (file:line)",
	// full path): the innermost program frame, the same one Frames lists
	// first, else the innermost one outside the kit's scheduler and World.
	CodeFrame string
	// Integrity is "same" (the run's decisions up to this step are the
	// bundle's), "differs" (the code no longer plays the bundle's run:
	// Drift says where) or "unchecked" (no bundle, or no step log in it).
	Integrity string
	Drift     string
	Events    []string // the last few events before the step
	Watches   []string // each watch's value now: "name = value"
	Changes   []string // the watches' changes so far: "step N: name: old -> new"
	// Ended is set when the trapped task ends the step (stepEnded):
	// the step did not come back to the program's frame first.
	Ended bool
}

// debugWhere is filled by stopAtStep just before it traps.
var debugWhere debugState

// debugSched is the run's scheduler, for a session that moved on from the
// trap (a breakpoint of its own): its step counter is the step now.
var debugSched *sched.Scheduler

func eventText(e bundle.Event) string {
	where := e.Host
	if e.Process != "" && e.Process != e.Host {
		where = e.Process
	}
	return fmt.Sprintf("step %d %v %s %s %s: %s", e.Step, time.Duration(e.Time), where, e.Goroutine, e.Kind, e.Text())
}

// fillWhere fills debugWhere for the task that takes the step about to
// begin (the scheduler's, as -dst.at captures it).
func (h *Harness) fillWhere(t *sched.Task, a *debugAsk) {
	s := h.sim.S
	debugSched = s
	w := debugState{Step: s.Steps(), Time: time.Duration(s.Now()).String(), Goroutine: t.String()}
	if a != nil {
		w.Asked, w.Resolved, w.Error = a.asked, a.resolved, a.err
	}
	w.Host, w.Process = h.whereIs(t.Machine)
	w.FramesFull, w.CodeFrame = ownFrames()
	w.Frames = bundle.ShortSites(w.FramesFull)
	w.Integrity = "unchecked"
	if a != nil && a.b != nil {
		w.Integrity, w.Drift = h.integrity(a.b, w.Step)
	}
	if k := t.Woken(); k.How != "" {
		aw := bundle.AtWake{Step: k.Step, By: k.By, How: k.How, Via: k.Via, ArmedAt: k.ArmedAt, Owner: k.Owner}
		if a != nil && a.b != nil {
			// The bundle's links name the call that woke it, as dst explain
			// names it at this step (bundle.CauseFor): one account of a
			// step's waker, never two ([debug-step-is-true]).
			aw.Cause = bundle.CauseFor(a.b.Links, t.String(), k.Step, w.Step)
		}
		w.Waker = aw.Text()
	} else {
		w.Waker = "(its waker isn't recorded)"
	}
	if a != nil && a.b != nil {
		evs := a.b.Events
		for i := len(evs) - 1; i >= 0 && len(w.Events) < 8; i-- {
			if evs[i].Step < w.Step {
				w.Events = append(w.Events, eventText(evs[i]))
			}
		}
		for i, j := 0, len(w.Events)-1; i < j; i, j = i+1, j-1 {
			w.Events[i], w.Events[j] = w.Events[j], w.Events[i]
		}
		for _, e := range evs {
			if e.Kind == "watch" && e.Step < w.Step {
				w.Changes = append(w.Changes, fmt.Sprintf("step %d: %s", e.Step, e.Text()))
			}
		}
	}
	vals := h.watchValues()
	names := make([]string, 0, len(vals))
	for k := range vals {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		w.Watches = append(w.Watches, k+" = "+vals[k])
	}
	debugWhere = w
}

// trap is stopAtStep (a test replaces it: there is no debugger to take the
// breakpoint).
var trap = stopAtStep

// stopAtStep is the trap -dst.breakat springs: the debugger stops here,
// in the frame of the task that takes the step. It has its own function
// so a script can find it, and debugWhere is filled before it.
//
//go:noinline
func stopAtStep() {
	runtime.Breakpoint()
}

// stepEnded is where a debugger stops when the task that took the trapped
// step ends it (yields, parks or finishes) without having returned to the
// program's frame: it has its own function so a script can find it
// ([debug-step-is-true]).
//
//go:noinline
func stepEnded() {}

// endTrap is stepEnded (a test replaces it, as it does trap).
var endTrap = stepEnded

// debugStepEnded is the run's OnStepEnd: the trapped task has ended its
// step. Only once the trap has sprung (a step whose break never ran has no
// trapped task).
func debugStepEnded() {
	if !debugTrapped || debugWhere.Ended {
		return
	}
	debugWhere.Ended = true
	endTrap()
}

// debugHook is the run's OnBreak: fill debugWhere, then trap.
func (h *Harness) debugHook(a *debugAsk) func() {
	return func() {
		if t := sched.CurrentTask(); t != nil {
			h.fillWhere(t, a)
		}
		debugTrapped = true
		trap()
	}
}

// debugTrapped says the run reached its trap (else the run ended first).
var debugTrapped bool

// debugMu makes -dst.breakat runs one at a time in a process (tests run
// with t.Parallel share debugWhere, which the debugger reads by name).
var debugMu sync.Mutex

// debugBegin starts a -dst.breakat run's state afresh: nothing of an
// earlier run's (its trap, its where, its scheduler) is left
// ([breakat-state-per-run]).
func debugBegin() {
	debugWhere, debugSched, debugTrapped = debugState{}, nil, false
}

// debugEnd lets the run's scheduler go: the session's
// dsttest.debugSched is for the run that is stopped, not one that ended.
// debugTrapped stays, for the report that the run ended before its step.
func debugEnd() { debugSched = nil }

// integrity compares the run's decisions up to this step with the bundle's
// (the check -dst.at makes with -dst.athash): "same", or "differs" with the
// first different step as dst explain words it.
func (h *Harness) integrity(b *bundle.Bundle, step uint64) (string, string) {
	if step == 0 || step > uint64(len(b.Steps)) {
		return "unchecked", ""
	}
	log := h.sim.S.StepLog()
	if uint64(len(log)) < step {
		return "unchecked", ""
	}
	mine := bundleSteps(log[:step], nil)
	want := b.Steps[step-1]
	if got := mine[step-1]; got.Hash == want.Hash && got.Streams == want.Streams {
		return "same", ""
	}
	// The debug binary is built without optimisation (inlining kept, so
	// its functions have the bundle's names: [debug-binary-keeps-names]);
	// a binary built otherwise (dlv test's own -N -l) may name a function
	// otherwise at steps whose decisions are the bundle's. Only a step
	// whose hash or random draws differ is a difference: the steps before
	// it are taken as equal.
	a := slices.Clone(b.Steps[:step])
	j := 0
	for j < len(a) && a[j].Hash == mine[j].Hash && a[j].Streams == mine[j].Streams {
		j++
	}
	copy(mine[:j], a[:j])
	text, _ := bundle.FirstDifference(a, mine)
	return "differs", strings.TrimSpace(text)
}

// ownFrames is this goroutine's stack cut to the program's frames, and the
// frame a debugger shows there.
func ownFrames() (frames []string, code string) {
	buf := make([]byte, 64<<10)
	for {
		n := runtime.Stack(buf, false)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	_, body, _ := strings.Cut(string(buf), "\n")
	return sched.ProgramFrames(body), sched.CodeFrame(body, "github.com/prince776/go-dst-kit/dsttest.ownFrames", "github.com/prince776/go-dst-kit/dsttest.(*Harness).fillWhere", "github.com/prince776/go-dst-kit/dsttest.(*Harness).debugHook")
}
