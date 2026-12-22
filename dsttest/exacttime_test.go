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
// one that takes steps between its sleeps, one that never stops taking
// them, or one that polls the clock has other fault times, in any of 6
// seeds, than an idle one.
func TestFaultsOnTime(t *testing.T) {
	programs := []struct {
		name string
		loop func(w *dst.World)
	}{
		{"idle", func(w *dst.World) { w.Sleep(time.Hour) }},
		{"steps between sleeps", func(w *dst.World) {
			for range 50 {
				w.Gosched()
			}
			w.Sleep(100 * time.Microsecond)
		}},
		{"steps without end", func(w *dst.World) { w.Gosched() }},
		{"polls the clock", func(w *dst.World) {
			for t0 := w.Now(); w.Since(t0) < 3*time.Millisecond; {
			}
		}},
	}
	n := 0
	for seed := uint64(1); seed <= 6; seed++ {
		idle := ""
		for _, p := range programs {
			mix := fault.With(faults.HostPause()).Set("host.pause", fault.OffShare(0), fault.Every(2*time.Millisecond, 5*time.Millisecond))
			o := dsttest.Options{Faults: mix, FaultPhase: 30 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}
			out := ""
			r := dsttest.RunSeed(seed, o, func(h *dsttest.Harness) {
				h.Host("a", func(w *dst.World) {
					for {
						p.loop(w)
					}
				})
				h.Final("the faults' times", func(*dst.World) error {
					out = fmt.Sprintf("%+v", h.Timeline())
					return nil
				})
			}, nil)
			if r.Err != nil {
				t.Fatalf("seed %d, %s: %v", seed, p.name, r.Err)
			}
			n += r.Coverage["fault: host.pause"]
			if p.name == "idle" {
				idle = out
			} else if out != idle {
				t.Errorf("seed %d: the faults moved:\nidle: %s\n%s: %s", seed, idle, p.name, out)
			}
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
	o := dsttest.Options{MaxSteps: 400_000, FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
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

// Verifies: [faults-on-time]
// Fails if: beside a goroutine that has been busy for over 100,000 steps,
// the runner's goroutine sleeps for longer than it asked, however short.
func TestRunnerSleepsExactly(t *testing.T) {
	o := dsttest.Options{ExactTime: true, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1, Clock: dsttest.ClockOptions{Synchronized: true}}
	r := dsttest.RunSeed(1, o, func(h *dsttest.Harness) {
		h.Host("a", func(w *dst.World) {
			for {
				w.Gosched()
			}
		})
		h.Final("short sleeps", func(w *dst.World) error {
			for range 100 {
				start := w.Now()
				w.Sleep(67 * time.Nanosecond)
				if d := w.Since(start); d != 67*time.Nanosecond {
					return fmt.Errorf("67ns took %v", d)
				}
			}
			return nil
		})
	}, nil)
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if r.Steps < 100_000 {
		t.Fatalf("vacuous: %d steps", r.Steps)
	}
}
