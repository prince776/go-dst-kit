package dsttest_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
)

// Verifies: [exact-time]
// Fails if: with ExactTime, a goroutine's steps take time in any of 40
// seeds; or without it they do in fewer than 10 or more than 30 (about
// half), in the recovery phase of any, or in one whose settings line
// doesn't say so.
func TestExactTime(t *testing.T) {
	busy := func(w *dst.World) time.Duration {
		start := w.Now()
		for range 2000 {
			w.Gosched()
		}
		return w.Since(start)
	}
	for _, exact := range []bool{true, false} {
		moved := 0
		for seed := uint64(1); seed <= 40; seed++ {
			var faulty, recovery time.Duration
			o := dsttest.Options{ExactTime: exact, FaultPhase: time.Second, RecoveryPhase: time.Second, DeterminismChecks: -1}
			r := dsttest.RunSeed(seed, o, func(h *dsttest.Harness) {
				h.Go(func(w *dst.World) {
					w.Sleep(100 * time.Millisecond)
					for range 5 {
						faulty += busy(w)
						w.Sleep(100 * time.Millisecond)
					}
					w.Sleep(700 * time.Millisecond)
					recovery = busy(w)
				})
			}, nil)
			if r.Err != nil {
				t.Fatal(r.Err)
			}
			if faulty > 0 {
				moved++
			}
			if says := strings.Contains(r.Settings.String(), "work takes time"); says != (faulty > 0) {
				t.Errorf("seed %d: work took %v, and the settings say %q", seed, faulty, r.Settings)
			}
			if recovery != 0 {
				t.Errorf("seed %d, exact %v: work took %v in the recovery phase", seed, exact, recovery)
			}
		}
		if exact && moved != 0 || !exact && (moved < 10 || moved > 30) {
			t.Errorf("exact %v: work took time in %d seeds of 40", exact, moved)
		}
	}
}

// Verifies: [faults-on-time]
// Fails if: the times faults strike at depend on what the program does:
// a busy program's differ, in any of 20 seeds, from an idle one's.
func TestFaultsOnTime(t *testing.T) {
	n := 0
	for seed := uint64(1); seed <= 20; seed++ {
		run := func(busy bool) (out string) {
			mix := fault.With(faults.HostPause()).Set("host.pause", fault.OffShare(0))
			r := dsttest.RunSeed(seed, dsttest.Options{Faults: mix, FaultPhase: 3 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, func(h *dsttest.Harness) {
				h.Host("a", func(w *dst.World) {
					for {
						for range 50 {
							if busy {
								w.Gosched()
							}
						}
						w.Sleep(time.Millisecond)
					}
				})
				h.Final("the faults' times", func(*dst.World) error {
					out = fmt.Sprintf("%+v", h.Timeline())
					return nil
				})
			}, nil)
			if r.Err != nil {
				t.Fatal(r.Err)
			}
			n += r.Coverage["fault: host.pause"]
			return out
		}
		if a, b := run(false), run(true); a != b {
			t.Errorf("seed %d: the faults moved:\nidle: %s\nbusy: %s", seed, a, b)
		}
	}
	if n == 0 {
		t.Fatal("vacuous: no fault struck")
	}
}

// Verifies: [exact-time]
// Fails if: a loop that yields until 5ms have passed never ends in setup
// or in a Final check, whose goroutine the runner keeps to exact times.
func TestRunnerLoopsEnd(t *testing.T) {
	wait := func(w *dst.World) time.Duration {
		start := w.Now()
		for w.Since(start) < 5*time.Millisecond {
			w.Gosched()
		}
		return w.Since(start)
	}
	var setup, final time.Duration
	o := dsttest.Options{MaxSteps: 100_000, FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
	r := dsttest.RunSeed(1, o, func(h *dsttest.Harness) {
		setup = wait(dst.Current())
		h.Final("a wait", func(w *dst.World) error {
			final = wait(w)
			return nil
		})
	}, nil)
	if r.Err != nil || setup > 6*time.Millisecond || final > 6*time.Millisecond {
		t.Fatalf("%v; setup waited %v, the Final check %v, want 5ms or a little more", r.Err, setup, final)
	}
}
