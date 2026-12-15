package dsttest

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// whyShadow is a user fault whose effect takes the one host "a" it can
// reach: once a is marked, its later events find no target (so they are
// no FaultLog entry); drop the effective one and the next takes effect.
var (
	whyShadow = fault.Scheduled("why.shadow", fault.Every(300*time.Millisecond, 500*time.Millisecond),
		fault.AllHosts().Where(func(h fault.Host) bool {
			ht, ok := h.(hostT)
			return ok && h.Name() == "a" && !whyMarked.Has(ht.m.h)
		}),
		func(h fault.Host, _ *fault.Injection) fault.Undo {
			ht := h.(hostT)
			whyMarked.Add(ht.m.h)
			return fault.Undo{}
		}, fault.OffShare(0))
	whyMarked whySet
)

type whySet struct {
	mu sync.Mutex
	m  map[*Harness]bool
}

func (s *whySet) Has(h *Harness) bool { s.mu.Lock(); defer s.mu.Unlock(); return s.m[h] }
func (s *whySet) Add(h *Harness) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[*Harness]bool{}
	}
	s.m[h] = true
}

// shadowRun fails when a's mark was made; the fault phase is `phase` long.
func shadowRun(phase time.Duration) (Options, func(h *Harness)) {
	o := Options{Faults: alwaysOn().With(whyShadow), FaultPhase: phase, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1, inProcess: true}
	return o, func(h *Harness) {
		h.Host("a", func(w *dst.World) {
			for {
				w.Sleep(time.Millisecond)
			}
		})
		h.Final("a never marked", func(*dst.World) error {
			if whyMarked.Has(h) {
				return errors.New("a was marked")
			}
			return nil
		})
	}
}

// needsReplay replays n.Path with its call log, and returns the numbered
// faults that took effect, "event 3" / "call 2", and how it ended.
func needsReplay(t *testing.T, run whyRunner, path string) (map[string]bool, Result) {
	t.Helper()
	p, err := ParsePath(path)
	if err != nil {
		t.Fatal(err)
	}
	r := run.Run([]Path{p}, variant{CallLog: true})[0]
	eff := map[string]bool{}
	for _, e := range r.FaultLog {
		eff[fmt.Sprint("event ", e.N)] = true
	}
	for _, e := range r.CallLog {
		eff[fmt.Sprint("call ", e.N)] = true
	}
	return eff, r
}

// Verifies: [why-needs-own-faults]
// A user fault that finds its one target (host a) only once, so dropping
// the effective event lets the next one take effect. Fails if, for any
// seed, the printed path's replay doesn't fail the same way, or has a
// numbered fault that is neither named Needed nor Unsettled (the old
// answer, "none of its 1 numbered faults", for a replay with another fault
// in it); if no seed shows a fault that took effect only after drops
// (Needed, New) or one the three rounds didn't settle; or if a settled answer
// (no Unsettled) names a different set than the replay has.
func TestWhyNeedsOwnFaults(t *testing.T) {
	sawNew, sawUnsettled := false, false
	for _, phase := range []time.Duration{800 * time.Millisecond, 1500 * time.Millisecond} {
		for seed := uint64(1); seed <= 8; seed++ {
			o, setup := shadowRun(phase)
			run := newRunner(t, o, setup)
			p, _ := ParsePath(fmt.Sprint(seed))
			r := run.Run([]Path{p}, variant{CallLog: true})[0]
			if r.Err == nil {
				run.Close()
				continue
			}
			n := whyNeeds(run, p, r, false, 100)
			eff, rr := needsReplay(t, run, n.Path)
			run.Close()
			if !sameWay(r, rr, false) {
				t.Errorf("phase %v seed %d: path %s doesn't fail the same way: %v", phase, seed, n.Path, rr.Err)
			}
			named := map[string]bool{}
			for _, f := range append(slices.Clone(n.Needed), n.Unsettled...) {
				named[fmt.Sprint(f.Kind, " ", f.N)] = true
				sawNew = sawNew || f.New
			}
			sawUnsettled = sawUnsettled || len(n.Unsettled) > 0
			if !maps.Equal(eff, named) {
				t.Errorf("phase %v seed %d: path %s has faults %v take effect; the answer names %v (needed %+v, unsettled %+v)", phase, seed, n.Path, eff, named, n.Needed, n.Unsettled)
			}
		}
	}
	if !sawNew || !sawUnsettled {
		t.Errorf("no fixture seed showed a fault that took effect after drops (%v) and one the rounds left unsettled (%v)", sawNew, sawUnsettled)
	}
}

// pointRun fails when the fault point "svc.op" fails a call of host a:
// fault points aren't numbered, so the failure needs something dst why
// can't drop.
func pointRun() (Options, func(h *Harness)) {
	o := Options{Faults: fault.Enable(fault.Points), Points: map[string]Point{"svc.": {Fail: 0.02}}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1, inProcess: true}
	return o, func(h *Harness) {
		h.Host("a", func(w *dst.World) {
			for {
				if dst.Inject(w, "svc.op") == dst.Fail || dst.Buggify(w, "svc.knob") {
					h.Fail(errors.New("a point fired"))
				}
				w.Sleep(time.Millisecond)
			}
		})
	}
}

// Verifies: [why-needs-points]
// A failure caused by dst.Inject and Buggify points alone: Fails if "what
// it needs" doesn't count their firings and name them (dst why can't drop
// them), or counts some in a run that has none (the shadow fixture).
func TestWhyNeedsCountsPoints(t *testing.T) {
	saw := 0
	for seed := uint64(1); seed <= 30 && saw < 3; seed++ {
		o, setup := pointRun()
		run := newRunner(t, o, setup)
		p, _ := ParsePath(fmt.Sprint(seed))
		r := run.Run([]Path{p}, variant{CallLog: true})[0]
		if r.Err != nil {
			saw++
			n := whyNeeds(run, p, r, false, 100)
			if n.Of != 0 || n.Points == 0 || len(n.PointNames) == 0 {
				t.Errorf("seed %d fails by fault points (coverage %v): needs %+v", seed, r.Coverage, *n)
			}
		}
		run.Close()
	}
	if saw == 0 {
		t.Fatal("no seed of 30 failed by a fault point")
	}
	// The shadow fixture has none: it must count none.
	o, setup := shadowRun(800 * time.Millisecond)
	run := newRunner(t, o, setup)
	defer run.Close()
	p, _ := ParsePath("1")
	r := run.Run([]Path{p}, variant{CallLog: true})[0]
	if n := whyNeeds(run, p, r, false, 100); n.Points != 0 {
		t.Errorf("a run with no fault points counts %d", n.Points)
	}
}

// noOwnCheck is a runner that, as the wall budget would, does not run the
// reduced run that looks for faults of its own (the one asking for the
// call log).
type noOwnCheck struct{ whyRunner }

func (n noOwnCheck) Run(paths []Path, v variant) []Result {
	if v.CallLog {
		out := make([]Result, len(paths))
		for i := range out {
			out[i].notRun = true
		}
		return out
	}
	return n.whyRunner.Run(paths, v)
}

// Verifies: [why-needs-own-faults]
// Fails if "what it needs", on a run that fails whatever its faults do,
// when the wall budget stops the search before the reduced run's own
// faults are looked at, doesn't say so (OwnUnchecked, Wall); or says it
// when that check ran (a settled answer, which has Needed empty and
// neither flag).
func TestWhyNeedsOwnFaultsUnchecked(t *testing.T) {
	o, setup := shadowRun(1500 * time.Millisecond)
	always := func(h *Harness) {
		setup(h)
		h.Final("always", func(*dst.World) error { return errors.New("fails whatever the faults do") })
	}
	run := newRunner(t, o, always)
	defer run.Close()
	for seed := uint64(1); seed <= 8; seed++ {
		p, _ := ParsePath(fmt.Sprint(seed))
		r := run.Run([]Path{p}, variant{CallLog: true})[0]
		if r.Err == nil || len(r.FaultLog) == 0 {
			continue
		}
		if n := whyNeeds(noOwnCheck{run}, p, r, false, 100); !n.OwnUnchecked || !n.Wall || len(n.Needed) != 0 {
			t.Errorf("seed %d, reduced run not run: %+v", seed, *n)
		}
		if n := whyNeeds(run, p, r, false, 100); n.OwnUnchecked || n.Wall {
			t.Errorf("seed %d, whole search: %+v", seed, *n)
		}
		return
	}
	t.Fatal("no seed failed with a fault firing")
}
