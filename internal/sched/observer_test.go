package sched_test

import (
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// fakeObserver records what the scheduler's lock-observer wiring
// delivers: the tasks whose goroutines ended, and the machines whose
// crash, kill or exit ran their hooks.
type fakeObserver struct {
	ends    []*sched.Task
	crashed []*sched.Machine
}

func (f *fakeObserver) Acquire(t *sched.Task, id uint64, kind sched.LockKind, tried bool) {
}
func (f *fakeObserver) Release(t *sched.Task, id uint64) {}
func (f *fakeObserver) TaskEnd(t *sched.Task)            { f.ends = append(f.ends, t) }
func (f *fakeObserver) MachineCrashed(m *sched.Machine)  { f.crashed = append(f.crashed, m) }

// Verifies: [lockdep-holder-ends], [lockdep-kills-drop-state]
// Fails if: the scheduler's wiring to the lock observer misses an event:
// a goroutine ends without its TaskEnd arriving, or a machine's crash,
// kill or exit delivers no MachineCrashed -- the detector's bookkeeping
// then outlives the goroutine or machine it belongs to (a leak in long
// sweeps), and holds a dead goroutine's locks record false edges.
func TestLockObserverWiring(t *testing.T) {
	f := &fakeObserver{}
	s := simworld.New(simworld.Options{Seed: 1})
	s.S.SetLockObserver(f) // before the test's machines: each one's hook goes on as it's made
	a := s.Machine("a")
	side := a.AddProcess("side", "")
	r := s.Run(func(w *dst.World) {
		done := dst.MakeChan[bool](w, 0)
		w.Go(func() { done.Send(true) }) // a goroutine that ends: TaskEnd's wiring
		if _, ok := done.Recv(); !ok {
			t.Fatal("the goroutine did not end")
		}
		s.S.Kill(side.M)    // a process kill: the hook runs
		s.S.Restart(side.M) // it comes back, for its exit below
		s.S.Exit(side.M, 3) // a process exit: the hook runs, Exited reports
		s.S.Crash(a.M)      // a machine crash: the hook runs
	})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if len(f.ends) == 0 {
		t.Fatal("no goroutine's end reached TaskEnd")
	}
	if len(f.crashed) != 3 || f.crashed[0] != side.M || f.crashed[1] != side.M || f.crashed[2] != a.M {
		t.Fatalf("MachineCrashed saw %v, want side's kill, side's exit, then a's crash", f.crashed)
	}
	if code, ok := side.M.Exited(); !ok || code != 3 {
		t.Fatalf("side's last end: (%d, %t), want (3, true)", code, ok)
	}
}
