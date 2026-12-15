package dsttest

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
)

func breakSetup(h *Harness) {
	for _, n := range []string{"a", "b"} {
		h.Host(n, func(w *dst.World) {
			for i := 0; i < 30; i++ {
				w.Sleep(time.Duration(1+w.Rand().IntN(3)) * time.Millisecond)
			}
		}, NeverCrash())
	}
}

// Verifies: [breakat-stops-there]
// Fails if, with a break at step N, the hook doesn't run exactly once, at
// step N, on the goroutine of the task the step log says took step N
// (before it ran any of the step); if the break changes the run's
// fingerprint; or if, with a break, a task held in its own code past
// StallWarn, BusyAfter and the watchdog (a user stepping through it in
// the debugger) is warned about or fails the run, where without the break
// it fails (against vacuity).
func TestBreakAtStopsThere(t *testing.T) {
	opts := Options{FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, StallWarn: 20 * time.Millisecond, BusyAfter: 20 * time.Millisecond}
	ref := opts
	ref.recordSteps = true
	r0 := RunPath(Path{Seed: 7}, ref, breakSetup, nil)
	if r0.Err != nil || r0.Steps < 20 {
		t.Fatalf("reference run: %v, %d steps", r0.Err, r0.Steps)
	}
	for _, n := range []uint64{1, r0.Steps / 2, r0.Steps} {
		o := opts
		o.breakAt = n
		var calls, step uint64
		var task string
		var own bool
		o.onBreak = func() {
			calls++
			me := sched.CurrentTask() // this goroutine's task (by goroutine id)
			s := me.Sched()
			step, task = s.Steps(), s.Running().String()
			own = me == s.Running()
		}
		r := RunPath(Path{Seed: 7}, o, breakSetup, nil)
		if calls != 1 || step != n || !own {
			t.Fatalf("break at %d: %d calls, at step %d, on the task's goroutine %v", n, calls, step, own)
		}
		if want := r0.stepLog[n-1].Task; task != want {
			t.Fatalf("break at %d: task %q, the step log's %q", n, task, want)
		}
		if r.Fingerprint != r0.Fingerprint || r.Err != nil {
			t.Fatalf("break at %d: fingerprint %016x (without %016x), err %v", n, r.Fingerprint, r0.Fingerprint, r.Err)
		}
	}

	// Stepping through the task's own code in the debugger after the
	// break: the task keeps the baton in its frames, in real time.
	var hold time.Duration // how long the "user" holds the task
	stepping := func(h *Harness) {
		h.Host("a", func(w *dst.World) {
			for i := 0; i < 10; i++ {
				w.Sleep(time.Millisecond)
				if i == 5 {
					time.Sleep(hold) // the user, in dlv
				}
			}
		}, NeverCrash())
	}
	o := opts
	o.watchdog = 100 * time.Millisecond
	// Without a break, a task held past the watchdog fails the run. How
	// long that takes depends on the machine's load (the watchdog is a
	// real-time poll), so the hold grows until the watchdog trips, up to
	// a generous cap.
	var tripped bool
	for hold = 300 * time.Millisecond; hold <= 10*time.Second; hold *= 2 {
		if r := RunPath(Path{Seed: 7}, o, stepping, nil); r.Err != nil {
			tripped = true
			break
		}
	}
	if !tripped {
		t.Fatalf("vacuous: without a break, a task held %v never trips a 100ms watchdog", hold)
	}
	o.breakAt, o.onBreak = 1, func() {}
	if r := RunPath(Path{Seed: 7}, o, stepping, nil); r.Err != nil || len(r.Warnings) > 0 {
		t.Fatalf("with a break, the debugger's pause was reported: err %v, warnings %v", r.Err, r.Warnings)
	}
}

// -dst.breakat stops in a debugger: without one, runtime.Breakpoint
// traps, in the task's goroutine as it takes the baton. In a sweep the
// flag is refused. Fails if the child doesn't trap there, or a sweep
// accepts the flag.
func TestBreakAtFlag(t *testing.T) {
	if os.Getenv("DSTTEST_BREAKAT_CHILD") != "" {
		Run(t, Options{FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond}, breakSetup)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBreakAtFlag$", "-test.count=1", "-dst.seed=7", "-dst.breakat=5", "-dst.corpus=false")
	cmd.Env = append(os.Environ(), "DSTTEST_BREAKAT_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "SIGTRAP") || !strings.Contains(string(out), "breakHere") {
		t.Fatalf("-dst.breakat=5 didn't trap in a task: %v\n%s", err, tail(string(out), 3000))
	}
	cmd = exec.Command(os.Args[0], "-test.run=^TestBreakAtFlag$", "-test.count=1", "-dst.breakat=5", "-dst.corpus=false")
	cmd.Env = append(os.Environ(), "DSTTEST_BREAKAT_CHILD=1")
	out, err = cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "-dst.breakat needs -dst.seed or -dst.path") {
		t.Fatalf("a sweep took -dst.breakat: %v\n%s", err, tail(string(out), 3000))
	}
}

// Verifies: [breakat-state-per-run]
// Fails if a -dst.breakat run that traps leaves its state to the next one
// in the process: after a second run whose step is past its end, the trap
// still says it was reached (which hides "the run ended before step N"),
// debugWhere still holds the first run's step, or a scheduler is kept
// after the run ended.
func TestBreakAtStatePerRun(t *testing.T) {
	prev := trap
	defer func() { trap = prev }()
	trapped := 0
	trap = func() { trapped++ }
	opts := Options{FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond}
	o := opts
	o.breakAt = 5
	RunPath(Path{Seed: 7}, o, breakSetup, nil)
	if trapped != 1 || !debugTrapped || debugWhere.Step != 5 {
		t.Fatalf("the first run: trapped %d, debugTrapped %v, where %d (want its trap at 5)", trapped, debugTrapped, debugWhere.Step)
	}
	if debugSched != nil {
		t.Errorf("the first run's scheduler is kept after it ended")
	}
	o.breakAt = 1 << 40 // past the run's end
	RunPath(Path{Seed: 7}, o, breakSetup, nil)
	if trapped != 1 || debugTrapped || debugWhere.Step != 0 || debugSched != nil {
		t.Errorf("after a run that never reached its step: trapped %d, debugTrapped %v, where %d, scheduler kept %v", trapped, debugTrapped, debugWhere.Step, debugSched != nil)
	}
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// Verifies: [debug-step-is-true]
// Fails if, with a break at step N (a step number from the first to the
// last), the end-of-step hook (stepEnded) doesn't run exactly once, on the
// task that took step N, while the scheduler is still at step N (a task that
// yields, parks or finishes ends its step once; a hook that ran at a later
// step, for another task, or twice would stop a debugger at a step it isn't
// at), or if debugWhere.Ended isn't set by then and clear before it.
func TestStepEndedOncePerTrap(t *testing.T) {
	prevT, prevE := trap, endTrap
	defer func() { trap, endTrap = prevT, prevE }()
	opts := Options{FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond}
	ref := opts
	ref.recordSteps = true
	r0 := RunPath(Path{Seed: 7}, ref, breakSetup, nil)
	if r0.Err != nil || r0.Steps < 20 {
		t.Fatalf("reference run: %v, %d steps", r0.Err, r0.Steps)
	}
	steps := []uint64{1, 2, 3, 4, 5, 6, 7, 8, r0.Steps / 2, r0.Steps - 1, r0.Steps}
	for _, n := range steps {
		var trapTask string
		var trapEndedBefore bool
		trap = func() {
			trapTask = sched.CurrentTask().String()
			trapEndedBefore = debugWhere.Ended
		}
		calls := 0
		var atStep uint64
		var task string
		var endedSet bool
		endTrap = func() {
			calls++
			// (a finishing task has left the goroutine registry: the scheduler's running task is it)
			atStep, task, endedSet = debugSched.Steps(), debugSched.Running().String(), debugWhere.Ended
		}
		o := opts
		o.breakAt = n
		RunPath(Path{Seed: 7}, o, breakSetup, nil)
		if calls != 1 || atStep != n || task != trapTask || task != r0.stepLog[n-1].Task || !endedSet || trapEndedBefore {
			t.Errorf("break at %d: stepEnded ran %d times, at step %d on %q (trapped %q, the step log's %q), Ended set %v, set at the trap %v", n, calls, atStep, task, trapTask, r0.stepLog[n-1].Task, endedSet, trapEndedBefore)
		}
	}
}
