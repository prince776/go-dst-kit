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

// Verifies: [unlocked-signal-may-miss] (never one that surely waits)
// Fails if: a Broadcast without the lock misses a goroutine that must be
// waiting already, as the lock was taken since it began to wait, by a
// callback between steps or by a goroutine that waited after it and was
// killed, or as the program asked who waits (Machine.Waiting).
func TestUnlockedSignalNeverMissesASureWaiter(t *testing.T) {
	for _, how := range []string{"callback", "killed", "asked"} {
		for seed := uint64(1); seed <= 1000; seed++ {
			s := simworld.New(simworld.Options{Seed: seed})
			b := s.Machine("b")
			r := s.Run(func(w *dst.World) {
				var mu dst.Mutex
				cond := dst.NewCond(&mu)
				ready, waiting := false, false
				var set dst.Bool
				wait := func() {
					mu.Lock()
					for !ready {
						waiting = true
						cond.Wait()
					}
					mu.Unlock()
				}
				waiter := s.Machine("main")
				if how == "asked" {
					waiter = b
				}
				over := dst.MakeChan[struct{}](w, 1)
				waiter.World.Go(func() { wait(); over.TrySend(struct{}{}) })
				for !waiting {
					w.Gosched()
				}
				switch how {
				case "callback":
					s.S.At(s.S.Now(), func() { mu.Lock(); ready = true; mu.Unlock(); set.Store(true) })
				case "killed":
					b.World.Go(func() { mu.Lock(); ready = true; set.Store(true); cond.Wait() })
				case "asked":
					if len(b.M.Waiting()) != 1 {
						t.Fatalf("waiting: %q", b.M.Waiting())
					}
					ready = true
					set.Store(true)
				}
				for !set.Load() {
					w.Gosched()
				}
				if how == "killed" {
					b.Kill()
				}
				cond.Broadcast()
				over.Recv()
			})
			if r.Err != nil {
				t.Fatalf("%s, seed %d: %v", how, seed, r.Err)
			}
		}
	}
}

// Verifies: [try-may-find-it-held], [unlocked-signal-may-miss] (checks)
// Fails if: a check between steps that takes and releases the lock, or
// asks what the goroutines wait on, changes a run: which Try fails, which Signal misses, or its fingerprint.
func TestCheckUnderTheLockChangesNothing(t *testing.T) {
	run := func(seed uint64, check bool) (string, uint64) {
		var mu dst.Mutex
		o := simworld.Options{Seed: seed}
		if check {
			o.AfterStep = func() error {
				if mu.TryLock() { // a goroutine may hold it
					mu.Unlock()
				}
				return nil
			}
		}
		tried := ""
		var sim *simworld.Sim
		if lock := o.AfterStep; check {
			o.AfterStep = func() error { sim.Machine("main").M.Waiting(); return lock() }
		}
		sim = simworld.New(o)
		r := sim.Run(func(w *dst.World) {
			cond := dst.NewCond(&mu)
			var ready dst.Bool
			var wg dst.WaitGroup
			wg.Add(2)
			w.Go(func() {
				defer wg.Done()
				for range 3 {
					if mu.TryLock() {
						tried += "+"
						mu.Unlock()
					} else {
						tried += "-"
					}
				}
			})
			w.Go(func() { defer wg.Done(); ready.Store(true); cond.Signal() })
			mu.Lock()
			for !ready.Load() {
				cond.Wait()
			}
			mu.Unlock()
			wg.Wait()
		})
		if r.Err != nil {
			tried += " hung"
		}
		return tried, r.Fingerprint
	}
	seen := map[string]int{}
	for seed := uint64(1); seed <= 500; seed++ {
		without, f1 := run(seed, false)
		with, f2 := run(seed, true)
		if without != with || f1 != f2 {
			t.Fatalf("seed %d: %q %x, with the check %q %x", seed, without, f1, with, f2)
		}
		seen[without]++
	}
	if len(seen) < 4 {
		t.Errorf("only %v: the programs' outcomes don't differ enough to tell", seen)
	}
}
