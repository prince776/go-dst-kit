package fault

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"time"
)

type schedKind int

const (
	schedEvery schedKind = iota
	schedPeriodic
	schedOnce
	schedAtBoot
	schedAfter
)

// A Schedule is when a scheduled fault fires. It is also a Param, so Set
// can replace a declaration's.
type Schedule struct {
	kind   schedKind
	lo, hi time.Duration
	marker string
	burstN int
	within time.Duration
	// per run
	mean    time.Duration
	fired   bool
	pending []time.Duration
}

func (s Schedule) apply(p *params) { p.sched = &s }

// Every fires at random intervals: exponential gaps whose mean is drawn
// per run, uniformly in [lo, hi].
func Every(lo, hi time.Duration) Schedule { return Schedule{kind: schedEvery, lo: lo, hi: hi} }

// Periodic fires every d exactly.
func Periodic(d time.Duration) Schedule { return Schedule{kind: schedPeriodic, lo: d, hi: d} }

// Once fires once, at a time drawn uniformly in [lo, hi) into the fault
// phase.
func Once(lo, hi time.Duration) Schedule { return Schedule{kind: schedOnce, lo: lo, hi: hi} }

// AtBoot fires on a host each time it restarts during the fault phase
// (its target is that host; the chooser filters it).
func AtBoot() Schedule { return Schedule{kind: schedAtBoot} }

// After fires just after each time the marker is reached during the
// fault phase: a Sometimes marker called, a Harness.Mark, or a name the
// runner records.
func After(marker string) Schedule { return Schedule{kind: schedAfter, marker: marker} }

// Burst makes each turn n injections, spread uniformly within the window
// from the turn.
func (s Schedule) Burst(n int, within time.Duration) Schedule {
	s.burstN, s.within = n, within
	return s
}

func (s *Schedule) forRun(settings *rand.Rand, run Run) *Schedule {
	b := *s
	b.pending = nil
	switch b.kind {
	case schedEvery:
		b.mean = time.Duration(uniform(settings, float64(b.lo), float64(b.hi)))
	case schedPeriodic:
		b.mean = b.lo
	}
	return &b
}

// next is the wait to the next injection.
func (s *Schedule) next(r *rand.Rand) (time.Duration, bool) {
	if len(s.pending) > 0 {
		d := s.pending[0]
		s.pending = s.pending[1:]
		return d, true
	}
	var d time.Duration
	switch s.kind {
	case schedEvery:
		d = exp(r, s.mean)
	case schedPeriodic:
		d = s.mean
	case schedOnce:
		if s.fired {
			return 0, false
		}
		s.fired = true
		d = Uniform(r, s.lo, s.hi)
	default:
		return 0, false
	}
	if s.burstN > 1 {
		offs := make([]time.Duration, s.burstN-1)
		for i := range offs {
			offs[i] = Uniform(r, 0, s.within)
		}
		slices.Sort(offs)
		last := time.Duration(0)
		for _, o := range offs {
			s.pending = append(s.pending, o-last)
			last = o
		}
	}
	return d, true
}

func (s *Schedule) describe() string {
	var out string
	switch s.kind {
	case schedEvery:
		out = "every ~" + short(s.mean)
	case schedPeriodic:
		out = "every " + short(s.mean)
	case schedOnce:
		out = "once, " + short(s.lo) + " to " + short(s.hi) + " in"
	case schedAtBoot:
		out = "at each restart"
	case schedAfter:
		out = fmt.Sprintf("after %q", s.marker)
	}
	if s.burstN > 1 {
		out += fmt.Sprintf(", %d at a time within %s", s.burstN, short(s.within))
	}
	return out
}
