// Package shrink looks for a smaller run that fails the way a failing
// dsttest path does, to make the failure quicker to understand.
//
// Experimental: shrinking is deferred to a later version of go-dst-kit.
// This package has no compatibility promise; its API and what it does may
// change or go away in any release. dsttest's pieces it builds on
// (Path.Drop, the injector's fault-event numbering, Result.FaultEvents and
// Result.FaultLog) are part of dsttest.
//
// What it does: switches faults off, drops forks, drops fault
// events (Path.Drop: each dropped event keeps its turn and its draws, so
// the rest of the schedule stays put) and cuts the fault phase, keeping
// each change under which the run still fails with the same
// dsttest.Signature. The steps are listed on Run.
//
// What it doesn't do:
//   - Stay close to the original after a drop. A run keeps its random
//     draws, but the system's response moves, and the failure often
//     changes or vanishes. DEMi (Scott et al., NSDI 2016) replays the
//     original's scheduling decisions where they still apply and explores
//     nearby schedules on a budget; this package doesn't.
//   - Drop internal events: no message delivery or scheduling step is
//     dropped (DEMi's second phase).
//   - Shrink the workload: a test's client operations come from its code,
//     not a recorded sequence.
//   - Shorten real runs much: on raft, rosedb and memberlist it found which
//     fault events a failure needs, often few of many, but seldom a shorter
//     run, whose length the test's phases and final checks fix.
//
// Compared with DEMi: Run is DEMi's first phase (delta debugging over
// external events) over the injector's fault events, with forks and fault
// classes as further external choices; site/related-work.md ("Shrinking
// a failing run") compares it with delta debugging, DEMi, Hypothesis and
// Antithesis.
//
// Verified:
//   - [shrink-keeps-failure] The shrunk run fails with the original's
//     Signature on replay, and has no more fault classes, forks, fault
//     events or fault phase than the original; a class, fork or event the
//     failure needs is kept. Options are taken as dsttest takes them (a
//     zero FaultPhase is dsttest's default).
//   - [no-change-grows-the-run] No change Run keeps has more fault events
//     than the run before it: switching a fault off or dropping a fork
//     (which renumber the events and move every later draw) is kept only
//     if the run still fails the same way with no more fault events.
//   - [drops-carry] Dropping a fork keeps the path's Drop list. (Switching
//     a fault off or dropping a fork renumbers the fault events, so a Drop
//     list kept through them may then name other events; the run is
//     checked like any other.)
package shrink

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/runhook"
)

// defaultFaultPhase is dsttest's default Options.FaultPhase, which Run
// needs to cut a phase the caller left zero (TestDefaultFaultPhase pins
// it to dsttest's).
const defaultFaultPhase = 10 * time.Second

// Result is the smallest failing run Run found: replay it with
// dsttest.RunPath(r.Path, o, setup, nil), where o is the options it
// shrank with r.Faults (the Mix, with what it switched off) and
// r.FaultPhase set.
type Result struct {
	Path       dsttest.Path
	Faults     fault.Mix
	FaultPhase time.Duration
	Shrunk     dsttest.Result // the shrunk run's result: it fails as the original did
	From       dsttest.Result // the original run's
	Tries      int            // runs made, the original included
}

// String is a one-line summary: the shrunk path (its drops included), the
// fault classes left, the fault phase, and the fault events (with the
// ones left: number, class, time) and steps against the original's.
func (r Result) String() string {
	var evs []string
	for _, e := range r.Shrunk.FaultLog {
		evs = append(evs, fmt.Sprintf("%d %s at %v", e.N, e.Class, e.At.Round(time.Millisecond)))
	}
	return fmt.Sprintf("path %v, faults %s, fault phase %v: %d fault events (from %d) [%s], %d steps (from %d), %d tries",
		r.Path, faultNames(r.Shrunk), r.FaultPhase, r.Shrunk.FaultEvents, r.From.FaultEvents, strings.Join(evs, "; "), r.Shrunk.Steps, r.From.Steps, r.Tries)
}

// Run looks for a smaller run that fails the way path p does (the same
// Signature), keeping each change under which the run still fails the
// same way, until budget runs are spent (default 100):
//
//  1. faults switched off one at a time (Mix.Off), and forks dropped one at a
//     time (the last first), until neither changes anything; each kept
//     only if the run has no more fault events than before;
//  2. the fault events of one class at a time dropped (Path.Drop), kept
//     only if the run gets smaller (fewer fault events, or as many in
//     fewer steps): the injector keeps their turns and draws, so unlike
//     switching the class off (which removes the injector's turns,
//     scheduling steps, and so moves the rest of the run) nothing else of
//     the run moves before the system's response to the missing faults;
//  3. single fault events dropped, ddmin's way (halves, then quarters,
//     ... down to single events), on the same condition;
//  4. the fault phase cut to just after the last fault event left, then
//     halved while the run still fails.
//
// If p passes, Run returns it as it is.
//
// Why step 2 and not only step 1: a fault class that is on gives the
// injector turns even where it finds nothing to hit (outages in a system
// with no services, disk fills where nothing writes), and each turn is a
// scheduling step, so switching the class off changes every later
// scheduling draw and can lose a failure the class plays no part in
// (memberlist seed 982 kept Services and DiskErrors this way). Dropping
// the class's events keeps those turns. A class step 1 couldn't switch
// off but whose events step 2 dropped is in the shrunk Faults yet injects
// nothing: count the shrunk run's FaultEvents, not its classes.
func Run(t testing.TB, opts dsttest.Options, setup func(h *dsttest.Harness), p dsttest.Path, budget int) Result {
	t.Helper()
	if opts.FaultPhase == 0 {
		opts.FaultPhase = defaultFaultPhase
	}
	if budget <= 0 {
		budget = 100
	}
	s := Result{Path: p, Faults: opts.Faults, FaultPhase: opts.FaultPhase}
	// The runs go through dsttest's runner for t (its worker processes:
	// see dsttest's "Worker processes"); what a try varies, the faults
	// switched off and the fault phase, travels with each run.
	runner := runhook.New(t, opts, setup)
	defer runner.Close()
	var off []string // the faults switched off, as s.Faults has them off
	run := func(p dsttest.Path, off []string, phase time.Duration) dsttest.Result {
		s.Tries++
		return runner.Run([]any{p}, off, phase)[0].(dsttest.Result)
	}
	s.From = run(p, off, s.FaultPhase)
	s.Shrunk = s.From
	if s.From.Err == nil {
		return s
	}
	sig := dsttest.Signature(s.From.Err)
	// try keeps a change under which the run still fails the same way,
	// with no more fault events; with smaller, only if the run is also
	// smaller: fewer fault events, or as many in fewer steps (dropping an
	// event the failure needs often lets a later one do its work, later
	// in a longer run).
	try := func(p dsttest.Path, offs []string, phase time.Duration, smaller bool) bool {
		if s.Tries >= budget {
			return false
		}
		r := run(p, offs, phase)
		if r.Err == nil || dsttest.Signature(r.Err) != sig || r.FaultEvents > s.Shrunk.FaultEvents {
			return false
		}
		if smaller && !(r.FaultEvents < s.Shrunk.FaultEvents || r.FaultEvents == s.Shrunk.FaultEvents && r.Steps < s.Shrunk.Steps) {
			return false
		}
		s.Path, s.FaultPhase, s.Shrunk = p, phase, r
		off, s.Faults = offs, opts.Faults.Off(offs...)
		return true
	}
	for changed := true; changed && s.Tries < budget; {
		changed = false
		// (Faults and forks first: both renumber the fault events.)
		// Faults, those on in the shrunk run, in its order.
		for _, st := range s.Shrunk.Faults {
			if st.On && try(s.Path, append(slices.Clone(off), st.Name), s.FaultPhase, false) {
				changed = true
			}
		}
		// Forks, the last first.
		for i := len(s.Path.Forks) - 1; i >= 0; i-- {
			q := s.Path // every part kept, its swaps too ([path-clone-keeps-all]); one fork cut
			q.Forks = append(append([]dsttest.Fork(nil), s.Path.Forks[:i]...), s.Path.Forks[i+1:]...)
			if len(q.Forks) == 0 {
				q.Forks = nil
			}
			if try(q, off, s.FaultPhase, false) {
				changed = true
			}
		}
	}
	// Fault events, a class at a time.
	var classes []string
	for _, e := range s.Shrunk.FaultLog {
		if !slices.Contains(classes, e.Class) {
			classes = append(classes, e.Class)
		}
	}
	for _, c := range classes {
		var ns []int
		for _, e := range s.Shrunk.FaultLog {
			if e.Class == c {
				ns = append(ns, e.N)
			}
		}
		try(dropping(s.Path, ns), off, s.FaultPhase, true)
	}
	// Single fault events, ddmin: drop each of n chunks of the events left;
	// on a success start over with one chunk fewer, else split finer.
	left := func() []int {
		var ns []int
		for _, e := range s.Shrunk.FaultLog {
			ns = append(ns, e.N)
		}
		return ns
	}
	for ev, n := left(), 2; len(ev) > 0 && s.Tries < budget; {
		n = min(n, len(ev))
		size := (len(ev) + n - 1) / n
		cut := false
		for i := 0; i < len(ev) && s.Tries < budget; i += size {
			if try(dropping(s.Path, ev[i:min(i+size, len(ev))]), off, s.FaultPhase, true) {
				ev, n, cut = left(), max(n-1, 2), true
				break
			}
		}
		if !cut {
			if size == 1 {
				break
			}
			n *= 2
		}
	}
	// The fault phase: just past the last fault event left, then halved.
	if k := len(s.Shrunk.FaultLog); k > 0 {
		if end := s.Shrunk.FaultLog[k-1].At.Truncate(time.Millisecond) + 2*time.Millisecond; end < s.FaultPhase {
			try(s.Path, off, end, false)
		}
	}
	for s.FaultPhase > time.Millisecond && try(s.Path, off, s.FaultPhase/2, false) {
	}
	return s
}

// dropping is p with the fault events ns dropped too, the list sorted.
func dropping(p dsttest.Path, ns []int) dsttest.Path {
	q := p // every part kept, its swaps too ([path-clone-keeps-all])
	q.Drop = slices.Clone(p.Drop)
	for _, n := range ns {
		if !slices.Contains(q.Drop, n) {
			q.Drop = append(q.Drop, n)
		}
	}
	slices.Sort(q.Drop)
	return q
}

// faultNames lists the faults on in a run.
func faultNames(r dsttest.Result) string {
	var on []string
	for _, st := range r.Faults {
		if st.On {
			on = append(on, st.Name)
		}
	}
	return "{" + strings.Join(on, ", ") + "}"
}
