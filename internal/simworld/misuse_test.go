//go:build !race

// The race detector reports this misuse itself (it is a data race), so the
// test runs without it.

package simworld_test

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/points"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [misuse-reported]
// Fails if: a raw goroutine's World operation goes unreported, is reported
// without the caller's stack, or hangs the run until the watchdog.
func TestRawGoroutineMisuse(t *testing.T) {
	var sentAt atomic.Int64 // when the raw goroutine's Send returned (UnixNano)
	r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		ch := dst.MakeChan[int](w, 1)
		go func() { // a leftover raw go statement
			ch.Send(1) // reported, and the goroutine goes on ([foreign-caller-survives])
			sentAt.Store(time.Now().UnixNano())
		}()
		// The run goes on, in real time, until the raw goroutine has made
		// its Send, however slow the machine: an iteration count isn't a
		// real-time bound.
		waitReal(w, func() bool { return sentAt.Load() != 0 })
		for range 1000 {
			w.Sleep(time.Microsecond)
		}
	})
	// The run may end (the misuse aborts it) before the raw goroutine,
	// which goes on, has recorded its Send: wait for it here.
	for end := time.Now().Add(realBound); sentAt.Load() == 0 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	if sentAt.Load() == 0 {
		t.Fatalf("the raw goroutine never made its Send within %v: %v", realBound, r.Err)
	}
	var m *sched.MisuseError
	if !errors.As(r.Err, &m) || !strings.Contains(r.Err.Error(), "didn't start") {
		t.Fatalf("got %v", r.Err)
	}
	if !strings.Contains(m.Stack, "misuse_test.go") {
		t.Fatalf("stack doesn't show the caller:\n%s", m.Stack)
	}
	if d := time.Since(time.Unix(0, sentAt.Load())); d > 5*time.Second {
		t.Fatalf("the run ended %v after the misuse: it waited for the watchdog", d)
	}
}

// realBound is how long, in real time, a test waits for a raw goroutine
// to get somewhere: generous, for a loaded CI machine.
const realBound = 30 * time.Second

// waitReal sleeps the calling simulated goroutine in 1µs steps of
// virtual time until cond holds or realBound of real time passes.
func waitReal(w *dst.World, cond func() bool) {
	for end := time.Now().Add(realBound); !cond() && time.Now().Before(end); {
		w.Sleep(time.Microsecond)
	}
}

// Verifies: [misuse-reported] (a WaitGroup's waiters)
// Fails if: a raw goroutine whose Done should wake a simulated
// WaitGroup.Wait goes unreported (the waiter stays parked: the run ends
// in a deadlock instead).
func TestRawGoroutineWaitGroupMisuse(t *testing.T) {
	s := simworld.New(simworld.Options{Seed: 1})
	r := s.Run(func(w *dst.World) {
		var wg dst.WaitGroup
		var parked, done atomic.Bool
		wg.Add(1)
		go func() { // a goroutine of the real World, as a nil World gives
			for !parked.Load() {
				runtime.Gosched()
			}
			wg.Done()
			done.Store(true)
		}()
		w.Go(func() { // keeps the run going meanwhile, and sees the waiter park
			waitReal(w, func() bool {
				if !parked.Load() && parkedNotSleeping(s) {
					parked.Store(true)
				}
				return done.Load()
			})
			for range 1000 {
				w.Sleep(time.Microsecond)
			}
		})
		wg.Wait()
	})
	var m *sched.MisuseError
	if !errors.As(r.Err, &m) || !strings.Contains(m.Stack, "misuse_test.go") {
		t.Fatalf("got %v", r.Err)
	}
}

// A sweep catches a leftover raw goroutine on its strictly checked seeds,
// though most seeds only sample the check.
func TestSweepCatchesRawGoroutine(t *testing.T) {
	rep := dsttest.Sweep(t, dsttest.Options{Seeds: 20, FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *dsttest.Harness) {
		h.Go(func(w *dst.World) {
			ch := dst.MakeChan[int](w, 1)
			done := dst.MakeChan[int](w, 1)
			var sent atomic.Bool
			go func() { ch.Send(1); sent.Store(true) }() // the leftover raw go statement
			// Until it has sent, in real time (a strictly checked seed
			// fails there, and its run stops).
			waitReal(w, sent.Load)
			dst.Select(w, dst.OnRecv(ch, func(int, bool) {}), dst.OnRecv(w.After(100*time.Millisecond), func(time.Time, bool) {}))
			done.Send(1)
		})
	})
	found := false
	for _, f := range rep.Failed {
		var m *dsttest.MisuseError
		found = found || errors.As(f.Err, &m)
	}
	if !found {
		t.Fatalf("no seed reported the raw goroutine: %d failed, %v", len(rep.Failed), rep.Failed)
	}
}

// Verifies: [foreign-reads-fail] [foreign-caller-survives]
// Fails if: raw goroutines calling a fault point, Buggify, Call, Step or
// Work, many at once, go unreported, crash the process (the registry's
// maps are the run's own), or have the call do anything: fail, fire, or
// run its operation.
func TestRawGoroutinePoints(t *testing.T) {
	for name, call := range map[string]func(w *dst.World, i int) bool{
		"Inject":  func(w *dst.World, i int) bool { return dst.Inject(w, fmt.Sprint("svc.", i)) != dst.None },
		"Buggify": func(w *dst.World, i int) bool { return dst.Buggify(w, fmt.Sprint("knob", i)) },
		"Step":    func(w *dst.World, i int) bool { return dst.Step(w, "s") != nil },
		"Work":    func(w *dst.World, i int) bool { dst.Work(w, fmt.Sprint("merge", i), time.Hour); return false },
		"Call": func(w *dst.World, i int) (ran bool) {
			dst.Do(w, fmt.Sprint("svc.", i), func() error { ran = true; return nil })
			return ran
		},
	} {
		var done, acted atomic.Int64
		s := simworld.New(simworld.Options{Seed: 1})
		s.S.Points = points.New(1, map[string]points.Config{"": {Fail: 1, Fire: 1}})
		s.S.Points.SetActive(true)
		r := s.Run(func(w *dst.World) {
			for g := range 8 {
				go func() { //dst:ok the misuse under test
					for i := range 200 {
						if call(w, g*1000+i) {
							acted.Add(1)
						}
					}
					done.Add(1)
				}()
			}
			waitReal(w, func() bool { return done.Load() == 8 })
		})
		for end := time.Now().Add(realBound); done.Load() != 8 && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		var m *sched.MisuseError
		if !errors.As(r.Err, &m) {
			t.Errorf("%s: %v, want the misuse", name, r.Err)
		}
		if done.Load() != 8 || acted.Load() != 0 {
			t.Errorf("%s: %d of 8 goroutines finished, %d calls acted", name, done.Load(), acted.Load())
		}
	}
}
