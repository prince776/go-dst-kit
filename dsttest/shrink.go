package dsttest

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Shrunk is the smallest failing run Shrink found: replay it with
// RunPath(s.Path, o, setup, nil), where o is the options it shrank with
// s.Faults and s.FaultPhase set.
type Shrunk struct {
	Path       Path
	Faults     Faults
	FaultPhase time.Duration
	Result     Result // the shrunk run's result: it fails as the original did
	From       Result // the original run's
	Tries      int    // runs Shrink made, the original included
}

// String is a one-line summary: the shrunk path (its drops included), the
// fault classes left, the fault phase, and the fault events (with the
// ones left: number, class, time) and steps against the original's.
func (s Shrunk) String() string {
	var evs []string
	for _, e := range s.Result.faults {
		evs = append(evs, fmt.Sprintf("%d %s at %v", e.n, e.class, e.at.Round(time.Millisecond)))
	}
	return fmt.Sprintf("path %v, faults %s, fault phase %v: %d fault events (from %d) [%s], %d steps (from %d), %d tries",
		s.Path, faultNames(s.Faults), s.FaultPhase, s.Result.FaultEvents, s.From.FaultEvents, strings.Join(evs, "; "), s.Result.Steps, s.From.Steps, s.Tries)
}

// Shrink looks for a smaller run that fails the way path p does (the same
// Signature), to make a failure quicker to understand, keeping each change
// under which the run still fails the same way, until budget runs are
// spent:
//
//  1. fault classes switched off one at a time, and forks dropped one at a
//     time (the last first), until neither changes anything;
//  2. the fault events of one class at a time dropped (Path.Drop), kept
//     only if the run gets smaller (fewer fault events, or as many in
//     fewer steps): the nemesis keeps their turns and draws, so unlike
//     switching the class off (which removes the nemesis's turns,
//     scheduling steps, and so moves the rest of the run) nothing else of
//     the run moves before the system's response to the missing faults;
//  3. single fault events dropped, ddmin's way (halves, then quarters,
//     ... down to single events), on the same condition;
//  4. the fault phase cut to just after the last fault event left, then
//     halved while the run still fails.
//
// If p passes, Shrink returns it as it is.
//
// Why step 2 and not only step 1: a fault class that is on gives the
// nemesis turns even where it finds nothing to hit (outages in a system
// with no services, disk fills where nothing writes), and each turn is a
// scheduling step, so switching the class off changes every later
// scheduling draw and can lose a failure the class plays no part in
// (memberlist seed 982 kept Services and DiskErrors this way). Dropping
// the class's events keeps those turns. A class step 1 couldn't switch
// off but whose events step 2 dropped is in the shrunk Faults yet injects
// nothing: count the shrunk run's FaultEvents, not its classes.
//
// What shrinking gives on real systems (raft, rosedb, memberlist): which
// fault events a failure needs, often few of many; seldom a shorter run,
// whose length the test's phases and final checks fix.
//
// Verified:
//   - [shrink-keeps-failure] The shrunk run fails with the original's
//     Signature on replay, and has no more fault classes, forks, fault
//     events or fault phase than the original; a class, fork or event the
//     failure needs is kept.
func Shrink(opts Options, setup func(h *Harness), p Path, budget int) Shrunk {
	opts.defaults()
	if budget <= 0 {
		budget = 100
	}
	s := Shrunk{Path: p, Faults: opts.Faults, FaultPhase: opts.FaultPhase}
	run := func(p Path, f Faults, phase time.Duration) Result {
		o := opts
		o.Faults, o.FaultPhase = f, phase
		s.Tries++
		return RunPath(p, o, setup, nil)
	}
	s.From = run(p, s.Faults, s.FaultPhase)
	s.Result = s.From
	if s.From.Err == nil {
		return s
	}
	sig := Signature(s.From.Err)
	// try keeps a change under which the run still fails the same way;
	// with smaller, only if the run is also smaller: fewer fault events,
	// or as many in fewer steps (dropping an event the failure needs
	// often lets a later one do its work, later in a longer run).
	try := func(p Path, f Faults, phase time.Duration, smaller bool) bool {
		if s.Tries >= budget {
			return false
		}
		r := run(p, f, phase)
		if r.Err == nil || Signature(r.Err) != sig {
			return false
		}
		if smaller && !(r.FaultEvents < s.Result.FaultEvents || r.FaultEvents == s.Result.FaultEvents && r.Steps < s.Result.Steps) {
			return false
		}
		s.Path, s.Faults, s.FaultPhase, s.Result = p, f, phase, r
		return true
	}
	for changed := true; changed && s.Tries < budget; {
		changed = false
		// (Classes and forks first: both renumber the fault events.)
		// Fault classes, in Faults' field order.
		v := reflect.ValueOf(&s.Faults).Elem()
		for i := 0; i < v.NumField(); i++ {
			if v.Field(i).Kind() != reflect.Bool || !v.Field(i).Bool() {
				continue
			}
			f := s.Faults
			reflect.ValueOf(&f).Elem().Field(i).SetBool(false)
			if try(s.Path, f, s.FaultPhase, false) {
				changed = true
				v = reflect.ValueOf(&s.Faults).Elem()
			}
		}
		// Forks, the last first.
		for i := len(s.Path.Forks) - 1; i >= 0; i-- {
			q := Path{Seed: s.Path.Seed, Forks: append(append([]Fork(nil), s.Path.Forks[:i]...), s.Path.Forks[i+1:]...)}
			if len(q.Forks) == 0 {
				q.Forks = nil
			}
			if try(q, s.Faults, s.FaultPhase, false) {
				changed = true
			}
		}
	}
	// Fault events, a class at a time.
	var classes []string
	for _, e := range s.Result.faults {
		if !slices.Contains(classes, e.class) {
			classes = append(classes, e.class)
		}
	}
	for _, c := range classes {
		var ns []int
		for _, e := range s.Result.faults {
			if e.class == c {
				ns = append(ns, e.n)
			}
		}
		try(s.Path.dropping(ns), s.Faults, s.FaultPhase, true)
	}
	// Single fault events, ddmin: drop each of n chunks of the events left;
	// on a success start over with one chunk fewer, else split finer.
	left := func() []int {
		var ns []int
		for _, e := range s.Result.faults {
			ns = append(ns, e.n)
		}
		return ns
	}
	for ev, n := left(), 2; len(ev) > 0 && s.Tries < budget; {
		n = min(n, len(ev))
		size := (len(ev) + n - 1) / n
		cut := false
		for i := 0; i < len(ev) && s.Tries < budget; i += size {
			if try(s.Path.dropping(ev[i:min(i+size, len(ev))]), s.Faults, s.FaultPhase, true) {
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
	if k := len(s.Result.faults); k > 0 {
		if end := s.Result.faults[k-1].at.Truncate(time.Millisecond) + 2*time.Millisecond; end < s.FaultPhase {
			try(s.Path, s.Faults, end, false)
		}
	}
	for s.FaultPhase > time.Millisecond && try(s.Path, s.Faults, s.FaultPhase/2, false) {
	}
	return s
}

// dropping is p with the fault events ns dropped too, the list sorted.
func (p Path) dropping(ns []int) Path {
	q := Path{Seed: p.Seed, Forks: p.Forks, Drop: slices.Clone(p.Drop)}
	for _, n := range ns {
		if !slices.Contains(q.Drop, n) {
			q.Drop = append(q.Drop, n)
		}
	}
	slices.Sort(q.Drop)
	return q
}

// faultNames lists the fault classes on, in Faults' field order.
func faultNames(f Faults) string {
	v := reflect.ValueOf(f)
	var on []string
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).Kind() == reflect.Bool && v.Field(i).Bool() {
			on = append(on, v.Type().Field(i).Name)
		}
	}
	return "{" + strings.Join(on, ", ") + "}"
}
