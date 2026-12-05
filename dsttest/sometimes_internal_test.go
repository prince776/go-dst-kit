package dsttest

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// required declares three behaviours: one nothing reaches, one whose
// marker a single seed in five calls once, and one the runner records
// (a host's power-off by the test's own code). It also Marks a fourth in
// one seed in five, which nothing requires.
func required(h *Harness) {
	h.Sometimes("this never happens")
	once := h.Sometimes("one seed in five, once")
	h.Sometimes("host powered off")
	a := h.Host("a", func(w *dst.World) {})
	h.Go(func(w *dst.World) {
		if h.Seed()%5 == 0 {
			once()
		}
		if h.Seed()%5 == 1 {
			h.Mark("marked, not required")
		}
		w.Sleep(time.Millisecond)
		a.PowerOff()
		a.PowerOn()
	})
}

// Verifies: [expected-coverage]
// Fails if: a declared behaviour no seed reached isn't reported (Sweep's
// NeverHappened, Run's error with its wording); one whose marker one seed
// called once, or a name the runner recorded, is reported; the marker's
// call isn't counted; a Mark during the run isn't counted, or panics; or
// a single run (-dst.seed) fails for a behaviour it didn't reach.
func TestExpectedCoverage(t *testing.T) {
	opts := Options{Seeds: 5, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, inProcess: true}
	rep := Sweep(t, opts, required)
	if strings.Join(rep.NeverHappened, "|") != "this never happens" || rep.OK() {
		t.Fatalf("NeverHappened = %q (OK %v), want only \"this never happens\"", rep.NeverHappened, rep.OK())
	}
	if rep.Coverage["one seed in five, once"] != 1 || rep.CoverageSeeds["one seed in five, once"] != 1 {
		t.Fatalf("the marker's one call counted %d times in %d seeds, want 1 in 1", rep.Coverage["one seed in five, once"], rep.CoverageSeeds["one seed in five, once"])
	}
	if rep.Coverage["marked, not required"] != 1 {
		t.Fatalf("the one Mark counted %d times, want 1", rep.Coverage["marked, not required"])
	}

	tb := &fakeTB{TB: t}
	Run(tb, opts, required)
	if len(tb.errs) != 1 || tb.errs[0] != `no seed ever reached "this never happens": the sweep never tested it` {
		t.Fatalf("Run reported %q", tb.errs)
	}

	prev := *flagSeed
	*flagSeed = 1 // a seed whose marker isn't called
	defer func() { *flagSeed = prev }()
	tb = &fakeTB{TB: t}
	if one := Run(tb, opts, required); len(tb.errs) != 0 || len(one.NeverHappened) != 0 || one.Coverage["one seed in five, once"] != 0 {
		t.Fatalf("a single-seed replay reported %q, NeverHappened %q", tb.errs, one.NeverHappened)
	}
}

// Verifies: [sometimes-in-setup]
// Fails if: Sometimes called from a goroutine after setup returned
// doesn't fail the run with a panic naming the behaviour, or Sometimes
// called in setup does.
func TestSometimesOnlyInSetup(t *testing.T) {
	opts := Options{FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}
	late := RunSeed(1, opts, func(h *Harness) {
		h.Go(func(w *dst.World) {
			w.Sleep(time.Millisecond)
			h.Sometimes("declared too late")()
		})
	}, nil)
	if late.Err == nil || !strings.Contains(late.Err.Error(), `Harness.Sometimes("declared too late") called after setup returned`) {
		t.Fatalf("Sometimes after setup: %v", late.Err)
	}
	if ok := RunSeed(1, opts, func(h *Harness) { h.Sometimes("declared in setup")() }, nil); ok.Err != nil {
		t.Fatalf("Sometimes in setup: %v", ok.Err)
	}
}

// Verifies: [expected-coverage]
// Each kind of name the runner records is required by declaring it, its
// marker unused: a fault's injection, a fault point's outcome, a Buggify
// point's firing, a host's event, a component's sim.Env.Mark.
// Fails if: a sweep that reached one reports it never happened, or one
// that didn't (the fault off, the point or Buggify silenced, no
// power-off, no Mark) passes.
func TestSometimesRequiresRunnerMarkers(t *testing.T) {
	type kind struct {
		name string
		opts func(on bool) Options
	}
	base := Options{Seeds: 3, FaultPhase: 2 * time.Second, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1, inProcess: true}
	points := func(name string, p Point) func(on bool) Options {
		return func(on bool) Options {
			o := base
			o.Faults = fault.Enable(fault.Points)
			if !on {
				p = Point{} // silenced
			}
			o.Points = map[string]Point{name: p}
			return o
		}
	}
	kinds := []kind{
		{"fault: host.pause", func(on bool) Options {
			o := base
			if on {
				o.Faults = fault.Enable("host.pause").Set("host.pause", fault.OffShare(0))
			}
			return o
		}},
		{"point svc.op: fail", points("svc.op", Point{Fail: 1})},
		{"buggify svc.knob", points("svc.knob", Point{Fire: 1})},
		{"host powered off", nil},
		{"component ready", nil},
	}
	for _, k := range kinds {
		for _, on := range []bool{true, false} {
			o := base
			if k.opts != nil {
				o = k.opts(on)
			}
			rep := Sweep(t, o, func(h *Harness) {
				h.Sometimes(k.name) // the runner records it: no marker call
				m := h.Host("m", func(w *dst.World) {
					for h.Phase() == Faulty {
						dst.Inject(w, "svc.op")
						dst.Buggify(w, "svc.knob")
						w.Sleep(time.Millisecond)
					}
				}, Device("part", func(env sim.Env) int {
					if on && k.name == "component ready" {
						env.Mark("component ready")
					}
					return 0
				}))
				h.Go(func(w *dst.World) {
					if on && k.name == "host powered off" {
						m.PowerOff()
						m.PowerOn()
					}
				})
			})
			if len(rep.Failed) > 0 {
				t.Fatalf("%s (on %v): %v", k.name, on, rep.Failed[0].Err)
			}
			if never := slices.Contains(rep.NeverHappened, k.name); never == on {
				t.Errorf("%s, reached %v: NeverHappened %q", k.name, on, rep.NeverHappened)
			}
		}
	}
}
