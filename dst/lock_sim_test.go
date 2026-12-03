package dst_test

import (
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// lostUpdate runs two goroutines that each read n in one critical section
// and write n+1 in another, and returns n (2, or 1 if an update was lost).
func lostUpdate(seed uint64, kind string) int {
	n := 0
	simworld.Run(simworld.Options{Seed: seed}, func(w *dst.World) {
		var mu dst.Mutex
		var rmu dst.RWMutex
		var wg dst.WaitGroup
		// lock and unlock take and release the lock kind names: TryLock
		// is retried until it succeeds.
		lock := func(read bool) {
			switch {
			case kind == "rw" && read:
				rmu.RLock()
			case kind == "rw":
				rmu.Lock()
			case kind == "try":
				for !mu.TryLock() {
					w.Yield()
				}
			case kind == "rwtry":
				for !rmu.TryLock() {
					w.Yield()
				}
			default:
				mu.Lock()
			}
		}
		unlock := func(read bool) {
			switch {
			case kind == "rw" && read:
				rmu.RUnlock()
			case kind == "rw" || kind == "rwtry":
				rmu.Unlock()
			default:
				mu.Unlock()
			}
		}
		for range 2 {
			wg.Go(w, func() {
				lock(true)
				v := n
				unlock(true)
				lock(false)
				n = v + 1
				unlock(false)
			})
		}
		wg.Wait()
	})
	return n
}

// Verifies: [lock-is-a-scheduling-point]
// Fails if: no seed interleaves the two critical sections (the lost update
// is never found), or every seed does (the correct outcome never happens),
// with Lock or TryLock, of a Mutex or an RWMutex.
func TestLockIsASchedulingPoint(t *testing.T) {
	for _, kind := range []string{"mutex", "rw", "try", "rwtry"} {
		seen := map[int]int{}
		for seed := uint64(1); seed <= 200; seed++ {
			seen[lostUpdate(seed, kind)]++
		}
		if seen[1] == 0 || seen[2] == 0 {
			t.Fatalf("%s: outcomes %v, want both 1 (lost update) and 2", kind, seen)
		}
	}
}
