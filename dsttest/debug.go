package dsttest

import (
	"flag"
	"fmt"
	"runtime"
	"sort"
	"strconv"
	"strings"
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
	// kit's and the runtime's cut away): the code the step resumes.
	Frames  []string
	Events  []string // the last few events before the step
	Watches []string // each watch's value now: "name = value"
	Changes []string // the watches' changes so far: "step N: name: old -> new"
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
	return fmt.Sprintf("step %d %v %s %s %s: %s", e.Step, time.Duration(e.Time), where, e.Goroutine, e.Kind, e.Msg)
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
	w.Frames = ownFrames()
	if k := t.Woken(); k.How != "" {
		w.Waker = bundle.AtWake{Step: k.Step, By: k.By, How: k.How, Via: k.Via, ArmedAt: k.ArmedAt, Owner: k.Owner}.Text()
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
				w.Changes = append(w.Changes, fmt.Sprintf("step %d: %s", e.Step, strings.TrimPrefix(e.Msg, "watch: ")))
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

// debugHook is the run's OnBreak: fill debugWhere, then trap.
func (h *Harness) debugHook(a *debugAsk) func() {
	return func() {
		if t := sched.CurrentTask(); t != nil {
			h.fillWhere(t, a)
		}
		trap()
	}
}

// ownFrames is this goroutine's stack cut to the program's frames.
func ownFrames() []string {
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
	return sched.ProgramFrames(body)
}
