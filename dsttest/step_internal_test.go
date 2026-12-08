package dsttest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

var errStepBefore, errStepAfter = errors.New("before"), errors.New("after")

var stepErrs = dst.Errors{Before: func() error { return errStepBefore }, After: func() error { return errStepAfter }}

// stepName names a Call's outcome: its effects ("1", "12", "123") and
// its error.
func stepName(eff string, err error) string {
	switch {
	case err == nil:
		return eff + " nil"
	case errors.Is(err, errStepBefore):
		return eff + " before"
	case errors.Is(err, errStepAfter):
		return eff + " after"
	case errors.Is(err, context.DeadlineExceeded):
		return eff + " deadline"
	}
	return eff + " " + err.Error()
}

// stepCall calls point "svc.op", whose operation has effects 1, 2 and 3
// with a Step between each; honour false ignores Step's error. trace,
// if given, gets what each Step returned: "." for nil, "x" for
// ErrStopped, "?" for any other error.
func stepCall(w *dst.World, ctx context.Context, steps, honour bool, trace ...*string) string {
	eff := ""
	// step takes the World the operation runs on: the service host's for a
	// call that crossed to one, the caller's otherwise (its context's, not
	// the caller's captured one).
	step := func(ow *dst.World, name string) error {
		err := dst.Step(ow, name)
		for _, r := range trace {
			switch {
			case err == nil:
				*r += "."
			case errors.Is(err, dst.ErrStopped):
				*r += "x"
			default:
				*r += "?"
			}
		}
		return err
	}
	_, err := dst.Call(w, ctx, "svc.op", stepErrs, func(opCtx context.Context) (struct{}, error) {
		ow := dst.FromContext(opCtx)
		eff += "1"
		if steps {
			if err := step(ow, "s1"); err != nil && honour {
				return struct{}{}, err
			}
		}
		eff += "2"
		if steps {
			if err := step(ow, "s2"); err != nil && honour {
				return struct{}{}, err
			}
		}
		eff += "3"
		return struct{}{}, nil
	})
	return stepName(eff, err)
}

// Verifies: [steps-stop-there]
// Fails if a call chosen to stop (Point.Stop 1) has effects past the
// Step that stopped it, or returns other than Errors.Before; one no Step
// stopped doesn't end as FailAfter (all effects, Errors.After); a stop
// doesn't come at either Step, or no call goes through to the end; a stop
// that crashes the service host (StopCrash 1) doesn't kill its process
// and leave the caller without a reply (ctx.Err()); or (cooperative) an
// operation that ignores Step's error doesn't run on, or a Step after the
// one that stopped the call doesn't return ErrStopped too.
func TestStepsStopThere(t *testing.T) {
	seen := map[string]int{}
	ignoring := map[string]int{}
	afterStop := map[string]int{} // each ignoring call's Steps: "." nil, "x" ErrStopped
	crashed := map[string]int{}
	for seed := uint64(1); seed <= 10; seed++ {
		o := Options{Faults: fault.Enable(fault.Points), Points: map[string]Point{"svc.op": {Stop: 1}}, FaultPhase: time.Second, RecoveryPhase: 50 * time.Millisecond, DeterminismChecks: -1}
		res := runSeed(seed, o, func(h *Harness) {
			h.Host("a", func(w *dst.World) {
				for h.Phase() == Faulty {
					seen[stepCall(w, context.Background(), true, true)]++
					var errs string
					ignoring[stepCall(w, context.Background(), true, false, &errs)]++
					afterStop[errs]++
					w.Sleep(10 * time.Millisecond)
				}
			}, NeverCrash())
		}, nil)
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
		o.Points = map[string]Point{"svc.op": {Stop: 1, StopCrash: 1}}
		res = runSeed(seed, o, func(h *Harness) {
			svc := h.Service("svc", func(w *dst.World) { w.Sleep(time.Hour) })
			h.Host("a", func(w *dst.World) {
				for h.Phase() == Faulty {
					ctx, cancel := dst.WithTimeout(w, context.Background(), 30*time.Millisecond)
					got := stepCall(w, ctx, true, true)
					cancel()
					crashed[fmt.Sprintf("%s dead %v", got, svc.Dead())]++
					w.Sleep(10 * time.Millisecond)
				}
			}, NeverCrash())
		}, nil)
		if res.Err != nil {
			t.Fatalf("seed %d, crashing: %v", seed, res.Err)
		}
	}
	// "123 nil": the point's first call (it hadn't stepped yet), or one
	// at the fault phase's end.
	for k := range seen {
		if !slices.Contains([]string{"1 before", "12 before", "123 after", "123 nil"}, k) {
			t.Errorf("a call ended %q (%d times)", k, seen[k])
		}
	}
	for _, k := range []string{"1 before", "12 before", "123 after"} {
		if seen[k] == 0 {
			t.Errorf("no call ended %q: %v", k, seen)
		}
	}
	if ignoring["123 before"] == 0 {
		t.Errorf("an operation ignoring Step's error didn't run on (the stop is cooperative): %v", ignoring)
	}
	for k := range afterStop {
		if !slices.Contains([]string{"..", ".x", "xx"}, k) {
			t.Errorf("an operation's Steps returned %q (%d times): after a stop, every Step must return ErrStopped", k, afterStop[k])
		}
	}
	if afterStop["xx"] == 0 {
		t.Errorf("no call stopped at its first Step and took another: %v", afterStop)
	}
	for k := range crashed {
		if !slices.Contains([]string{"1 deadline dead true", "12 deadline dead true", "123 after dead false", "123 nil dead false", " before dead true"}, k) {
			t.Errorf("a crashing call ended %q (%d times)", k, crashed[k])
		}
	}
	if crashed["1 deadline dead true"]+crashed["12 deadline dead true"] == 0 {
		t.Errorf("no stop crashed the service: %v", crashed)
	}
}

// Verifies: [step-quiet]
// Fails if a run whose point's calls take Steps but don't stop (Stop 0;
// the point failing and failing after in some calls) differs from the
// same run without the Steps: its fingerprint, any call's outcome, or the
// program's draws from its Rand after it; or
// a Step outside a Call's operation returns an error.
func TestStepQuiet(t *testing.T) {
	for seed := uint64(1); seed <= 5; seed++ {
		var outs [2][]string
		var fps [2]uint64
		for i, steps := range []bool{false, true} {
			o := Options{Faults: fault.Enable(fault.Points), Points: map[string]Point{"svc.op": {Fail: 0.2, FailAfter: 0.1}}, FaultPhase: 500 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond, DeterminismChecks: -1}
			res := runSeed(seed, o, func(h *Harness) {
				h.Host("a", func(w *dst.World) {
					for h.Phase() == Faulty {
						if steps {
							if err := dst.Step(w, "outside a call"); err != nil {
								h.Fail(fmt.Errorf("a Step outside a Call: %v", err))
							}
						}
						// the outcome, and the program's next draw (a Step drew none)
						outs[i] = append(outs[i], fmt.Sprintf("%s %d", stepCall(w, context.Background(), steps, true), w.Rand().Uint64()))
						w.Sleep(5 * time.Millisecond)
					}
				}, NeverCrash())
			}, nil)
			if res.Err != nil {
				t.Fatalf("seed %d: %v", seed, res.Err)
			}
			fps[i] = res.Fingerprint
		}
		if fps[0] != fps[1] || !slices.Equal(outs[0], outs[1]) || len(outs[0]) == 0 {
			t.Fatalf("seed %d: with Steps the run differs: fingerprint %x vs %x; outcomes %v vs %v", seed, fps[0], fps[1], outs[0], outs[1])
		}
	}
}

// Verifies: [step-real]
// Fails if, in the real World, Step returns an error, or a Call whose
// operation takes Steps doesn't return the operation's result.
func TestStepReal(t *testing.T) {
	w := dst.Current()
	if dst.Simulated(w) {
		t.Fatal("not the real World")
	}
	if err := dst.Step(w, "x"); err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got := stepCall(w, context.Background(), true, true); got != "123 nil" {
		t.Fatalf("a real Call: %s", got)
	}
}
