package sched

import "testing"

// noObs is an observer that records nothing, for TestReleaseDropsObserver.
type noObs struct{}

func (noObs) Acquire(*Task, uint64, LockKind, bool) {}
func (noObs) Release(*Task, uint64)                 {}
func (noObs) TaskEnd(*Task)                         {}
func (noObs) MachineCrashed(*Machine)               {}

// Verifies: [lockdep-no-lock-retention]
// Fails if: Release leaves the run's lock observer on the scheduler. A
// lock the run touched points at its scheduler (dst.Mutex.s), so the
// observer is the path from any such lock to the run's detector: with
// the observer left on, the detector -- its graphs, findings and held
// sets -- outlives the run for as long as one lock of the run lives.
func TestReleaseDropsObserver(t *testing.T) {
	s := New(Options{Seed: 1})
	s.SetLockObserver(noObs{})
	s.Shutdown()
	if !s.Release() {
		t.Fatal("Release did not let go of the run")
	}
	if s.lockObs != nil {
		t.Fatal("Release left the run's lock observer reachable: the run's detector outlives it")
	}
}
