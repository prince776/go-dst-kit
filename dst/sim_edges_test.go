package dst_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/internal/worldhook"
	"github.com/prince776/go-dst-kit/realworld"
)

// Verifies: [in-step-wakes]
// Fails if: a Mutex Unlock, an RWMutex Unlock or a WaitGroup Done made by
// a callback between steps (a context's deadline running an
// AfterDoneSync function) leaves the simulated waiter parked (the run
// deadlocks); or, the negative case, a Lock in such a callback, which
// would wait, doesn't fail the run as misuse.
func TestInStepWakes(t *testing.T) {
	for _, kind := range []string{"Mutex", "RWMutex", "WaitGroup"} {
		t.Run(kind, func(t *testing.T) {
			r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
				var mu dst.Mutex
				var rw dst.RWMutex
				var wg dst.WaitGroup
				var release, wait func()
				switch kind {
				case "Mutex":
					mu.Lock()
					release, wait = mu.Unlock, func() { mu.Lock(); mu.Unlock() }
				case "RWMutex":
					rw.Lock()
					release, wait = rw.Unlock, func() { rw.RLock(); rw.RUnlock() }
				case "WaitGroup":
					wg.Add(1)
					release, wait = wg.Done, wg.Wait
				}
				ctx, cancel := dst.WithTimeout(w, context.Background(), time.Millisecond)
				defer cancel()
				worldhook.AfterDoneSync(ctx, release) // run by the loop at the deadline
				got := dst.MakeChan[int](w, 1)
				w.Go(func() { wait(); got.Send(1) })
				got.Recv()
			})
			if r.Err != nil {
				t.Fatalf("the waiter wasn't woken: %v", r.Err)
			}
		})
	}
	// Negative: a Lock in a callback, of a lock the run's goroutines use,
	// is misuse.
	r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		var mu dst.Mutex
		mu.Lock()
		ctx, cancel := dst.WithTimeout(w, context.Background(), time.Millisecond)
		defer cancel()
		worldhook.AfterDoneSync(ctx, mu.Lock)
		w.Sleep(time.Second)
	})
	var me *sched.MisuseError
	if !errors.As(r.Err, &me) {
		t.Fatalf("a Lock in a callback: got %v, want a MisuseError", r.Err)
	}
	// An invariant that takes a free lock (and a read lock) and releases
	// it changes no schedule, though goroutines wait on those locks.
	prog := func(w *dst.World, mu *dst.Mutex, rw *dst.RWMutex) {
		var wg dst.WaitGroup
		for i := range 4 {
			wg.Go(w, func() {
				for range 5 {
					mu.Lock()
					rw.Lock()
					w.Sleep(time.Duration(1+i) * time.Millisecond) // held across a wait
					rw.Unlock()
					mu.Unlock()
					rw.RLock()
					w.Sleep(time.Millisecond)
					rw.RUnlock()
				}
			})
		}
		wg.Wait()
	}
	for seed := uint64(1); seed <= 10; seed++ {
		var mu dst.Mutex
		var rw dst.RWMutex
		plain := simworld.Run(simworld.Options{Seed: seed}, func(w *dst.World) { prog(w, &mu, &rw) })
		var mu2 dst.Mutex
		var rw2 dst.RWMutex
		looked := 0
		inv := simworld.Run(simworld.Options{Seed: seed, AfterStep: func() error {
			if mu2.TryLock() {
				mu2.Unlock()
				looked++
			}
			if rw2.TryRLock() {
				rw2.RUnlock()
			}
			return nil
		}}, func(w *dst.World) { prog(w, &mu2, &rw2) })
		if plain.Err != nil || inv.Err != nil || looked == 0 {
			t.Fatalf("seed %d: errs %v / %v, invariant took the lock %d times", seed, plain.Err, inv.Err, looked)
		}
		if plain.Fingerprint != inv.Fingerprint || plain.Steps != inv.Steps {
			t.Fatalf("seed %d: an invariant's lock changed the schedule: %x/%d vs %x/%d", seed, plain.Fingerprint, plain.Steps, inv.Fingerprint, inv.Steps)
		}
	}
}

// Verifies: [double-unlock-panics]
// Fails if: an Unlock of an unlocked Mutex, RWMutex Unlock or RUnlock of
// an unlocked RWMutex in a simulation ends the test process (sync's fatal
// error) or passes, instead of failing the run with a PanicError and its
// seed; or, the negative case, a matched Lock and Unlock fails.
func TestDoubleUnlockPanics(t *testing.T) {
	for _, c := range []struct {
		name string
		fn   func()
		want string
	}{
		{"Mutex", func() { var mu dst.Mutex; mu.Lock(); mu.Unlock(); mu.Unlock() }, "sync: unlock of unlocked mutex"},
		{"RWMutex.Unlock", func() { var mu dst.RWMutex; mu.Lock(); mu.Unlock(); mu.Unlock() }, "sync: Unlock of unlocked RWMutex"},
		{"RWMutex.RUnlock", func() { var mu dst.RWMutex; mu.RLock(); mu.RUnlock(); mu.RUnlock() }, "sync: RUnlock of unlocked RWMutex"},
	} {
		r := simworld.Run(simworld.Options{Seed: 7}, func(w *dst.World) { c.fn() })
		var pe *sched.PanicError
		if !errors.As(r.Err, &pe) || fmt.Sprint(pe.Value) != c.want || r.Seed != 7 {
			t.Errorf("%s: got %v, want a PanicError %q", c.name, r.Err, c.want)
		}
	}
	// Negative: matched pairs pass.
	r := simworld.Run(simworld.Options{Seed: 7}, func(w *dst.World) {
		var mu dst.Mutex
		var rw dst.RWMutex
		mu.Lock()
		mu.Unlock()
		rw.Lock()
		rw.Unlock()
		rw.RLock()
		rw.RLock()
		rw.RUnlock()
		rw.RUnlock()
	})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
}

// Verifies: [wg-reuse-panics]
// Fails if: an Add that brings a WaitGroup back up after its count
// reached zero, before the woken Wait has returned, leaves that Wait
// waiting again (or passing) instead of panicking with sync's message,
// reported with the run's seed; or, the negative case, an Add after the
// Wait returned (ordinary reuse) fails the run.
func TestWaitGroupReusePanics(t *testing.T) {
	const want = "sync: WaitGroup is reused before previous Wait has returned"
	for _, early := range []bool{true, false} {
		r := simworld.Run(simworld.Options{Seed: 7}, func(w *dst.World) {
			var wg dst.WaitGroup
			wg.Add(1)
			returned := dst.MakeChan[struct{}](w, 1)
			w.Go(func() {
				wg.Wait()
				returned.Send(struct{}{})
			})
			w.Sleep(time.Millisecond) // the Wait is parked
			wg.Done()
			if !early {
				returned.Recv()
			}
			wg.Add(1) // early: before the woken Wait has run
			w.Sleep(time.Millisecond)
			wg.Done()
			wg.Wait()
		})
		var pe *sched.PanicError
		switch {
		case early && (!errors.As(r.Err, &pe) || fmt.Sprint(pe.Value) != want || r.Seed != 7):
			t.Errorf("Add before the woken Wait returned: got %v, want a PanicError %q", r.Err, want)
		case !early && r.Err != nil:
			t.Errorf("Add after the Wait returned: %v", r.Err)
		}
	}
}

// Verifies: [dead-holder-reported]
// Fails if: a process waiting for a Mutex (or RWMutex) shared with
// another process (as a package-level one is), which a killed goroutine
// of that process holds, hangs (a deadlock) instead of
// failing the run as misuse naming the holder; or, the negative case,
// waiting for a live holder fails.
func TestDeadHolderReported(t *testing.T) {
	run := func(kill, rw bool) error {
		s := simworld.New(simworld.Options{Seed: 1})
		a := s.Machine("a")
		var mu dst.Mutex // shared by both processes, as package state is
		var rmu dst.RWMutex
		lock, unlock := mu.Lock, mu.Unlock
		if rw {
			lock, unlock = rmu.Lock, rmu.Unlock
		}
		return s.Run(func(w *dst.World) {
			a.World.GoNamed("holder", func() {
				lock()
				defer unlock()
				a.World.Sleep(time.Second)
			})
			w.Sleep(time.Millisecond)
			if kill {
				a.Kill()
			}
			lock()
			unlock()
		}).Err
	}
	for _, rw := range []bool{false, true} {
		err := run(true, rw)
		var me *sched.MisuseError
		if !errors.As(err, &me) || !strings.Contains(err.Error(), "holder") || !strings.Contains(err.Error(), "which was killed") {
			t.Fatalf("rw %v: got %v, want a MisuseError naming the killed holder", rw, err)
		}
		if err := run(false, rw); err != nil { // negative: the holder lives and releases
			t.Fatalf("rw %v, live holder: %v", rw, err)
		}
	}
}

// Verifies: [timer-chans-receive-only]
// Fails if: Send, TrySend, OnSend or Close on a Timer's or Ticker's C or
// on Done's channel works in either World (in a simulation, a closed
// timer channel later panics in the scheduler); or, the negative case,
// they panic on an ordinary channel.
func TestTimerChansReceiveOnly(t *testing.T) {
	type op struct {
		name string
		fn   func(c dst.Chan[time.Time])
	}
	ops := []op{ // Close last: the negative case runs them in order
		{"Send", func(c dst.Chan[time.Time]) { c.Send(time.Time{}) }},
		{"TrySend", func(c dst.Chan[time.Time]) { c.TrySend(time.Time{}) }},
		{"OnSend", func(c dst.Chan[time.Time]) { dst.OnSend(c, time.Time{}, nil) }},
		{"Close", func(c dst.Chan[time.Time]) { c.Close() }},
	}
	panics := func(f func()) (p bool) {
		defer func() { p = recover() != nil }()
		f()
		return false
	}
	check := func(w *dst.World, where string) {
		ctx, cancel := dst.WithCancel(w, context.Background())
		defer cancel()
		done := dst.Done(ctx)
		for _, o := range ops {
			tm := w.NewTimer(time.Hour)
			tk := w.NewTicker(time.Hour)
			if !panics(func() { o.fn(tm.C) }) || !panics(func() { o.fn(tk.C) }) {
				t.Errorf("%s: %s on a timer's channel didn't panic", where, o.name)
			}
			tm.Stop()
			tk.Stop()
		}
		if !panics(func() { done.Send(struct{}{}) }) || !panics(func() { done.Close() }) {
			t.Errorf("%s: Send or Close on Done's channel didn't panic", where)
		}
		// Negative: an ordinary channel takes them.
		c := dst.MakeChan[time.Time](w, 1)
		for _, o := range ops {
			if o.name == "Send" {
				continue // would block (TrySend fills the buffer first)
			}
			if panics(func() { o.fn(c) }) {
				t.Errorf("%s: %s on an ordinary channel panicked", where, o.name)
			}
		}
	}
	check(realworld.New(realworld.Options{}), "real")
	r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) { check(w, "sim") })
	if r.Err != nil {
		t.Fatal(r.Err)
	}
}

// Verifies: [timer-chans-unbuffered]
// Fails if: in a simulation a fired timer's or ticker's C reports a Len
// or Cap other than 0 (Go 1.23's), or its value isn't received; or, the
// negative case, an ordinary buffered channel holding a value doesn't
// report Len 1.
func TestTimerChansUnbuffered(t *testing.T) {
	r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		tm := w.NewTimer(time.Millisecond)
		tk := w.NewTicker(time.Millisecond)
		w.Sleep(2 * time.Millisecond)
		for _, c := range []dst.Chan[time.Time]{tm.C, tk.C} {
			if c.Len() != 0 || c.Cap() != 0 {
				t.Errorf("fired timer channel: len %d cap %d, want 0 0", c.Len(), c.Cap())
			}
			if _, _, ok := c.TryRecv(); !ok {
				t.Error("the fired value wasn't there to receive")
			}
		}
		tk.Stop()
		c := dst.MakeChan[int](w, 1)
		c.Send(1)
		if c.Len() != 1 || c.Cap() != 1 {
			t.Errorf("ordinary channel: len %d cap %d, want 1 1", c.Len(), c.Cap())
		}
	})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
}

// Verifies: [ticker-reset-positive]
// Fails if: Ticker.Reset with a zero or negative period doesn't panic in
// either World (in a simulation it re-armed at the same instant
// forever); or, the negative case, a positive Reset panics.
func TestTickerResetPositive(t *testing.T) {
	check := func(w *dst.World, where string) {
		tk := w.NewTicker(time.Hour)
		defer tk.Stop()
		for _, d := range []time.Duration{0, -time.Second} {
			func() {
				defer func() {
					if recover() == nil {
						t.Errorf("%s: Reset(%v) didn't panic", where, d)
					}
				}()
				tk.Reset(d)
			}()
		}
		tk.Reset(time.Hour) // negative: fine
	}
	check(realworld.New(realworld.Options{}), "real")
	r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) { check(w, "sim") })
	if r.Err != nil {
		t.Fatal(r.Err)
	}
}

// valueCounter is a context that counts Value lookups through it.
type valueCounter struct {
	context.Context
	n *int
}

func (c valueCounter) Value(k any) any { *c.n++; return c.Context.Value(k) }

// Verifies: [real-done-is-ctx-done]
// Fails if: in the real World, with no simulation running, Done or
// OnDone looks a context's values up (a walk down its chain), or
// AfterDone looks up more than context.AfterFunc itself does; or,
// the negative case, inside a simulation Done no longer finds a simulated
// context below a wrapper (the lookup the gate skips is still made
// there).
func TestRealDoneIsCtxDone(t *testing.T) {
	// The real World's half needs a process where no simulation runs (no
	// other test's, nor a goroutine an aborted run left parked): a child
	// process running this test alone, in that mode.
	if os.Getenv("DST_REAL_DONE_CHILD") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestRealDoneIsCtxDone$", "-test.count=1")
		cmd.Env = append(os.Environ(), "DST_REAL_DONE_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("the real World's half failed: %v\n%s", err, out)
		}
	} else {
		realDoneLookups(t)
		return
	}
	n := 0
	r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		sctx, cancel := dst.WithCancel(w, context.Background())
		wrapped := valueCounter{sctx, &n}
		w.Go(func() { cancel() })
		dst.Done(wrapped).Recv() // waits through the World: found the simCtx
	})
	if r.Err != nil || n == 0 {
		t.Fatalf("simulated: err %v, %d lookups (want > 0)", r.Err, n)
	}
}

func realDoneLookups(t *testing.T) {
	if sched.Active() {
		t.Fatal("a simulation runs in the child process")
	}
	n := 0
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := valueCounter{base, &n}
	dst.Done(ctx)
	dst.OnDone(ctx, nil)
	if n != 0 {
		t.Fatalf("Done and OnDone: %d Value lookups in the real World, want 0", n)
	}
	context.AfterFunc(ctx, func() {})()
	std := n
	dst.AfterDone(ctx, func() {})()
	if n-std != std {
		t.Fatalf("AfterDone: %d Value lookups, context.AfterFunc's %d", n-std, std)
	}
}

// Verifies: [call-done-ctx-never-runs]
// Fails if: in a simulation without fault points, Call with a context
// already done runs its operation; or, the negative case, Call with a
// live context doesn't.
func TestCallDoneCtxNeverRuns(t *testing.T) {
	ran := 0
	var err1, err2 error
	r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		ctx, cancel := dst.WithCancel(w, context.Background())
		op := func(context.Context) (int, error) { ran++; return 1, nil }
		_, err2 = dst.Call(w, ctx, "svc.op", dst.Errors{}, op) // negative: runs
		cancel()
		_, err1 = dst.Call(w, ctx, "svc.op", dst.Errors{}, op)
	})
	if r.Err != nil || ran != 1 || !errors.Is(err1, context.Canceled) || err2 != nil {
		t.Fatalf("ran %d times (want 1), done ctx err %v, live err %v, run %v", ran, err1, err2, r.Err)
	}
}

// crossPool is package-level, as pools are: every simulation shares it.
var crossPool dst.Pool

type seedTagged struct{ seed uint64 }

// Verifies: [pools-dont-cross-seeds] from callbacks between steps
// Fails if: an object a timer callback of one simulation Puts is returned
// to a timer callback of another simulation running at once, or reaches
// the process-wide pool (a Get outside every simulation returns it); or,
// the negative case, callbacks of one simulation never get back what
// their own callbacks Put (their Get and Put don't reach a pool at all).
func TestPoolsDontCrossSeedsInCallbacks(t *testing.T) {
	run := func(seed uint64, reused, crossed *int) {
		s := simworld.New(simworld.Options{Seed: seed})
		s.Run(func(w *dst.World) {
			for i := range 2000 {
				s.S.At(time.Duration(i+1)*time.Microsecond, func() {
					if x := crossPool.Get(); x != nil {
						if x.(*seedTagged).seed != seed {
							*crossed++
						} else {
							*reused++
						}
					}
					crossPool.Put(&seedTagged{seed})
				})
			}
			w.Sleep(time.Second)
		})
	}
	for round := range 5 {
		var reused, crossed [2]int
		done := make(chan struct{})
		for i := range 2 {
			go func() {
				defer func() { done <- struct{}{} }()
				run(uint64(10*round+i+1), &reused[i], &crossed[i])
			}()
		}
		<-done
		<-done
		if crossed != [2]int{} {
			t.Fatalf("round %d: objects crossed between simulations: %v", round, crossed)
		}
		if reused[0] == 0 || reused[1] == 0 {
			t.Fatalf("round %d: callbacks never got their own objects back: %v", round, reused)
		}
	}
	for range 100 {
		if x := crossPool.Get(); x != nil {
			t.Fatalf("a callback's object reached the process-wide pool: %+v", x)
		}
	}
}
