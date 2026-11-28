package dsttest

import (
	"fmt"
	"reflect"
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

// String is a one-line summary: the shrunk path, the fault classes left,
// the fault phase, and the steps against the original's.
func (s Shrunk) String() string {
	return fmt.Sprintf("path %v, faults %s, fault phase %v: %d steps (from %d), %d tries",
		s.Path, faultNames(s.Faults), s.FaultPhase, s.Result.Steps, s.From.Steps, s.Tries)
}

// Shrink looks for a smaller run that fails the way path p does (the same
// Signature), to make a failure quicker to understand: it switches off
// fault classes one at a time, drops forks one at a time (the last first),
// and halves the fault phase, keeping each change under which the run
// still fails the same way, and repeats until a round changes nothing or
// budget runs are spent. If p passes, Shrink returns it as it is.
//
// A class dropped is one the failure doesn't need. A class kept is weak
// evidence it does: switching a class off can reshape the rest of the run
// (classes don't all draw from streams of their own; on memberlist,
// switching off disk classes the system never touches changed the run),
// so the run without it may fail differently or not at all for reasons
// unrelated to that class. Nor does Shrink shorten a run within the
// classes kept: it drops no single fault events.
//
// Verified:
//   - [shrink-keeps-failure] The shrunk run fails with the original's
//     Signature on replay, and has no more fault classes, forks or fault
//     phase than the original; a class or fork the failure needs is kept.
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
	try := func(p Path, f Faults, phase time.Duration) bool {
		if s.Tries >= budget {
			return false
		}
		r := run(p, f, phase)
		if r.Err == nil || Signature(r.Err) != sig {
			return false
		}
		s.Path, s.Faults, s.FaultPhase, s.Result = p, f, phase, r
		return true
	}
	for changed := true; changed && s.Tries < budget; {
		changed = false
		// Fault classes, in Faults' field order.
		v := reflect.ValueOf(&s.Faults).Elem()
		for i := 0; i < v.NumField(); i++ {
			if v.Field(i).Kind() != reflect.Bool || !v.Field(i).Bool() {
				continue
			}
			f := s.Faults
			reflect.ValueOf(&f).Elem().Field(i).SetBool(false)
			if try(s.Path, f, s.FaultPhase) {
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
			if try(q, s.Faults, s.FaultPhase) {
				changed = true
			}
		}
		// The fault phase, halved while it still fails.
		for s.FaultPhase > time.Millisecond && try(s.Path, s.Faults, s.FaultPhase/2) {
			changed = true
		}
	}
	return s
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
