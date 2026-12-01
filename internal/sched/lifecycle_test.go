package sched_test

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [dead-runs-nothing]
// Fails if: a goroutine started for a crashed machine runs (directly, by
// AfterFunc or by AfterDone), or a timer of a dead incarnation fires or
// moves the clock (a killed goroutine's Sleep, a dead process's Timer or
// context deadline); or, the negative case, the same goroutines and
// timers of a live machine don't.
func TestDeadRunsNothing(t *testing.T) {
	run := func(kill bool) (ran []string, end time.Duration, err error) {
		s := simworld.New(simworld.Options{Seed: 1})
		a := s.Machine("a")
		r := s.Run(func(w *dst.World) {
			aw := a.World
			aw.Go(func() { aw.Sleep(time.Hour) })
			aw.AfterFunc(2*time.Hour, func() { ran = append(ran, "afterfunc") })
			tm := aw.NewTimer(3 * time.Hour)
			ctx, cancel := dst.WithTimeout(aw, context.Background(), 4*time.Hour)
			defer cancel()
			dst.AfterDone(ctx, func() { ran = append(ran, "afterdone") })
			w.Sleep(time.Millisecond)
			if kill {
				s.S.Kill(a.M)
			}
			aw.GoNamed("late", func() { ran = append(ran, "late") })
			w.Sleep(time.Millisecond)
			_ = tm
			dst.MakeChan[int](w, 0).Recv() // ends the run in a deadlock
		})
		return ran, s.S.Now(), r.Err
	}
	ran, end, err := run(true)
	var dl *sched.DeadlockError
	if len(ran) != 0 || !errors.As(err, &dl) {
		t.Fatalf("a killed machine's goroutines ran: %v (err %v)", ran, err)
	}
	if end != 2*time.Millisecond || !strings.Contains(err.Error(), "t=2ms") {
		t.Fatalf("dead timers moved the clock to %v: %v", end, err)
	}
	// Negative: alive, everything runs, and the clock reaches the deadline.
	ran, end, err = run(false)
	if strings.Join(ran, ",") != "late,afterfunc,afterdone" || end != 4*time.Hour || !errors.As(err, &dl) {
		t.Fatalf("live machine: ran %v, clock %v, err %v", ran, end, err)
	}
}

// Verifies: [nothing-leaks] with goroutines started during the unwind
// Fails if: a goroutine a deferred function starts at Shutdown (a cancel
// that fires an AfterDone) is left parked after the run; or, the
// negative case, the same AfterDone mid-run doesn't start its goroutine.
func TestShutdownStartsNothing(t *testing.T) {
	runtime.GC()
	before := runtime.NumGoroutine()
	for seed := uint64(1); seed <= 5; seed++ {
		s := simworld.New(simworld.Options{Seed: seed})
		s.Run(func(w *dst.World) {
			w.Go(func() {
				ctx, cancel := dst.WithCancel(w, context.Background())
				defer cancel() // at Shutdown: fires the AfterDone
				dst.AfterDone(ctx, func() {})
				dst.MakeChan[int](w, 0).Recv() // blocked when the run ends
			})
			w.Sleep(time.Millisecond)
		})
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Fatalf("%d goroutines before, %d after the runs", before, n)
	}
	// Negative: canceled mid-run, the AfterDone goroutine starts.
	started := false
	simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		ctx, cancel := dst.WithCancel(w, context.Background())
		dst.AfterDone(ctx, func() { started = true })
		cancel()
		w.Sleep(time.Millisecond)
	})
	if !started {
		t.Fatal("AfterDone's goroutine didn't start mid-run")
	}
}

// Verifies: [callbacks-fail-the-run]
// Fails if: a panic in a timer callback or an invariant, or a World
// operation that waits in a callback, escapes Run (the test panics) or
// doesn't fail the run; or, the negative case, a callback that only
// readies goroutines fails it.
func TestCallbacksFailTheRun(t *testing.T) {
	for _, c := range []struct {
		name string
		opts simworld.Options
		prog func(s *simworld.Sim) func(w *dst.World)
		want string
	}{
		{"timer panics", simworld.Options{}, func(s *simworld.Sim) func(w *dst.World) {
			return func(w *dst.World) {
				s.S.At(time.Millisecond, func() { panic("boom") })
				w.Sleep(time.Second)
			}
		}, "a timer callback at t=1ms panicked: boom"},
		{"timer waits", simworld.Options{}, func(s *simworld.Sim) func(w *dst.World) {
			return func(w *dst.World) {
				s.S.At(time.Millisecond, func() { w.Gosched() })
				w.Sleep(time.Second)
			}
		}, "a callback run between steps"},
		{"invariant panics", simworld.Options{AfterStep: func() error { panic("bad invariant") }}, func(s *simworld.Sim) func(w *dst.World) {
			return func(w *dst.World) { w.Sleep(time.Second) }
		}, "an invariant (AfterStep) panicked: bad invariant"},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.opts.Seed = 1
			s := simworld.New(c.opts)
			r := s.Run(c.prog(s))
			if r.Err == nil || !strings.Contains(r.Err.Error(), c.want) || r.Seed != 1 {
				t.Fatalf("got %v, want a failure containing %q", r.Err, c.want)
			}
			if s.S.Now() >= time.Second {
				t.Fatalf("the run went on to %v after the failure", s.S.Now())
			}
		})
	}
	// Negative: a callback that only wakes goroutines (a Cond's
	// Broadcast) is fine, and the waiter wakes.
	s := simworld.New(simworld.Options{Seed: 1})
	woke := false
	r := s.Run(func(w *dst.World) {
		var mu dst.Mutex
		c := dst.NewCond(&mu)
		ready := false
		s.S.At(time.Millisecond, func() { ready = true; c.Broadcast() })
		mu.Lock()
		for !ready {
			c.Wait()
		}
		mu.Unlock()
		woke = true
	})
	if r.Err != nil || !woke {
		t.Fatalf("err %v, woke %v", r.Err, woke)
	}
}

// Verifies: [timer-livelock-reported]
// Fails if: a callback that re-arms itself at the same instant spins the
// run forever (the test times out) instead of failing it with a
// LimitError; or, the negative case, a large burst of timers at one
// instant (more than a ticker's worth, fewer than the limit) fails.
func TestTimerLivelockReported(t *testing.T) {
	s := simworld.New(simworld.Options{Seed: 1})
	r := s.Run(func(w *dst.World) {
		var again func()
		again = func() { s.S.At(s.S.Now(), again) }
		s.S.At(time.Millisecond, again)
		w.Sleep(time.Second)
	})
	var le *sched.LimitError
	if !errors.As(r.Err, &le) || !strings.Contains(r.Err.Error(), "at t=1ms with no goroutine taking a step") {
		t.Fatalf("got %v, want a LimitError at t=1ms", r.Err)
	}
	// Negative: 50000 timers at one instant are a burst, not a livelock.
	s = simworld.New(simworld.Options{Seed: 1})
	r = s.Run(func(w *dst.World) {
		for range 50000 {
			s.S.At(time.Millisecond, func() {})
		}
		w.Sleep(time.Second)
	})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
}

// Verifies: [wakeup-survives-kill]
// Fails if: the wake-up an Unlock gave a waiter of another machine, killed
// before it ran, is lost: the other waiter stays parked on a free lock;
// or, the negative case, that killed waiter wasn't the one woken (it
// takes the lock first when not killed).
func TestWakeupSurvivesKill(t *testing.T) {
	run := func(kill bool) (order []string) {
		s := simworld.New(simworld.Options{Seed: 1})
		a := s.Machine("a")
		var mu dst.Mutex
		s.Run(func(w *dst.World) {
			mu.Lock()
			a.World.Go(func() { mu.Lock(); order = append(order, "a"); mu.Unlock() }) // first waiter
			w.Sleep(time.Millisecond)
			w.Go(func() { mu.Lock(); order = append(order, "main"); mu.Unlock() }) // second
			w.Sleep(time.Millisecond)
			mu.Unlock() // wakes a's waiter only (Unlock doesn't yield)
			if kill {
				s.S.Kill(a.M)
			}
			w.Sleep(time.Second)
		})
		return order
	}
	if got := run(true); strings.Join(got, ",") != "main" {
		t.Fatalf("killed first waiter: order %v, want the second waiter to get the lock", got)
	}
	if got := run(false); strings.Join(got, ",") != "a,main" {
		t.Fatalf("negative: order %v, want a's waiter woken first", got)
	}
}

// Verifies: [hooks-dont-wait]
// Fails if: a crash hook's World operation that yields unwinds the
// crashing goroutine silently (its defers run, the remaining hooks are
// skipped, the run passes) instead of failing the run as misuse; or, the
// negative case, a hook that releases state without waiting fails it.
func TestHooksDontWait(t *testing.T) {
	run := func(hook func(w *dst.World)) error {
		s := simworld.New(simworld.Options{Seed: 1})
		a := s.Machine("a")
		return s.Run(func(w *dst.World) {
			a.M.OnCrash(func() { hook(w) })
			a.World.Go(func() { s.S.Kill(a.M) })
			w.Sleep(time.Millisecond)
		}).Err
	}
	err := run(func(w *dst.World) { w.Gosched() })
	var me *sched.MisuseError
	if !errors.As(err, &me) || !strings.Contains(err.Error(), "a crash hook") {
		t.Fatalf("got %v, want a MisuseError naming the crash hook", err)
	}
	// Negative: a hook that only broadcasts is fine.
	c := dst.NewCond(nopLocker{})
	if err := run(func(*dst.World) { c.Broadcast() }); err != nil {
		t.Fatal(err)
	}
}

type nopLocker struct{}

func (nopLocker) Lock()   {}
func (nopLocker) Unlock() {}
