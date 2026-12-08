package dsttest

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Verifies: [nondeterminism-located] (the reruns agree)
// A seed decided by process-wide state is nondeterministic (its rerun
// takes the state later), but its pinpoint reruns record the same steps:
// the counter moves the run's outcome, not its schedule, so the runs
// agree step for step and there is nothing to locate. More batches run
// (up to twelve reruns), and the report says why: the reruns all played
// the same in this process. Fails if the seed isn't reported
// nondeterministic, the report claims a first difference or two bundles,
// or it doesn't say the reruns agreed.
func TestNondeterminismUnlocatable(t *testing.T) {
	var attempts, finals atomic.Int64
	setup := func(h *Harness) {
		var took int
		h.Go(func(w *dst.World) {
			took = int(attempts.Add(1) % 8) // package-level state: an escape
			w.Sleep(time.Millisecond)
		})
		h.Final("took", func(*dst.World) error {
			finals.Add(1) //dst:ok setup-state: the test runs in process (InProcessForTest); it counts runs across the sweep
			return fmt.Errorf("took %d", took)
		})
	}
	tb := &fakeTB{TB: t}
	opts := Options{Seeds: 2, DeterminismChecks: 2, KeepGoing: true, inProcess: true, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}
	rep := Sweep(tb, opts, setup)
	if len(rep.Nondeterministic) == 0 {
		t.Fatalf("no seed found nondeterministic: the test proves nothing")
	}
	for _, d := range rep.Nondeterministic {
		if strings.Contains(d.At, "first difference at step") {
			t.Errorf("reruns that agreed got a located first difference:\n%v", d)
		}
		if strings.Contains(d.At, "dst diff") {
			t.Errorf("reruns that agreed kept two bundles:\n%v", d)
		}
		if !strings.Contains(d.At, "the pinpoint reruns all played the same in this process") {
			t.Errorf("the report doesn't say why there is no location:\n%v", d)
		}
	}
	// Each seed ran once, was rerun once, and was pinpoint-rerun twelve
	// times (three batches, none disagreeing): the bounded retry. The
	// workload's Final check runs in every one of them.
	if got := finals.Load(); got != 2*(1+1+12) {
		t.Errorf("the runs made = %d, want 2 seeds × (1 run + 1 rerun + 12 pinpoint reruns)", got)
	}
}
