package sched_test

import (
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

func strayGoexit() { runtime.Goexit() } // the line the report must name

// Verifies: [goexit-reported]
// Fails if: a goroutine of the run (the main one, one it starts, a
// nested one) that ends by runtime.Goexit lets the run pass, or the
// failure doesn't name the Goexit's caller; or, the negative cases, a
// goroutine ended by EndGoroutine is reported, the code after it runs,
// its deferred calls don't, or a killed machine's goroutines fail the run.
func TestGoexitReported(t *testing.T) {
	where := map[string]func(w *dst.World, end func()){
		"main":      func(w *dst.World, end func()) { end() },
		"child":     func(w *dst.World, end func()) { w.Go(end); w.Sleep(time.Millisecond) },
		"nested":    func(w *dst.World, end func()) { w.Go(func() { w.Go(end) }); w.Sleep(time.Millisecond) },
		"AfterFunc": func(w *dst.World, end func()) { w.AfterFunc(time.Millisecond, end); w.Sleep(10 * time.Millisecond) },
	}
	for name, run := range where {
		var after bool
		r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
			run(w, func() { strayGoexit(); after = true })
		})
		var me *sched.MisuseError
		if !errors.As(r.Err, &me) || !strings.Contains(r.Err.Error(), "runtime.Goexit") ||
			!strings.Contains(me.Stack, "strayGoexit") || !strings.Contains(r.Err.Error(), "h.T(check)") || after {
			t.Fatalf("%s: a stray Goexit gave %v (code after it ran: %v); want a MisuseError naming strayGoexit and h.T", name, r.Err, after)
		}

		// Negative: EndGoroutine is the program's own ending.
		var deferred bool
		after = false
		sim := simworld.New(simworld.Options{Seed: 1})
		r = sim.Run(func(w *dst.World) {
			run(w, func() {
				defer func() { deferred = true }()
				sim.S.EndGoroutine()
				after = true
			})
		})
		if r.Err != nil || after || !deferred {
			t.Fatalf("%s: EndGoroutine gave %v (after ran %v, defer ran %v); want no failure, no code after it, its defers run", name, r.Err, after, deferred)
		}
	}

	// Negative: a kill parks its goroutines; it ends none by Goexit.
	sim := simworld.New(simworld.Options{Seed: 1})
	m := sim.Machine("m")
	r := sim.RunOn(sim.Machine("test"), func(w *dst.World) {
		m.World.Go(func() { m.World.Sleep(time.Hour) })
		w.Sleep(time.Millisecond)
		sim.S.Kill(m.M)
		w.Sleep(time.Millisecond)
	})
	if r.Err != nil {
		t.Fatalf("a kill failed the run: %v", r.Err)
	}
}

// Verifies: [loop-goexit-no-hang]
// Fails if: a runtime.Goexit in an invariant (AfterStep) hangs Run, ends the goroutine that called it, or lets the run
// pass; or, the negative case, EndGoroutine there (a failure already
// recorded) is reported as a stray Goexit.
func TestLoopGoexitNoHang(t *testing.T) {
	type outcome struct {
		r        simworld.Result
		returned bool
	}
	var s *sched.Scheduler
	run := func(opts simworld.Options, main func(w *dst.World)) outcome {
		t.Helper()
		got := make(chan outcome, 1)
		sim := simworld.New(opts)
		s = sim.S
		go func() {
			var o outcome
			o.r = sim.Run(main)
			o.returned = true // the caller's goroutine goes on
			got <- o
		}()
		select {
		case o := <-got:
			return o
		case <-time.After(20 * time.Second):
			t.Fatalf("Run hung")
			return outcome{}
		}
	}
	steps := 0
	cases := map[string]func(end func()) outcome{
		"AfterStep": func(end func()) outcome {
			steps = 0
			return run(simworld.Options{Seed: 1, AfterStep: func() error {
				if steps++; steps == 3 {
					end()
				}
				return nil
			}}, func(w *dst.World) {
				for range 10 {
					w.Sleep(time.Millisecond)
				}
			})
		},
	}
	for name, c := range cases {
		o := c(strayGoexit)
		var me *sched.MisuseError
		if !o.returned || !errors.As(o.r.Err, &me) || !strings.Contains(me.Error(), "between steps") || !strings.Contains(me.Stack, "strayGoexit") {
			t.Fatalf("%s: a Goexit gave %v (Run returned: %v); want a MisuseError naming strayGoexit", name, o.r.Err, o.returned)
		}
		// Negative: EndGoroutine on the loop is a failure already recorded.
		recorded := errors.New("recorded")
		o = c(func() {
			s.Fail(recorded)
			s.EndGoroutine()
		})
		if !o.returned || o.r.Err != recorded {
			t.Fatalf("%s: EndGoroutine on the loop gave %v; want the recorded failure alone", name, o.r.Err)
		}
	}
}

// Verifies: [misuse-reported] (the test's own goroutine after Run)
// Fails if: a World operation from the goroutine that called Run, once it
// has returned, returns as a no-op instead of panicking with a
// MisuseError (the loop runs on a goroutine of its own, so the caller
// must still be known); or, the negative case, the same operation on the
// run's own goroutine fails it.
func TestWorldAfterRunPanics(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1})
	var w0 *dst.World
	r := sim.Run(func(w *dst.World) { w0 = w; w.Sleep(time.Millisecond) })
	if r.Err != nil {
		t.Fatalf("the run's own Sleep: %v", r.Err)
	}
	func() {
		defer func() {
			var me *sched.MisuseError
			if p := recover(); p == nil {
				t.Fatal("a Sleep from the test's goroutine after Run returned")
			} else if err, ok := p.(error); !ok || !errors.As(err, &me) {
				t.Fatalf("it panicked with %v; want a MisuseError", p)
			}
		}()
		w0.Sleep(time.Millisecond)
	}()
}

// Verifies: [loop-goexit-no-hang] (a panic escaping the loop)
// Fails if: a panic that escapes Run's loop doesn't reach the caller as a
// *LoopPanic carrying the value and the loop goroutine's stack.
func TestLoopPanicKeepsStack(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1})
	defer func() {
		lp, ok := recover().(*sched.LoopPanic)
		if !ok || lp.Value != "done" || !strings.Contains(lp.Stack, "loopDone") {
			t.Fatalf("got %#v; want a LoopPanic with the value and loopDone in the loop's stack", lp)
		}
	}()
	sim.S.Spawn(sim.Machine("m").M, "main", func() {})
	sim.S.Run(func() bool { loopDone(); return false })
}

func loopDone() { panic("done") }
