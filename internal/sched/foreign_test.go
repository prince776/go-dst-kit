package sched_test

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/cthread"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

type finObj struct{ b [64]byte }

// finalizerRuns reports whether a finalizer set now runs within a second.
func finalizerRuns() bool {
	done := make(chan struct{})
	func() {
		o := &finObj{}
		runtime.SetFinalizer(o, func(*finObj) { close(done) })
	}()
	for range 100 {
		runtime.GC()
		select {
		case <-done:
			return true
		case <-time.After(10 * time.Millisecond):
		}
	}
	return false
}

// Verifies: [foreign-caller-survives]
// Fails if: a World operation from the finalizer goroutine, or from a
// thread C created (a C library's callback), during a run doesn't fail
// the run with a MisuseError naming it; or the goroutine doesn't go on
// past it (the finalizer's next statement, the callback's return); or a
// finalizer set afterwards never runs (the finalizer goroutine was
// ended); or the process dies (a C thread ended with runtime.Goexit is
// a fatal error); or, the negative case, the same operations from the
// run's own goroutine fail it.
func TestForeignCallerSurvives(t *testing.T) {
	var before, after atomic.Int32
	r := simworld.Run(simworld.Options{Seed: 1, StallWarn: -1}, func(w *dst.World) {
		c := dst.MakeChan[int](w, 4)
		func() {
			o := &finObj{}
			runtime.SetFinalizer(o, func(*finObj) {
				before.Add(1)
				c.TrySend(1) // a World operation on the finalizer goroutine
				w.Sleep(time.Millisecond)
				after.Add(1)
			})
		}()
		// A real wait: the finalizer runs mid-run, when the collector gets
		// to it (seen, with 5s for a loaded machine).
		for i := 0; i < 1000 && before.Load() == 0; i++ {
			runtime.GC()
			time.Sleep(5 * time.Millisecond)
		}
		w.Sleep(time.Millisecond)
	})
	// The finalizer goroutine goes on in its own time, after the run.
	for i := 0; i < 1000 && before.Load() == 1 && after.Load() == 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	var me *sched.MisuseError
	if !errors.As(r.Err, &me) || !strings.Contains(r.Err.Error(), "finalizer") || before.Load() != 1 {
		t.Fatalf("finalizer: got %v (ran %d), want a MisuseError naming finalizers", r.Err, before.Load())
	}
	if after.Load() != 1 {
		t.Fatal("the finalizer didn't go on past its World operations")
	}
	if !finalizerRuns() {
		t.Fatal("a finalizer set after the run never ran: the finalizer goroutine was ended")
	}

	if !cthread.Available {
		t.Log("cgo off: the C thread case is skipped")
	} else {
		var back atomic.Bool
		r = simworld.Run(simworld.Options{Seed: 1, StallWarn: -1}, func(w *dst.World) {
			c := dst.MakeChan[int](w, 0)
			cthread.Run(func() {
				w.Sleep(time.Millisecond) // a World operation on a C thread
				c.Send(1)
				back.Store(true)
			})
			w.Sleep(time.Millisecond)
		})
		if !errors.As(r.Err, &me) || !back.Load() {
			t.Fatalf("C thread: got %v, went on %v; want a MisuseError and the callback to return", r.Err, back.Load())
		}
	}

	// Negative: the run's own goroutine makes the same operations.
	r = simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		c := dst.MakeChan[int](w, 4)
		c.TrySend(1)
		w.Sleep(time.Millisecond)
	})
	if r.Err != nil {
		t.Fatalf("the run's own operations failed it: %v", r.Err)
	}
}

// Verifies: [misuse-reported] (an object of another run)
// Fails if: a task that uses a World object of another run (a channel,
// a timer, a goroutine start through a World, a context), ended or
// running beside it, passes, or goes on past the operation, or fails
// the other run instead of its own; or, the negative case, the same
// objects used by their own run fail it.
func TestOtherRunsObject(t *testing.T) {
	type objs struct {
		c      dst.Chan[int]
		tm     *dst.Timer
		w      *dst.World
		ctx    context.Context
		cancel context.CancelFunc
	}
	uses := map[string]func(o objs){
		"channel": func(o objs) { o.c.Send(1) },
		"timer":   func(o objs) { o.tm.Reset(time.Millisecond) },
		"Go":      func(o objs) { o.w.Go(func() {}) },
		"context": func(o objs) { dst.Done(o.ctx).Recv() },
	}
	mk := func(w *dst.World) objs {
		ctx, cancel := dst.WithCancel(w, context.Background())
		return objs{dst.MakeChan[int](w, 0), w.NewTimer(time.Hour), w, ctx, cancel}
	}
	check := func(what string, r simworld.Result, past bool) {
		t.Helper()
		if r.Err == nil || !strings.Contains(r.Err.Error(), "of another run") || past {
			t.Fatalf("%s: got %v, went past it %v; want the user's run to fail with an object of another run", what, r.Err, past)
		}
	}
	for name, use := range uses {
		// Sequential: the object's run has ended.
		var o objs
		simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) { o = mk(w) })
		var past bool
		r := simworld.Run(simworld.Options{Seed: 2}, func(w *dst.World) {
			use(o)
			past = true
		})
		check(name+" (ended run)", r, past)

		// Parallel: the object's run is running.
		ready, release := make(chan objs, 1), atomic.Bool{}
		owner := make(chan simworld.Result, 1)
		go func() {
			owner <- simworld.Run(simworld.Options{Seed: 3, StallWarn: -1}, func(w *dst.World) {
				ready <- mk(w)
				for !release.Load() {
					w.Sleep(time.Millisecond)
				}
			})
		}()
		o = <-ready
		past = false
		r = simworld.Run(simworld.Options{Seed: 4}, func(w *dst.World) {
			use(o)
			past = true
		})
		release.Store(true)
		check(name+" (running run)", r, past)
		if ro := <-owner; ro.Err != nil {
			t.Fatalf("%s: the object's own run failed: %v", name, ro.Err)
		}
	}
	// Negative: each object used by its own run.
	for name, use := range uses {
		r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
			o := mk(w)
			w.Go(func() { o.c.Recv() })
			o.cancel()
			use(o)
		})
		if r.Err != nil {
			t.Fatalf("%s used by its own run: %v", name, r.Err)
		}
	}
}

// Verifies: [chan-panics-match-go]
// Fails if: in a simulation, a send on a closed channel (direct, parked,
// or a select's), a close of a closed or nil channel, or MakeChan with a
// negative size doesn't panic, or
// panics with a value that isn't a runtime.Error or whose message
// differs from what the same misuse of a Go channel panics with.
func TestChanPanicsMatchGo(t *testing.T) {
	catch := func(f func()) (v any) {
		defer func() { v = recover() }()
		f()
		return nil
	}
	real := map[string]any{
		"send":  catch(func() { c := make(chan int, 1); close(c); c <- 1 }),
		"close": catch(func() { c := make(chan int); close(c); close(c) }),
		"make":  catch(func() { n := -1; _ = make(chan int, n) }),
		"nil":   catch(func() { var c chan int; close(c) }),
	}
	sim := map[string]any{}
	r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		sim["send"] = catch(func() { c := dst.MakeChan[int](w, 1); c.Close(); c.Send(1) })
		sim["blocked send"] = catch(func() {
			c := dst.MakeChan[int](w, 0)
			w.Go(func() { w.Sleep(time.Millisecond); c.Close() })
			c.Send(1) // parked when the close comes
		})
		sim["close"] = catch(func() { c := dst.MakeChan[int](w, 0); c.Close(); c.Close() })
		sim["make"] = catch(func() { dst.MakeChan[int](w, -1) })
		sim["nil"] = catch(func() { var c dst.Chan[int]; c.Close() })
		sim["select send"] = catch(func() {
			c := dst.MakeChan[int](w, 0)
			w.Go(func() { w.Sleep(time.Millisecond); c.Close() })
			dst.Select(w, dst.OnSend(c, 1, nil)) // waiting when the close comes
		})
	})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	real["blocked send"], real["select send"] = real["send"], real["send"]
	for k, want := range real {
		got := sim[k]
		re, ok := got.(runtime.Error)
		if !ok || re.Error() != want.(runtime.Error).Error() {
			t.Errorf("%s: simulated panic %T %v, want a runtime.Error %q", k, got, got, want)
		}
	}
}

// Verifies: [foreign-reads-fail]
// Fails if: a read of a simulation's state (the World's clock, its
// randomness, a channel's length) from a goroutine the World didn't start
// passes, or doesn't fail the run with a MisuseError naming it, or
// doesn't go on past the read; or a draw from it moves the run's stream
// (the task's next draw differs from a clean run's); or, the negative
// case, the same reads from the run's own goroutine fail it.
func TestForeignReadsFail(t *testing.T) {
	reads := map[string]func(w *dst.World, c dst.Chan[int]){
		"Now":      func(w *dst.World, _ dst.Chan[int]) { w.Now() },
		"Since":    func(w *dst.World, _ dst.Chan[int]) { w.Since(time.Time{}) },
		"Until":    func(w *dst.World, _ dst.Chan[int]) { w.Until(time.Time{}) },
		"Rand":     func(w *dst.World, _ dst.Chan[int]) { w.Rand().Uint64() },
		"Stream":   func(w *dst.World, _ dst.Chan[int]) { w.Rand().Stream("x").Uint64() },
		"MathRand": func(w *dst.World, _ dst.Chan[int]) { w.MathRand().Int() },
		"Len":      func(_ *dst.World, c dst.Chan[int]) { c.Len() },
	}
	// run reads from a raw goroutine (foreign) or the task itself, then
	// takes the task's first draw.
	run := func(read func(*dst.World, dst.Chan[int]), foreign bool) (simworld.Result, uint64, bool) {
		var draw uint64
		var past atomic.Bool
		r := simworld.Run(simworld.Options{Seed: 1, StallWarn: -1}, func(w *dst.World) {
			c := dst.MakeChan[int](w, 4)
			c.TrySend(1)
			if read != nil && foreign {
				done := make(chan struct{})
				go func() { read(w, c); past.Store(true); close(done) }()
				<-done // a real wait, holding the baton
			} else if read != nil {
				read(w, c)
				past.Store(true)
			}
			draw = w.Rand().Uint64()
		})
		return r, draw, past.Load()
	}
	_, clean, _ := run(nil, false)
	var me *sched.MisuseError
	for name, read := range reads {
		r, draw, past := run(read, true)
		if !errors.As(r.Err, &me) || !strings.Contains(r.Err.Error(), "didn't start") || !past {
			t.Errorf("%s from a foreign goroutine: got %v, went past it %v; want a MisuseError and the goroutine to go on", name, r.Err, past)
		}
		if draw != clean {
			t.Errorf("%s from a foreign goroutine moved the run's stream: the task drew %x, a clean run %x", name, draw, clean)
		}
		// Negative: the run's own goroutine reads.
		if r, _, _ := run(read, false); r.Err != nil {
			t.Errorf("%s from the run's own goroutine failed it: %v", name, r.Err)
		}
	}
}
