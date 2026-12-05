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

// Sometimes records that a behaviour happened in this run (coverage).
func (h *Harness) Sometimes(name string) {
	h.cover[name]++
	h.sim.S.Mark(name)
	if h.inject != nil {
		h.inject.Marker(name)
	}
}

// Count is how many times the behaviour name (a Sometimes marker, a fault
// or point the runner recorded) has happened so far in this run.
func (h *Harness) Count(name string) int { return h.cover[name] }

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
