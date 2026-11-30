package dsttest_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// Verifies: [workload-never-sees-setup]
// Fails if: in any of 60 seeds a goroutine h.Go started during setup (at
// its start, or after a machine boots) reads a phase other than Faulty
// before the fault phase ends, so a workload loop `for h.Phase() ==
// dsttest.Faulty` does no work; or (negative) the loops don't run until
// the recovery phase, or setup's own code doesn't run before them.
func TestWorkloadNeverSeesSetup(t *testing.T) {
	var mu sync.Mutex // seeds run in parallel
	var bad []string
	note := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		bad = append(bad, fmt.Sprintf(format, args...))
	}
	rep := dsttest.Sweep(dsttest.Options{Seeds: 60, DeterminismChecks: -1, FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		setupDone := false
		loop := func(name string) func(w *dst.World) {
			return func(w *dst.World) {
				if p := h.Phase(); p != dsttest.Faulty {
					note("seed %d: %s first read %v", h.Seed(), name, p)
				}
				n := 0
				for h.Phase() == dsttest.Faulty {
					n++
					w.Sleep(10 * time.Millisecond)
				}
				if n < 50 || h.Phase() != dsttest.Recovery {
					note("seed %d: %s worked %d times, stopping in %v", h.Seed(), name, n, h.Phase())
				}
			}
		}
		h.Go(loop("the first workload"))
		h.Machine("db", func(w *dst.World) { w.Sleep(time.Millisecond) })
		h.Go(loop("a workload after a boot"))
		h.World().Sleep(time.Millisecond) // setup waits, as a real one connecting to a server does
		h.Go(loop("a workload after setup slept"))
		setupDone = true
		h.Go(func(w *dst.World) {
			if !setupDone {
				note("seed %d: setup's code didn't run first", h.Seed())
			}
		})
	})
	if len(rep.Failed) > 0 {
		t.Fatalf("seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
	if len(bad) > 0 {
		n := min(len(bad), 5)
		t.Fatalf("%d problems, the first %d: %q", len(bad), n, bad[:n])
	}
}
