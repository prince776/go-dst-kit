package dsttest

import (
	"fmt"
	"hash/fnv"
	"maps"
	"math/bits"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// levelMark is one level of a progress quantity (Harness.Progress).
type levelMark struct {
	Name  string
	Level int
}

func (p levelMark) String() string { return fmt.Sprintf("%s at level %d", p.Name, p.Level) }

// key is the level's feature key: the order exploration visits levels in.
func (p levelMark) key() string { return p.Name + "\x00" + strconv.Itoa(p.Level) }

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
// goroutine of the test's host (it may use the World: talk to the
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

// Sometimes declares that the behaviour name must happen in at least one
// seed of the sweep, and returns its marker, the function to call where
// it happens:
//
//	elected := h.Sometimes("leader elected") // in setup
//	...
//	elected() // in the workload or the system, when it happens
//
// Each call of the marker counts the behaviour in this run (Count, the
// coverage table) and is a point the runner can act on: a fork's marker
// (Path), a fault scheduled fault.After it, exploration by "markers". To
// count a behaviour without requiring it, call Mark.
//
// Call Sometimes in setup itself: called once setup has returned (from a
// goroutine, a host's start function, a check) it panics, as a behaviour
// declared only where it happens would never be required.
//
// The name may also be one the runner records: "fault: NAME" for each
// injection of a fault, "point NAME: OUTCOME" for a fault point's
// outcomes (fail, fail-after, slow, stopped, outage), "buggify NAME" for
// a Buggify point's firings, "work NAME" for each dst.Work, a host's or process's events ("host powered
// off", "process killed") and a component's sim.Env.Mark. Declaring one
// requires a seed of the sweep to reach it; the runner counts it, so the
// marker goes unused:
//
//	h.Sometimes("fault: host.power-loss")         // a power loss was injected
//	h.Sometimes("point objstore.put: fail-after") // a put's reply was lost
//	h.Sometimes("buggify tiny-batch")             // the path was taken
//
// The requirement is checked once, at the end of a sweep, and only if no
// seed failed (a failing seed is the report). Run then fails the test
// with
//
//	no seed ever reached "leader elected": the sweep never tested it
//
// for each declared name no seed reached; Sweep, Explore and Plants list
// them in Report.NeverHappened, which makes Report.OK false. A single run
// checks nothing: Run replaying one seed or path (-dst.seed, -dst.path),
// RunSeed and RunPath never fail for a behaviour the run didn't reach.
func (h *Harness) Sometimes(name string) func() {
	if h.setupDone {
		panic("dsttest: Harness.Sometimes(" + strconv.Quote(name) + ") called after setup returned: declare it in setup, and call the function it returns where the behaviour happens")
	}
	h.expect = append(h.expect, name)
	return func() { h.Mark(name) }
}

// Mark counts the behaviour name in this run without requiring it: Count
// and the coverage table see it, and the runner can act on it as on a
// Sometimes marker (a fork's marker, fault.After, exploration by
// "markers"). It is for a behaviour a sweep may rightly never reach: a
// rare situation to steer exploration towards, a log message's template
// (a name made at run time), a behaviour required only in some sweeps.
// It may be called from anywhere at any time, as a component's
// sim.Env.Mark can. A behaviour that must happen is declared with
// Sometimes, whose marker is a Mark of its name.
//
// Never inlined, and its bookkeeping in calls of its own (coverAdd, the
// scheduler's Mark), race-instrumented: under race detection the kit's
// frame must stay in a report's stack. A report shows a frame through its
// callee's instrumented entry, or as the access's caller pc, which Go
// 1.27's single-result map read (runtime.mapaccess1_faststr calling
// mapaccess2_faststr, internal/runtime/maps/runtime_faststr.go) replaces
// by the runtime function itself; with neither, the kit's bookkeeping
// touched by the program's code read as the program's
// ([race-mark-bookkeeping]: wal-g's log hook marking a message vs a disk
// marking an error).
//
//go:noinline
func (h *Harness) Mark(name string) {
	h.coverAdd(name)
	h.sim.S.Mark(name)
	h.noteMark(name) // an event in a run that records them
	if h.inject != nil {
		h.inject.Marker(name)
	}
}

// Count is how many times the behaviour name (a Sometimes marker called,
// or a fault, point or event the runner recorded) has happened so far in
// this run.
//
// Never inlined, as Mark.
//
//go:noinline
func (h *Harness) Count(name string) int { return h.coverOf(name) }

// coverAdd and coverOf are the coverage map's updates and reads, each a
// frame of its own under Mark's and Count's (see Mark).
//
//go:noinline
func (h *Harness) coverAdd(name string) { h.cover[name]++ }

//go:noinline
func (h *Harness) coverOf(name string) int { return h.cover[name] }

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
			e.tasks = append(e.tasks, bundle.Waiting{Task: p.t.String(), On: p.t.Blocked()})
		}
	}
	return e
}

// InvariantError is a broken Always invariant, or a check failed by
// Harness.FailCheck.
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
	tasks []bundle.Waiting // Stuck's tasks, for the bundle (this process only)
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
