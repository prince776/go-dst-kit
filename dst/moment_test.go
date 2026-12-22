package dst_test

import (
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [unlocked-signal-may-miss]
// Fails if: over 500 seeds, no Signal (or Broadcast) sent without the lock
// misses a goroutine that has just found the condition unmet, the classic
// lost wake-up; or one does that is sent under the lock, after setting the
// condition under it, or a millisecond after the goroutine began to wait.
func TestUnlockedSignalMayMiss(t *testing.T) {
	for _, c := range []struct {
		name          string
		late          bool // set the condition a millisecond later
		locked, after bool // Signal under the lock, or having set it there
		broadcast     bool
		misses        bool
	}{
		{name: "unlocked", misses: true},
		{name: "unlocked broadcast", broadcast: true, misses: true},
		{name: "unlocked, later", late: true},
		{name: "under the lock", locked: true},
		{name: "after the lock", after: true},
		{name: "broadcast after the lock", after: true, broadcast: true},
	} {
		missed := 0
		for seed := uint64(1); seed <= 500; seed++ {
			r := simworld.Run(simworld.Options{Seed: seed}, func(w *dst.World) {
				var mu dst.Mutex
				var ready dst.Bool
				cond := dst.NewCond(&mu)
				w.Go(func() {
					if c.late {
						w.Sleep(time.Millisecond)
					}
					if c.locked || c.after {
						mu.Lock()
					}
					ready.Store(true)
					if c.after {
						mu.Unlock()
					}
					if c.broadcast {
						cond.Broadcast()
					} else {
						cond.Signal()
					}
					if c.locked {
						mu.Unlock()
					}
				})
				mu.Lock()
				for !ready.Load() {
					cond.Wait()
				}
				mu.Unlock()
			})
			if r.Err != nil {
				missed++
			}
		}
		if (missed > 0) != c.misses {
			t.Errorf("%s: %d of 500 seeds hung, want some: %v", c.name, missed, c.misses)
		}
	}
}

// Verifies: [wait-for-returns] (in a simulation)
// Fails if: a WaitAsFor doesn't return once its time has passed, for a
// time of nothing or more, with its lock also asked for by a TryLock.
func TestWaitAsForReturnsInSimulation(t *testing.T) {
	for _, d := range []time.Duration{0, time.Microsecond, time.Millisecond} {
		for seed := uint64(1); seed <= 300; seed++ {
			o := simworld.Options{Seed: seed}
			if seed%2 == 0 {
				o.WorkChance, o.WorkMax = 0.3, 3*time.Millisecond
			}
			r := simworld.Run(o, func(w *dst.World) {
				var mu dst.Mutex
				cond := dst.NewCond(&mu)
				w.Go(func() {
					if mu.TryLock() {
						mu.Unlock()
					}
				})
				mu.Lock()
				start := w.Now()
				cond.WaitAsFor("a deadline", d)
				if w.Since(start) < d {
					t.Errorf("seed %d: returned after %v of %v", seed, w.Since(start), d)
				}
				mu.Unlock()
			})
			if r.Err != nil {
				t.Fatalf("%v, seed %d: %v", d, seed, r.Err)
			}
		}
	}
}

// Verifies: [unlocked-signal-may-miss] (never from a crash hook)
// Fails if: a Broadcast by a crash hook, which holds no lock and runs
// within the killing goroutine's step, misses a goroutine that waits, or
// fails the run as a wait would.
func TestHookBroadcastNeverMisses(t *testing.T) {
	for seed := uint64(1); seed <= 500; seed++ {
		s := simworld.New(simworld.Options{Seed: seed})
		a := s.Machine("a")
		var mu dst.Mutex
		cond := dst.NewCond(&mu)
		var gone dst.Bool
		waiting := false
		died := false
		a.M.OnCrash(func() { died = true; cond.Broadcast() })
		r := s.Run(func(w *dst.World) {
			w.Go(func() {
				mu.Lock()
				for !died {
					waiting = true
					cond.Wait()
				}
				mu.Unlock()
				gone.Store(true)
			})
			for !waiting {
				w.Gosched()
			}
			a.Kill()
			w.Sleep(time.Millisecond)
			if !gone.Load() {
				t.Errorf("seed %d: the goroutine still waits", seed)
			}
		})
		if r.Err != nil {
			t.Fatalf("seed %d: %v", seed, r.Err)
		}
	}
}
