package dst_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// rwRun runs fn in one simulation, with a second machine to kill and a
// note function, and returns what was noted. Goroutines started 1ms apart
// queue for a held lock in the order they are started.
func rwRun(t *testing.T, seed uint64, fn func(w *dst.World, m2 *simworld.Machine, mu *dst.RWMutex, note func(string))) string {
	t.Helper()
	var got []string
	sim := simworld.New(simworld.Options{Seed: seed})
	m2 := sim.Machine("m2")
	r := sim.RunOn(sim.Machine("test"), func(w *dst.World) {
		var mu dst.RWMutex
		fn(w, m2, &mu, func(s string) { got = append(got, s) })
	})
	if r.Err != nil {
		t.Fatalf("seed %d: after %v: %v", seed, got, r.Err)
	}
	return strings.Join(got, " ")
}

// Verifies: [rw-readers-then-writer]
// Fails if, in any seed: a writer that queued before two readers, or the
// one that unlocks and locks again at once, gets the lock before them, or
// the readers don't hold it together; a reader coming while a writer waits
// for the readers to leave gets in first; or TryLock or TryRLock succeeds
// or fails where sync's wouldn't. (The real sync.RWMutex's order is
// TestStressRWMutexReadersAfterUnlock, in internal/worldtest.)
func TestRWMutexOrder(t *testing.T) {
	const ms = time.Millisecond
	for seed := uint64(1); seed <= 100; seed++ {
		// Held for writing; a writer queues, then two readers.
		got := rwRun(t, seed, func(w *dst.World, _ *simworld.Machine, mu *dst.RWMutex, note func(string)) {
			in := 0
			mu.Lock()
			w.Go(func() { mu.Lock(); note(fmt.Sprint("w", in)); mu.Unlock() })
			w.Sleep(ms)
			for range 2 {
				w.Go(func() {
					mu.RLock()
					in++
					w.Sleep(ms)
					note(fmt.Sprint("r", in)) // both are in
					w.Sleep(ms)
					in--
					mu.RUnlock()
				})
			}
			w.Sleep(ms)
			mu.Unlock()
			note(fmt.Sprint("try ", mu.TryLock())) // the readers hold it already
			mu.Lock()
			note(fmt.Sprint("again", in))
			mu.Unlock()
			w.Sleep(20 * ms)
		})
		if got != "try false r2 r2 w0 again0" && got != "try false r2 r2 again0 w0" {
			t.Fatalf("seed %d: held for writing, then a writer and two readers: %q", seed, got)
		}
		// Held for reading; a writer waits, then a reader comes.
		got = rwRun(t, seed, func(w *dst.World, _ *simworld.Machine, mu *dst.RWMutex, note func(string)) {
			mu.RLock()
			note(fmt.Sprint(mu.TryRLock(), mu.TryLock()))
			mu.RUnlock()
			w.Go(func() { mu.Lock(); note("w"); w.Sleep(ms); mu.Unlock() })
			w.Sleep(ms)
			w.Go(func() { mu.RLock(); note("r"); mu.RUnlock() })
			w.Sleep(ms)
			note(fmt.Sprint(mu.TryRLock(), mu.TryLock()))
			mu.RUnlock()
			w.Sleep(20 * ms)
			note(fmt.Sprint(mu.TryLock()))
			mu.Unlock()
		})
		if got != "true false false false w r true" {
			t.Fatalf("seed %d: held for reading, then a writer and a reader: %q", seed, got)
		}
	}
}

// Verifies: [rw-readers-then-writer]
// Fails if, in any seed: a stream of writers keeps a reader waiting for
// more than the writer it found and one that was there already.
func TestRWMutexNoStarvation(t *testing.T) {
	for seed := uint64(1); seed <= 100; seed++ {
		writes, before := 0, 0
		rwRun(t, seed, func(w *dst.World, _ *simworld.Machine, mu *dst.RWMutex, note func(string)) {
			stop := false
			for range 3 {
				w.Go(func() {
					for !stop && writes < 200 { // (a starved reader gets in at the end)
						mu.Lock()
						writes++
						w.Sleep(time.Millisecond)
						mu.Unlock()
					}
				})
			}
			w.Sleep(5 * time.Millisecond)
			before = writes
			mu.RLock()
			before = writes - before
			mu.RUnlock()
			stop = true
			w.Sleep(20 * time.Millisecond)
		})
		if before > 2 {
			t.Fatalf("seed %d: a reader waited for %d writes", seed, before)
		}
	}
}

// Verifies: [rw-readers-then-writer], [wakeup-survives-kill]
// Fails if, in any seed: a goroutine killed while it waits for an RWMutex
// (a writer waiting for the readers to leave, or a reader an Unlock let in
// that hasn't run yet) keeps the live ones from it (the run would
// deadlock).
func TestRWMutexKilledWaiter(t *testing.T) {
	const ms = time.Millisecond
	for seed := uint64(1); seed <= 100; seed++ {
		got := rwRun(t, seed, func(w *dst.World, m2 *simworld.Machine, mu *dst.RWMutex, note func(string)) {
			mu.RLock()
			m2.World.Go(func() { mu.Lock(); note("dead"); mu.Unlock() })
			w.Sleep(ms)
			w.Go(func() { mu.RLock(); note("r"); mu.RUnlock() })
			w.Go(func() { w.Sleep(ms); mu.Lock(); note("w"); mu.Unlock() })
			w.Sleep(3 * ms)
			m2.Kill()
			w.Sleep(3 * ms)
			mu.RUnlock()
			w.Sleep(3 * ms)
		})
		if got != "r w" && got != "w r" {
			t.Fatalf("seed %d: the waiting writer killed: %q", seed, got)
		}
		got = rwRun(t, seed, func(w *dst.World, m2 *simworld.Machine, mu *dst.RWMutex, note func(string)) {
			mu.Lock()
			m2.World.Go(func() { mu.RLock(); note("dead"); mu.RUnlock() })
			w.Sleep(ms)
			w.Go(func() { mu.Lock(); note("w"); mu.Unlock() })
			w.Sleep(ms)
			mu.Unlock()
			m2.Kill() // the reader is in, and hasn't run since
			w.Sleep(3 * ms)
			note(fmt.Sprint(mu.TryLock()))
			mu.Unlock()
		})
		if got != "w true" {
			t.Fatalf("seed %d: a reader just let in killed: %q", seed, got)
		}
	}
}

// Verifies: [rw-readers-then-writer], [wakeup-survives-kill]
// Fails if: a reader whom only a waiting writer held up goes on waiting
// once that writer is killed (its holder waits for it here: a deadlock).
// (Hand-broken: crash without its last WakeAll loop.)
func TestRWMutexKilledWriterFreesReaders(t *testing.T) {
	for seed := uint64(1); seed <= 100; seed++ {
		rwRun(t, seed, func(w *dst.World, m2 *simworld.Machine, mu *dst.RWMutex, note func(string)) {
			mu.RLock()
			m2.World.Go(func() { mu.Lock(); mu.Unlock() })
			w.Sleep(time.Millisecond)
			var in dst.WaitGroup
			in.Add(1)
			w.Go(func() { mu.RLock(); in.Done(); mu.RUnlock() })
			w.Sleep(time.Millisecond)
			m2.Kill()
			in.Wait()
			mu.RUnlock()
		})
	}
}

// Verifies: [in-step-wakes]
// Fails if: a callback that takes the free lock and releases it, after
// the last RUnlock and before the step of the writer it woke, changes who
// gets the lock or when. (Hand-broken: the callback's Lock clears the
// waiting writer.)
func TestRWMutexCallbackBesideWriter(t *testing.T) {
	for seed := uint64(1); seed <= 100; seed++ {
		run := func(callback bool) (string, int) {
			var mu dst.RWMutex
			free, wrote, hits, got := false, false, 0, ""
			sim := simworld.New(simworld.Options{Seed: seed, AfterStep: func() error {
				if callback && free && !wrote && hits == 0 {
					hits++
					mu.Lock()
					mu.Unlock()
				}
				return nil
			}})
			r := sim.RunOn(sim.Machine("test"), func(w *dst.World) {
				mu.RLock()
				w.Go(func() { mu.Lock(); wrote = true; got += "W"; mu.Unlock() })
				w.Sleep(time.Millisecond)
				for range 2 {
					w.Go(func() { mu.RLock(); got += "r"; mu.RUnlock() })
				}
				w.Sleep(time.Millisecond)
				mu.RUnlock()
				free = true
				w.Gosched()
				if mu.TryRLock() {
					got += "t"
					mu.RUnlock()
				}
				w.Sleep(5 * time.Millisecond)
			})
			if r.Err != nil {
				t.Fatalf("seed %d: %v", seed, r.Err)
			}
			return got, hits
		}
		without, _ := run(false)
		with, n := run(true)
		if with != without || n != 1 {
			t.Fatalf("seed %d: %s without the callback, %s with it (it ran %d times)", seed, without, with, n)
		}
	}
}
