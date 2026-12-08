package dsttest_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// skipFault is a test's own Injector: each turn picks one target with
// pick and skips it through the target's own Skipper.
type skipFault struct {
	kind string
	pick func(sys fault.System) fault.Target
}

func (f skipFault) Name() string { return "test.skip-" + f.kind }
func (f skipFault) ForRun(*rand.Rand, fault.Run) fault.Injector {
	return &skipRun{f: f}
}

type skipRun struct {
	f      skipFault
	turns  int
	noSkip bool // the target wasn't a Skipper
}

func (s *skipRun) Wait(*rand.Rand) (time.Duration, bool) { return 20 * time.Millisecond, true }
func (s *skipRun) Choose(sys fault.System, _ *rand.Rand) []fault.Target {
	if t := s.f.pick(sys); t != nil {
		return []fault.Target{t}
	}
	return nil
}
func (s *skipRun) Inject(on []fault.Target, _ *rand.Rand) fault.Undo {
	s.turns++
	sk, ok := on[0].(fault.Skipper)
	if !ok {
		s.noSkip = true
		return fault.Undo{}
	}
	sk.Skip(s.f.Name(), "busy")
	return fault.Undo{}
}
func (s *skipRun) Summary() string { return "every 20ms" }

type skipProbe struct{}

// Verifies: [skip-is-a-refusal]
// For every kind of target the runner hands a fault (a host, a service
// host, a point service, a process, a disk, a component, a link; a
// clock is no target of its own: a clock fault targets its host), a test's own fault that skips it through the target's Skip turn
// after turn: every turn is logged skipped, none is in the FaultLog or
// counted by its marker. Fails if a kind's Skip doesn't refuse (a no-op
// Skip makes the turn an injection), a kind isn't a Skipper, or (against
// vacuity) a kind's fault never gets a turn.
func TestSkipEveryTargetKind(t *testing.T) {
	first := func(name string, ts func(fault.System) []fault.Target) func(fault.System) fault.Target {
		return func(sys fault.System) fault.Target {
			for _, x := range ts(sys) {
				if name == "" || x.Name() == name {
					return x
				}
			}
			return nil
		}
	}
	hosts := func(sys fault.System) []fault.Target { return targets(sys.Hosts()) }
	kinds := []skipFault{
		{"host", first("a", hosts)},
		{"service-host", first("svc", func(sys fault.System) []fault.Target { return targets(sys.Services()) })},
		{"point-service", first("pts", func(sys fault.System) []fault.Target { return targets(sys.Services()) })},
		{"process", first("a/side", func(sys fault.System) []fault.Target { return targets(sys.Processes()) })},
		{"disk", first("a/disk", func(sys fault.System) []fault.Target { return targets(sys.Devices()) })},
		{"component", first("a/probe", func(sys fault.System) []fault.Target { return targets(sys.Devices()) })},
		{"link", first("a>b", func(sys fault.System) []fault.Target { return targets(sys.Links()) })},
	}
	for _, k := range kinds {
		t.Run(k.kind, func(t *testing.T) {
			var run *skipRun
			k := k
			f := wrapRun{k, &run}
			o := dsttest.Options{FaultPhase: 200 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1,
				Faults: fault.Mix{}.With(f)}
			var log []string
			r := dsttest.RunSeed(1, o, func(h *dsttest.Harness) {
				a := h.Host("a", loopForever, dsttest.Device("probe", func(sim.Env) *skipProbe { return &skipProbe{} }))
				h.Process(a, "side", loopForever)
				h.Host("b", loopForever)
				h.Service("svc", loopForever)
				h.Go(func(w *dst.World) {
					dst.Call(w, context.Background(), "pts.op", dst.Errors{}, func(context.Context) (int, error) { return 0, nil })
				})
			}, func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) })
			if r.Err != nil {
				t.Fatal(r.Err)
			}
			if run == nil || run.turns == 0 {
				t.Fatalf("%s: the fault never got a turn", k.kind)
			}
			if run.noSkip {
				t.Fatalf("%s: the target isn't a fault.Skipper", k.kind)
			}
			skipped := 0
			for _, l := range log {
				if strings.HasSuffix(l, "inject: "+k.Name()+": skipped (busy)") {
					skipped++
				}
			}
			if skipped != run.turns || len(r.FaultLog) != 0 || r.Coverage["fault: "+k.Name()] != 0 {
				t.Fatalf("%s: %d turns, %d logged skipped, %d in the FaultLog, marker %d", k.kind, run.turns, skipped, len(r.FaultLog), r.Coverage["fault: "+k.Name()])
			}
		})
	}
}

// wrapRun records the run's Injector for the test to read.
type wrapRun struct {
	skipFault
	out **skipRun
}

func (w wrapRun) ForRun(s *rand.Rand, run fault.Run) fault.Injector {
	in := w.skipFault.ForRun(s, run).(*skipRun)
	*w.out = in
	return in
}

func targets[T fault.Target](ts []T) []fault.Target {
	out := make([]fault.Target, len(ts))
	for i, t := range ts {
		out[i] = t
	}
	return out
}

func loopForever(w *dst.World) {
	for {
		w.Sleep(time.Millisecond)
	}
}
