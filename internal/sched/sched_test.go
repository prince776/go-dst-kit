package sched_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/internal/worldtest"
)

// everything runs the whole contract suite as one program: goroutines,
// channels, select, timers, locks and contexts together.
func everything(w *dst.World) {
	for _, c := range worldtest.Checks {
		c.Fn(w)
	}
}

// leaky decides what to send by map iteration order, which Go randomizes
// per run: nondeterminism the simulator doesn't control.
func leaky(w *dst.World) {
	c := dst.MakeChan[int](w, 0)
	w.Go(func() {
		for k := range map[int]bool{1: true, 2: true, 3: true, 4: true} {
			c.Send(k)
		}
		c.Close()
	})
	for v := range c.All() {
		if v%2 == 0 {
			w.Sleep(time.Millisecond)
		}
	}
}

// Verifies: [seed-replays]
// Fails if: a seed's run differs between runs or between GOMAXPROCS
// settings; or the fingerprint misses real nondeterminism.
func TestSeedReplays(t *testing.T) {
	sums := func() []uint64 {
		var out []uint64
		for seed := uint64(1); seed <= 20; seed++ {
			r := simworld.Run(simworld.Options{Seed: seed}, everything)
			if r.Err != nil {
				t.Fatalf("seed %d: %v", seed, r.Err)
			}
			out = append(out, r.Fingerprint)
			out = append(out, r.Checkpoints...)
		}
		return out
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))
	runtime.GOMAXPROCS(1)
	a := sums()
	runtime.GOMAXPROCS(8)
	b, c := sums(), sums()
	if !slices.Equal(a, b) || !slices.Equal(b, c) {
		t.Fatal("the same seeds gave different runs")
	}
	// Negative: a leak of real nondeterminism changes the fingerprint.
	seen := map[uint64]bool{}
	for range 200 { // 30 runs falsely failed about 2 in 10,000; 200 about 1e-25
		seen[simworld.Run(simworld.Options{Seed: 7}, leaky).Fingerprint] = true
	}
	if len(seen) < 2 {
		t.Fatal("map-order nondeterminism didn't change the fingerprint in 200 runs")
	}
}

// Verifies: [leak-reported]
// Fails if: a goroutine blocked outside the World hangs the run instead of
// failing it with the goroutine's name.
func TestLeakReported(t *testing.T) {
	raw := make(chan int)
	defer close(raw)
	r := simworld.Run(simworld.Options{Seed: 1, Watchdog: 200 * time.Millisecond}, func(w *dst.World) {
		w.GoNamed("leaky", func() { <-raw })
		w.Sleep(time.Second)
	})
	if r.Err == nil || !strings.Contains(r.Err.Error(), "leaky") || !strings.Contains(r.Err.Error(), "outside the World") {
		t.Fatalf("got %v", r.Err)
	}
}

// Verifies: [panic-reported]
// Fails if: a panic isn't reported, or its stack doesn't start at the
// user's code.
func TestPanicReported(t *testing.T) {
	r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		c := dst.MakeChan[int](w, 0)
		c.Close()
		w.GoNamed("closer", func() { boom(c) })
		w.Sleep(time.Second)
	})
	var pe *sched.PanicError
	if !errors.As(r.Err, &pe) || !strings.Contains(pe.Task, "closer") || fmt.Sprint(pe.Value) != "send on closed channel" {
		t.Fatalf("got %v", r.Err)
	}
	if first := strings.SplitN(pe.Stack, "\n", 2)[0]; !strings.Contains(first, "sched_test.boom") {
		t.Fatalf("stack starts at %q, want the user's boom:\n%s", first, pe.Stack)
	}
}

func boom(c dst.Chan[int]) { c.Send(1) }

// Verifies: [crash-is-final]
// Fails if: a crashed machine's goroutine runs again, or its deferred
// functions run at the crash.
func TestCrashIsFinal(t *testing.T) {
	s := simworld.New(simworld.Options{Seed: 3})
	a := s.Machine("a")
	var ticks, deferred atomic.Int32
	afterSelfCrash := false
	r := s.Run(func(w *dst.World) {
		a.World.GoNamed("ticker", func() {
			defer deferred.Add(1)
			for {
				ticks.Add(1)
				a.World.Sleep(time.Millisecond)
			}
		})
		w.Sleep(10 * time.Millisecond)
		if ticks.Load() == 0 {
			panic("the ticker never ran before the crash")
		}
		s.S.Crash(a.M)
		n := ticks.Load()
		w.Sleep(10 * time.Millisecond)
		if ticks.Load() != n || deferred.Load() != 0 {
			panic("a crashed machine's goroutine ran")
		}
		// A goroutine that crashes its own machine never continues.
		s.S.Restart(a.M)
		a.World.GoNamed("self", func() {
			s.S.Crash(a.M)
			afterSelfCrash = true
		})
		w.Sleep(10 * time.Millisecond)
	})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if afterSelfCrash {
		t.Fatal("code after a self-crash ran")
	}
}

// Verifies: [nothing-leaks]
// Fails if: a goroutine of a finished run (blocked, crashed, never
// started, or one whose deferred cancel would fire an AfterDone) runs
// again after Run and Shutdown return, or is still registered (Active);
// or the goroutines left behind aren't exactly the ones Parked counts
// (the process's goroutines grow by other than Parked's growth, or by
// fewer than the 11 each run leaves for sure), or Parked's runs don't
// count each run; or, the negative case, a run whose goroutines all return leaves a
// goroutine, or counts in Parked.
func TestNothingLeaks(t *testing.T) {
	settle := func(want func(n int) bool) int { // the loops' watchdog goroutines exit on their own
		deadline := time.Now().Add(2 * time.Second)
		for !want(runtime.NumGoroutine()) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		return runtime.NumGoroutine()
	}
	runtime.GC()
	// The baseline waits for goroutines earlier tests left exiting (their
	// loops' watchdogs), as TestLeakChecksExemptHalted's does: it's the
	// count once it has held for 100ms.
	before := runtime.NumGoroutine()
	for deadline, still := time.Now().Add(2*time.Second), time.Now(); time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
		if n := runtime.NumGoroutine(); n != before {
			before, still = n, time.Now()
		} else if time.Since(still) >= 100*time.Millisecond {
			break
		}
	}
	g0, r0 := sched.Parked()
	var ran atomic.Int32
	const seeds, each = 20, 11
	for seed := uint64(1); seed <= seeds; seed++ {
		s := simworld.New(simworld.Options{Seed: seed})
		a := s.Machine("a")
		s.Run(func(w *dst.World) {
			c := dst.MakeChan[int](w, 0)
			for range 5 {
				w.Go(func() { c.Recv(); ran.Add(1) }) // blocked forever
				a.World.Go(func() { a.World.Sleep(time.Hour); ran.Add(1) })
			}
			w.Go(func() {
				ctx, cancel := dst.WithCancel(w, context.Background())
				defer cancel() // would fire the AfterDone
				dst.AfterDone(ctx, func() { ran.Add(1) })
				c.Recv()
			})
			w.Sleep(time.Millisecond)
			s.S.Crash(a.M)
			w.Go(func() {}) // runs or not, as the seed decides
		})
	}
	g1, r1 := sched.Parked()
	if got := settle(func(n int) bool { return n-before == int(g1-g0) }); got-before != int(g1-g0) || g1-g0 < seeds*each || r1-r0 != seeds {
		t.Fatalf("goroutines grew by %d, Parked by %d (want %d or more) in %d runs (want %d)", got-before, g1-g0, seeds*each, r1-r0, seeds)
	}
	time.Sleep(50 * time.Millisecond)
	if ran.Load() != 0 || sched.Active() {
		t.Fatalf("after the runs: %d statements of their goroutines ran; a simulation is active: %v", ran.Load(), sched.Active())
	}
	// Negative: goroutines that return leave nothing.
	base := runtime.NumGoroutine()
	simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		var wg dst.WaitGroup
		for range 5 {
			wg.Go(w, func() { w.Sleep(time.Millisecond) })
		}
		wg.Wait()
	})
	if g2, r2 := sched.Parked(); g2 != g1 || r2 != r1 || settle(func(n int) bool { return n == base }) != base {
		t.Fatalf("a run whose goroutines returned: Parked %d/%d -> %d/%d, goroutines %d -> %d", g1, r1, g2, r2, base, runtime.NumGoroutine())
	}
}

// Verifies: [leak-checks-exempt-halted]
// Fails if a check counting Unparked sees the goroutines runs left parked
// for good as a leak (it changes across runs that leave 5 each), or
// misses a real one (a raw goroutine left blocked doesn't add one).
func TestLeakChecksExemptHalted(t *testing.T) {
	settle := func(want int) int { // the loops' watchdog goroutines exit on their own
		deadline := time.Now().Add(2 * time.Second)
		for sched.Unparked() != want && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		return sched.Unparked()
	}
	// The baseline waits for goroutines earlier tests left exiting (their
	// loops' watchdogs): it's the count once it has held for 100ms.
	base := sched.Unparked()
	for deadline, still := time.Now().Add(2*time.Second), time.Now(); time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
		if n := sched.Unparked(); n != base {
			base, still = n, time.Now()
		} else if time.Since(still) >= 100*time.Millisecond {
			break
		}
	}
	g0, _ := sched.Parked()
	for seed := uint64(1); seed <= 5; seed++ {
		simworld.Run(simworld.Options{Seed: seed}, func(w *dst.World) {
			c := dst.MakeChan[int](w, 0)
			for range 5 {
				w.Go(func() { c.Recv() }) // parked for good at the end
			}
			w.Sleep(time.Millisecond)
		})
	}
	if g1, _ := sched.Parked(); g1-g0 != 25 || settle(base) != base {
		t.Fatalf("runs that left %d goroutines parked changed Unparked from %d to %d", g1-g0, base, sched.Unparked())
	}
	stop := make(chan struct{})
	go func() { <-stop }() // a real leak
	if got := settle(base + 1); got != base+1 {
		t.Fatalf("a raw goroutine left blocked: Unparked %d, want %d", got, base+1)
	}
	close(stop)
	settle(base)
}

// Verifies: [one-at-a-time]
// Fails if: two simulated goroutines execute at the same moment.
func TestOneAtATime(t *testing.T) {
	var inside, worst atomic.Int32
	section := func() {
		n := inside.Add(1)
		for m := worst.Load(); n > m && !worst.CompareAndSwap(m, n); m = worst.Load() {
		}
		for range 200 {
			runtime.Gosched()
		}
		inside.Add(-1)
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(8))
	r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		var wg dst.WaitGroup
		for range 8 {
			wg.Go(w, func() {
				for range 20 {
					section()
					w.Sleep(0)
				}
			})
		}
		wg.Wait()
	})
	if r.Err != nil || worst.Load() != 1 {
		t.Fatalf("err %v, %d at once", r.Err, worst.Load())
	}
	// Negative: the detector sees real goroutines overlap.
	worst.Store(0)
	start := make(chan struct{})
	done := make(chan struct{})
	for range 8 {
		go func() {
			<-start
			for range 20 {
				section()
			}
			done <- struct{}{}
		}()
	}
	close(start)
	for range 8 {
		<-done
	}
	if worst.Load() < 2 {
		t.Fatal("the detector never saw real goroutines overlap")
	}
}

// Verifies: [registry-forgets-finished] with real tasks: after tasks
// finish, raw goroutines and new tasks started in their place are never
// identified as one of them (the runtime reuses finished goroutines' g).
// Fails if: a task's registry entry outlives its goroutine (check by
// hand: skip the Delete in unregister).
func TestFinishedTasksAreForgotten(t *testing.T) {
	for seed := uint64(1); seed <= 20; seed++ {
		r := simworld.Run(simworld.Options{Seed: seed}, func(w *dst.World) {
			finished := map[*sched.Task]bool{}
			var wg dst.WaitGroup
			for range 50 {
				wg.Add(1)
				w.Go(func() {
					defer wg.Done()
					finished[sched.CurrentTask()] = true
				})
			}
			wg.Wait()
			w.Sleep(time.Millisecond) // the tasks' goroutines exit
			for range 200 {
				done := make(chan *sched.Task)
				go func() { done <- sched.CurrentTask() }() // raw: no World operation
				if got := <-done; got != nil {
					t.Errorf("seed %d: a raw goroutine was identified as task %v", seed, got)
				}
			}
			for range 50 {
				wg.Add(1)
				w.Go(func() {
					defer wg.Done()
					if cur := sched.CurrentTask(); finished[cur] {
						t.Errorf("seed %d: a new task was identified as finished task %v", seed, cur)
					}
				})
			}
			wg.Wait()
		})
		if r.Err != nil {
			t.Fatalf("seed %d: %v", seed, r.Err)
		}
	}
}
