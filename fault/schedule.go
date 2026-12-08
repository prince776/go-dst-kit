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
// per run, uniformly in [lo, hi], and is at least MinEveryMean (a mean
// of about zero would inject without end at one instant). It panics
// unless 0 <= lo <= hi and hi > 0 ([params-checked]).
func Every(lo, hi time.Duration) Schedule {
	if lo < 0 || hi < lo || hi <= 0 {
		panic(fmt.Sprintf("fault.Every(%v, %v): want 0 <= lo <= hi and hi > 0", lo, hi))
	}
	return Schedule{kind: schedEvery, lo: lo, hi: hi}
}

// MinEveryMean is the least mean gap Every draws for a run: one drawn
// below it (Every(0, hi) may draw about zero) is raised to it.
const MinEveryMean = time.Millisecond

// Periodic fires every d exactly. It panics unless d > 0
// ([params-checked]).
func Periodic(d time.Duration) Schedule {
	if d <= 0 {
		panic(fmt.Sprintf("fault.Periodic(%v): want a period > 0", d))
	}
	return Schedule{kind: schedPeriodic, lo: d, hi: d}
}

// Once fires once, at a time drawn uniformly in [lo, hi) into the fault
// phase. It panics unless 0 <= lo <= hi ([params-checked]).
func Once(lo, hi time.Duration) Schedule {
	if lo < 0 || hi < lo {
		panic(fmt.Sprintf("fault.Once(%v, %v): want 0 <= lo <= hi", lo, hi))
	}
	return Schedule{kind: schedOnce, lo: lo, hi: hi}
}

// AtBoot fires on a host each time it restarts during the fault phase
// (its target is that host; the chooser filters it).
func AtBoot() Schedule { return Schedule{kind: schedAtBoot} }

// After fires just after each time the marker is reached during the
// fault phase: a Sometimes marker called, a Harness.Mark, or a name the
// runner records.
func After(marker string) Schedule { return Schedule{kind: schedAfter, marker: marker} }

// Burst makes each turn n injections, spread uniformly within the window
// from the turn. It panics unless n >= 1 and within >= 0
// ([params-checked]).
func (s Schedule) Burst(n int, within time.Duration) Schedule {
	if n < 1 || within < 0 {
		panic(fmt.Sprintf("fault.Schedule.Burst(%d, %v): want n >= 1 and within >= 0", n, within))
	}
	s.burstN, s.within = n, within
	return s
}

func (s *Schedule) forRun(settings *rand.Rand, run Run) *Schedule {
	b := *s
	b.pending = nil
	switch b.kind {
	case schedEvery:
		b.mean = max(time.Duration(uniform(settings, float64(b.lo), float64(b.hi))), MinEveryMean)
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
