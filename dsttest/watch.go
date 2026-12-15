package dsttest

import (
	"fmt"
	"strconv"
	"strings"
)

// watchState is the run's watches, and what it needs to log markers and
// watches as bundle events. None of it works in a sweep: the events are
// only for the runs that record them (a bundle's rerun, a one-seed
// replay with -dst.v), and -dst.at reads a watch's value once, at its
// step ([watch-not-in-sweeps]).
type watchState struct {
	watches []named[func() any]
	// watching is set for a run that records events: the watches, the
	// progress quantities and the states are looked at after each step,
	// and each change is an event.
	watching bool
	seeded   bool // the first look is the baseline, not a change
	last     []string
	lastProg []int64
	lastSt   []uint64
	// extra is what the event being logged carries beyond its message.
	extra *eventExtra
	// watchCalls counts the watch functions called (for the sweep law).
	watchCalls int
	// watchOff marks the watches turned off for misbehaving (a panic, a
	// value that differs when read twice), and watchProblems says why,
	// one line each: warnings of the run, never its failure
	// ([watch-never-fails-the-run]).
	watchOff      []bool
	watchProblems []string
}

// eventExtra is what a runner event carries beyond its message: the
// attributes, and the task that ran the step it is about, when the
// goroutine that logs it (the loop's callback) isn't it.
type eventExtra struct {
	attrs map[string]string
	task  string
}

// maxWatchText is how much of a value a watch event's message shows; the
// event's attributes hold all of it.
const maxWatchText = 200

// Watch registers a value to follow through the run: fn returns it now
// (the system's state, a number the test's invariants are about, "applied
// - acked"), and each time it changes, a run that records its events
// (dst explain DIR, a bundle's rerun, a -dst.v replay) logs an event of
// kind "watch" with the step, the old and new value, and the goroutine
// that ran the step. The moment `watch NAME` is just after the first of
// them (`watch NAME #3`: the third), `dst trace -kind watch` lists them,
// and `dst explain DIR MOMENT` shows each watch's value at the moment.
// Progress quantities and State hashes are logged the same way, as
// "progress NAME" and "state #i".
//
// fn is called between steps, as an Always is (it may read the system's
// state but must not use the World, and it must be cheap and read-only),
// and only in a run that records events. A sweep calls it never, so a
// watch costs a sweep nothing, and a failing seed's bundle holds the
// changes ([watch-not-in-sweeps]). A watch that panics, or whose value
// differs when read twice at one step (a slice built from a map's order),
// is turned off for the rest of the run with a warning: watches are
// observability, and never change a run's outcome
// ([watch-never-fails-the-run]). Changes are found by comparing
// fmt.Sprint of the value, as it is after each step; the value after the
// first step is where the run starts, not a change. A value longer than
// 200 characters is cut in the event's message, whole in its attributes.
//
// The name must be new: a second Watch of a name, or one that starts with
// "progress " or "state #" (those are the runner's), fails the run with a
// message naming it (the setup panics). A nil fn is none.
//
// Experimental: may change in a minor release.
//
// Verified:
//   - [watch-changes] The events of one watch are its changes: one for
//     each step after which the value differs from the step before's, with
//     that step, the old and new value, and the goroutine that ran it, as
//     a log of every step's value shows, and no other.
//   - [watch-first-look-is-baseline] A watch's first look, whenever it is
//     registered, is its baseline: its events are its changes after it,
//     never a change from nothing.
//   - [watch-names-are-checked] A second Watch of a name, or a name
//     starting "progress " or "state #", fails the run, naming it.
//   - [watch-is-deterministic] A watch whose value differs when read
//     twice at the same step logs no change from there, rather than log
//     changes that did not happen: it is turned off, with a warning
//     naming it and both values.
//   - [watch-never-fails-the-run] A watch that misbehaves (its value
//     differs when read twice at one step, or it panics) never changes the
//     run's outcome: the watch is turned off at that step, the run goes
//     on, and the failing seed's bundle is written with the sweep's
//     failure and its fingerprint, a warning naming the watch in the
//     bundle's manifest (extra "watches"), its event log and the seed's
//     report, and a -dst.v replay ends as the sweep's run did.
//   - [watch-not-in-sweeps] A sweep never calls a watch function, nor
//     logs a marker or a watch; a replay of a seed with -dst.v and a
//     bundle's rerun do.
func (h *Harness) Watch(name string, fn func() any) {
	if fn == nil {
		return
	}
	if strings.HasPrefix(name, "progress ") || strings.HasPrefix(name, "state #") {
		panic("dsttest: Harness.Watch(" + strconv.Quote(name) + "): the names \"progress ...\" and \"state #...\" are the runner's own watches")
	}
	for _, w := range h.watches {
		if w.name == name {
			panic("dsttest: Harness.Watch(" + strconv.Quote(name) + ") called twice with the same name")
		}
	}
	h.watches = append(h.watches, named[func() any]{name, fn})
}

// emit logs an event of the run with attributes, if the run records
// events. task, if not "", is the one that ran the step the event is about.
func (h *Harness) emit(msg string, attrs map[string]string, task string) {
	s := h.sim.S
	if !s.Verbose() {
		return
	}
	h.extra = &eventExtra{attrs, task}
	s.Logf("%s", msg)
	h.extra = nil
}

// noteMark is Mark's event: the marker, and how many times it has been
// reached. A run that records no events does nothing here.
//
//go:noinline
func (h *Harness) noteMark(name string) {
	if !h.sim.S.Verbose() {
		return
	}
	n := h.coverOf(name)
	h.emit(fmt.Sprintf("mark: %s #%d", name, n), map[string]string{"name": name, "count": strconv.Itoa(n)}, "")
}

// cut is s as a watch event's message shows it.
func cut(s string) string {
	if len(s) <= maxWatchText {
		return s
	}
	return s[:maxWatchText] + fmt.Sprintf("... (%d bytes)", len(s))
}

// lastTask is the task that took the step just ended, when the run
// recorded its steps.
func (h *Harness) lastTask() string {
	if log := h.sim.S.StepLog(); len(log) > 0 {
		return log[len(log)-1].Task
	}
	return ""
}

// watched logs a watch event: name's value went from old to new in the
// step just ended.
func (h *Harness) watched(name, old, new string) {
	h.emit(fmt.Sprintf("watch: %s: %s -> %s", name, cut(old), cut(new)),
		map[string]string{"name": name, "old": old, "new": new}, h.lastTask())
}

// pollWatches is the look after each step, in a run that records events:
// each watch, progress quantity and state that changed is an event.
func (h *Harness) pollWatches() {
	first := !h.seeded
	h.seeded = true
	// A watch registered after the first look (the setup runs inside the
	// simulation) has its own first look: the baseline, not a change.
	known, knownProg, knownSt := len(h.last), len(h.lastProg), len(h.lastSt)
	if len(h.last) != len(h.watches) {
		h.last = append(h.last, make([]string, len(h.watches)-len(h.last))...)
		h.watchOff = append(h.watchOff, make([]bool, len(h.watches)-len(h.watchOff))...)
	}
	for i, w := range h.watches {
		if h.watchOff[i] {
			continue
		}
		h.watchCalls++
		v, bad := h.look(w.fn)
		if bad != "" {
			h.turnOff(i, bad)
			continue
		}
		// A value that differs when asked twice at one step (a slice made
		// from a map's order) would log changes that never happened, and
		// differ between replays: the watch is turned off, saying so
		// ([watch-is-deterministic]).
		again, bad := h.look(w.fn)
		if bad == "" && again != v {
			bad = fmt.Sprintf("returned %s, then %s, at one step: a value must be the same each time it is read (a slice built from a map's order? sort it)", cut(v), cut(again))
		}
		if bad != "" {
			h.turnOff(i, bad)
			continue
		}
		if !first && i < known && v != h.last[i] {
			h.watched(w.name, h.last[i], v)
		}
		h.last[i] = v
	}
	if len(h.lastProg) != len(h.progress) {
		h.lastProg = append(h.lastProg, make([]int64, len(h.progress)-len(h.lastProg))...)
	}
	for i, p := range h.progress {
		v := p.fn()
		if !first && i < knownProg && v != h.lastProg[i] {
			h.watched("progress "+p.name, strconv.FormatInt(h.lastProg[i], 10), strconv.FormatInt(v, 10))
		}
		h.lastProg[i] = v
	}
	if len(h.lastSt) != len(h.states) {
		h.lastSt = append(h.lastSt, make([]uint64, len(h.states)-len(h.lastSt))...)
	}
	for i, fn := range h.states {
		v := (fn() ^ uint64(i)*0x9e3779b97f4a7c15) * 0xbf58476d1ce4e5b9
		if !first && i < knownSt && v != h.lastSt[i] {
			h.watched("state #"+strconv.Itoa(i), fmt.Sprintf("%016x", h.lastSt[i]), fmt.Sprintf("%016x", v))
		}
		h.lastSt[i] = v
	}
}

// look is a watch's value now as fmt.Sprint shows it, or, if fn panicked,
// bad says so. A panic of the run's own (the World used in a watch: the
// scheduler has failed the run) goes on up: that misuse is the run's.
func (h *Harness) look(fn func() any) (v, bad string) {
	defer func() {
		if r := recover(); r != nil {
			if h.sim.S.Err() != nil {
				panic(r)
			}
			bad = fmt.Sprintf("panicked: %v", r)
		}
	}()
	return fmt.Sprint(fn()), ""
}

// turnOff turns watch i off for the rest of the run: why it misbehaved
// is a warning of the run (the report's and the bundle's) and an event,
// never its failure ([watch-never-fails-the-run]).
func (h *Harness) turnOff(i int, why string) {
	h.watchOff[i] = true
	msg := fmt.Sprintf("dsttest: warning: Watch(%q) %s (after step %d): the watch is off from there; a watch never changes the run's outcome", h.watches[i].name, why, h.sim.S.Steps())
	h.watchProblems = append(h.watchProblems, msg)
	h.emit(msg, map[string]string{"name": h.watches[i].name}, "")
}

// watchValues are the watches' values now, for -dst.at: the user's, each
// progress quantity and each state's hash. A watch that panics shows it.
func (h *Harness) watchValues() map[string]string {
	if len(h.watches)+len(h.progress)+len(h.states) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, w := range h.watches {
		v, bad := h.look(w.fn)
		if bad != "" {
			v = "(" + bad + ")"
		}
		out[w.name] = v
	}
	for _, p := range h.progress {
		out["progress "+p.name] = strconv.FormatInt(p.fn(), 10)
	}
	for i, fn := range h.states {
		out["state #"+strconv.Itoa(i)] = fmt.Sprintf("%016x", (fn()^uint64(i)*0x9e3779b97f4a7c15)*0xbf58476d1ce4e5b9)
	}
	return out
}
