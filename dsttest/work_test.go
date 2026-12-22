package dsttest_test

import (
	"errors"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
)

var errLost = errors.New("rows were lost")

// Verifies: [exact-time]
// Fails if: a dst.Work in setup, in a Final check or, with ExactTime, in
// the workload takes other than its typical time; without ExactTime
// the workload's always takes it, in 20 seeds; or a call isn't counted.
func TestWorkTime(t *testing.T) {
	const typical = 10 * time.Millisecond
	for _, exact := range []bool{true, false} {
		drawn := 0
		for seed := uint64(1); seed <= 20; seed++ {
			var setup, load, final time.Duration
			work := func(w *dst.World, took *time.Duration) {
				start := w.Now()
				dst.Work(w, "merge", typical)
				*took = w.Since(start)
			}
			o := dsttest.Options{ExactTime: exact, Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: time.Second, DeterminismChecks: -1, Clock: dsttest.ClockOptions{Synchronized: true}}
			r := dsttest.RunSeed(seed, o, func(h *dsttest.Harness) {
				work(dst.Current(), &setup)
				h.Go(func(w *dst.World) {
					w.Sleep(time.Millisecond) // the fault phase starts when setup returns
					work(w, &load)
				})
				h.Final("a merge", func(w *dst.World) error { work(w, &final); return nil })
			}, nil)
			if r.Err != nil {
				t.Fatal(r.Err)
			}
			if setup != typical || final != typical || exact && load != typical || load <= 0 {
				t.Errorf("seed %d, exact %v: setup %v, workload %v, final %v, typically %v", seed, exact, setup, load, final, typical)
			}
			if load != typical {
				drawn++
			}
			if n := r.Coverage["work merge"]; n != 3 {
				t.Errorf("seed %d: counted %d calls of 3", seed, n)
			}
		}
		if !exact && drawn < 15 {
			t.Errorf("the fault phase's work took its typical time in %d seeds of 20", 20-drawn)
		}
	}
}

// Verifies: [work-keeps-busy]
// Fails if: a compaction that installs its merge over a table written
// meanwhile is caught in no seed of 50 though its merge is marked with
// dst.Work; or (negative) it is caught in most of them without the
// marker, or a correct one, which looks again, fails with it.
func TestWorkFindsLostTable(t *testing.T) {
	failing := func(marked, correct bool) (n int) {
		for seed := uint64(1); seed <= 50; seed++ {
			o := dsttest.Options{Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
			r := dsttest.RunSeed(seed, o, func(h *dsttest.Harness) {
				var mu dst.Mutex
				var tables []int // each table's row count
				rows := func() (sum int) {
					for _, n := range tables {
						sum += n
					}
					return sum
				}
				wrote := 0
				h.Go(func(w *dst.World) { // flushes
					for range 20 {
						w.Sleep(20 * time.Millisecond)
						mu.Lock()
						tables = append(tables, 1)
						wrote++
						mu.Unlock()
					}
				})
				h.Go(func(w *dst.World) { // compactions
					for range 10 {
						w.Sleep(33 * time.Millisecond)
						mu.Lock()
						merged, n := rows(), len(tables)
						mu.Unlock()
						if marked {
							dst.Work(w, "merge", 5*time.Millisecond)
						}
						mu.Lock()
						if correct {
							tables = append([]int{merged}, tables[n:]...)
						} else {
							tables = []int{merged} // the bug: drops what was flushed meanwhile
						}
						mu.Unlock()
					}
				})
				h.Final("no row lost", func(*dst.World) error {
					if got := rows(); got != wrote {
						return errLost
					}
					return nil
				})
			}, nil)
			if r.Err != nil {
				n++
			}
		}
		return n
	}
	marked, unmarked, right := failing(true, false), failing(false, false), failing(true, true)
	t.Logf("caught in %d seeds of 50 marked, %d unmarked; the correct one fails in %d", marked, unmarked, right)
	if marked == 0 || unmarked > marked/2 || right != 0 {
		t.Errorf("caught in %d seeds of 50 marked, %d unmarked; the correct one fails in %d", marked, unmarked, right)
	}
}
