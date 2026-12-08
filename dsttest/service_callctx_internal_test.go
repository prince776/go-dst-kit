package dsttest

// A caller can give up while a service host is still working: the
// service's side of a call runs on in a detached goroutine of the
// caller's process, and the caller's context ends the call with its
// error while the work carries on. These are its tests: the law itself
// (a deadline the latency can't beat ends the call; a waiting caller
// still gets its result), and the three ways the detached work is
// accounted for -- still working at the end of the run (killed with the
// run and counted, never leaking into its next seed), the service host
// crashed mid-op (no reply comes), and the caller gone while the effect
// lands later (the work exits on its own).

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/sched"
)

var (
	errRefused  = errors.New("refused")
	errLost     = errors.New("lost")
	callCtxErrs = dst.Errors{
		Before: func() error { return errRefused },
		After:  func() error { return errLost },
	}
)

// Verifies: [call-latency-honours-ctx], [call-crosses-to-services]
// Fails if: a caller whose 50ms context meets a call to a service whose
// latency runs longer waits the service out and gets its result (the gap
// this replaced: the latency slept in the caller's goroutine, so the
// caller could not give up); or the service's work doesn't carry on after
// the caller gave up, its effect never landing; or a caller whose
// deadline the latency can't beat gets anything but the call's result.
func TestServiceCallHonoursCallerDeadline(t *testing.T) {
	var gaveUp, effected time.Duration
	gaveUp, effected = -1, -1
	res := runSeed(1, Options{
		Faults:     fault.Enable(fault.Points),
		Points:     map[string]Point{"svc.put": {Slow: 1, Latency: 200 * time.Millisecond}},
		FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond,
	}, func(h *Harness) {
		h.Service("svc", func(w *dst.World) { w.Sleep(time.Hour) })
		h.Go(func(w *dst.World) {
			w.Sleep(time.Millisecond) // into the fault phase (the registry decides then)
			// The call that outlives its caller: a 50ms deadline against
			// a latency drawn in the hundreds of ms.
			start := w.Now()
			ctx, cancel := dst.WithTimeout(w, context.Background(), 50*time.Millisecond)
			defer cancel()
			v, err := dst.Call(w, ctx, "svc.put", callCtxErrs, func(opCtx context.Context) (int, error) {
				effected = w.Since(start)
				_ = opCtx
				return 42, nil
			})
			gaveUp = w.Since(start)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("the caller that gave up: v=%d err=%v, want context.DeadlineExceeded at its 50ms deadline", v, err)
			}
			// The waiting caller: the same service, a deadline the latency
			// (capped at 2s) can't beat.
			ctx2, cancel2 := dst.WithTimeout(w, context.Background(), 10*time.Second)
			defer cancel2()
			v2, err2 := dst.Call(w, ctx2, "svc.put", callCtxErrs, func(context.Context) (int, error) { return 42, nil })
			if err2 != nil || v2 != 42 {
				t.Errorf("the waiting caller: v=%d err=%v, want 42 nil", v2, err2)
			}
			// The first call's work lands after the caller gave up.
			for effected < 0 && w.Since(start) < 1500*time.Millisecond {
				w.Sleep(10 * time.Millisecond)
			}
			if effected < 0 {
				t.Errorf("the service's work never landed after the caller gave up")
			} else if effected < gaveUp {
				t.Errorf("the operation ran at %v, before the caller gave up at %v: the call never outlived its caller", effected, gaveUp)
			}
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
}

// Verifies: [call-crosses-to-services]
// Fails if: a service's work still running at the end of the run keeps
// the run from ending, silently outlives it, or leaks into the next run
// of the same seed (another history), instead of being killed with the
// run and counted (Parked) the way other leftover work is.
func TestServiceWorkKilledAtRunEnd(t *testing.T) {
	var serve *sched.Task // captured during the run: a run lets its task list go at its end
	g0, r0 := sched.Parked()
	res := runSeed(1, Options{
		FaultPhase: 500 * time.Millisecond, RecoveryPhase: 200 * time.Millisecond,
	}, func(hh *Harness) {
		hh.Service("svc", func(w *dst.World) { w.Sleep(time.Hour) })
		hh.Go(func(w *dst.World) {
			w.Sleep(time.Millisecond)
			ctx, cancel := dst.WithTimeout(w, context.Background(), 10*time.Millisecond)
			defer cancel()
			// The service's op never finishes: it is still working when
			// the run ends.
			_, err := dst.Call(w, ctx, "svc.put", callCtxErrs, func(opCtx context.Context) (int, error) {
				dst.FromContext(opCtx).Sleep(time.Hour) // the service working, on its own machine
				return 42, nil
			})
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("the caller that gave up: got %v, want context.DeadlineExceeded", err)
			}
			for _, tk := range hh.sim.S.Tasks() {
				if tk.Name == "serve svc.put" {
					serve = tk
				}
			}
			if serve == nil {
				t.Errorf("no task named \"serve svc.put\": the service's work never started")
			} else if serve.Done() {
				t.Errorf("the service's work finished although its op sleeps an hour")
			}
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err) // the run ended although the service's work was still running
	}
	if serve == nil {
		t.Fatal("the service's work never started; nothing to account for")
	}
	if serve.Done() || !serve.Killed() {
		t.Errorf("the work still running at the end: Done %v, Killed %v, want killed with the run", serve.Done(), serve.Killed())
	}
	g1, r1 := sched.Parked()
	if g1-g0 < 2 || r1 <= r0 {
		t.Errorf("the leftover work was not counted: Parked %d,%d before, %d,%d after (want at least the stay-up process and the service's work)", g0, r0, g1, r1)
	}
	// Nothing leaked into the next seed: the same seed runs the same run.
	again := runSeed(1, Options{
		FaultPhase: 500 * time.Millisecond, RecoveryPhase: 200 * time.Millisecond,
	}, func(hh *Harness) {
		hh.Service("svc", func(w *dst.World) { w.Sleep(time.Hour) })
		hh.Go(func(w *dst.World) {
			w.Sleep(time.Millisecond)
			ctx, cancel := dst.WithTimeout(w, context.Background(), 10*time.Millisecond)
			defer cancel()
			dst.Call(w, ctx, "svc.put", callCtxErrs, func(opCtx context.Context) (int, error) {
				dst.FromContext(opCtx).Sleep(time.Hour)
				return 42, nil
			})
		})
	}, nil)
	if again.Err != nil {
		t.Fatal(again.Err)
	}
	if again.Fingerprint != res.Fingerprint || again.Steps != res.Steps {
		t.Errorf("the same seed ran differently the second time (trace %016x vs %016x, %d vs %d steps): the first run's leftover work leaked into it", again.Fingerprint, res.Fingerprint, again.Steps, res.Steps)
	}
}

// Verifies: [steps-stop-there]
// Fails if: a call stopped partway by a Step that crashes the service
// host gets a reply (a result or an error) instead of none at all (its
// context's error), or the crash doesn't take the service host's process
// down. (TestStepsStopThere covers the whole outcome space; this pins the
// detached work's half of it: the goroutine kills its own run's service
// and exits without replying.)
func TestServiceCrashMidOpGetsNoReply(t *testing.T) {
	crashed := 0
	for seed := uint64(1); seed <= 4; seed++ {
		var host *Host
		res := runSeed(seed, Options{
			Faults:     fault.Enable(fault.Points),
			Points:     map[string]Point{"svc.op": {Stop: 1, StopCrash: 1}},
			FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond,
		}, func(h *Harness) {
			host = h.Service("svc", func(w *dst.World) { w.Sleep(time.Hour) })
			h.Go(func(w *dst.World) {
				w.Sleep(time.Millisecond)
				for range 3 {
					ctx, cancel := dst.WithTimeout(w, context.Background(), 100*time.Millisecond)
					_, err := dst.Call(w, ctx, "svc.op", callCtxErrs, func(opCtx context.Context) (int, error) {
						if err := dst.Step(dst.FromContext(opCtx), "half"); err != nil {
							return 0, err
						}
						return 42, nil
					})
					cancel()
					if host.Dead() {
						// The call that crashed the host: it stopped at a
						// Step, took the host with it, and no reply came.
						if !errors.Is(err, context.DeadlineExceeded) {
							t.Errorf("seed %d: the call that crashed the service got %v, want context.DeadlineExceeded (no reply comes)", seed, err)
							return
						}
						crashed++
						return
					}
					switch {
					case err == nil, errors.Is(err, errLost):
					default:
						t.Errorf("seed %d: unexpected call outcome: %v", seed, err)
						return
					}
				}
			})
		}, nil)
		if res.Err != nil {
			t.Fatal(res.Err)
		}
	}
	if crashed == 0 {
		t.Fatalf("no seed in 1..4 crashed the service mid-op: the test never exercised the path")
	}
}

// Verifies: [call-latency-honours-ctx]
// Fails if: a caller that gave up while the service works doesn't get
// the effect landing after it returned; or the service's work is left
// running after it finished (the reply held, a leak) instead of exiting
// on its own.
func TestServiceEffectLandsAfterCallerGivesUp(t *testing.T) {
	var gaveUp, effected time.Duration
	gaveUp, effected = -1, -1
	res := runSeed(1, Options{
		FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond,
	}, func(hh *Harness) {
		hh.Service("svc", func(w *dst.World) { w.Sleep(time.Hour) })
		hh.Go(func(w *dst.World) {
			w.Sleep(time.Millisecond)
			start := w.Now()
			ctx, cancel := dst.WithTimeout(w, context.Background(), 10*time.Millisecond)
			defer cancel()
			_, err := dst.Call(w, ctx, "svc.put", callCtxErrs, func(opCtx context.Context) (int, error) {
				dst.FromContext(opCtx).Sleep(100 * time.Millisecond) // the service working past the caller's deadline, on its own machine
				effected = w.Since(start)
				return 42, nil
			})
			gaveUp = w.Since(start)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("the caller that gave up: got %v, want context.DeadlineExceeded", err)
			}
			w.Sleep(time.Second) // the work lands
			if effected < 0 {
				t.Errorf("the effect never landed after the caller gave up")
			} else if effected <= gaveUp {
				t.Errorf("the effect landed at %v, not after the caller gave up at %v", effected, gaveUp)
			}
			// The service's work exits on its own: the reply to a caller
			// that gave up is dropped, not held.
			var serve *sched.Task
			for _, tk := range hh.sim.S.Tasks() {
				if tk.Name == "serve svc.put" {
					serve = tk
				}
			}
			switch {
			case serve == nil:
				t.Errorf("no task named \"serve svc.put\": the service's work never started")
			case !serve.Done():
				t.Errorf("the service's work is still running a second after the effect landed: Done %v, want it to exit on its own", serve.Done())
			}
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
}

// Verifies: [call-crosses-to-services]
// Fails if: a service host killed while a call's operation is running on
// it doesn't end the in-flight work -- the operation runs to completion
// anyway, its effect landing -- instead of dying with its host, the
// effect never landing and the caller's context ending the call. (The
// work belongs to the service host's process: a crash of the service host
// interrupts it, which option A's caller-side work never did.)
func TestServiceHostCrashMidOpEndsTheWork(t *testing.T) {
	var effected bool
	var callerErr error
	res := runSeed(1, Options{
		FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond,
	}, func(h *Harness) {
		var svc *Host
		svc = h.Service("svc", func(w *dst.World) { w.Sleep(time.Hour) })
		h.Go(func(w *dst.World) {
			w.Sleep(time.Millisecond)
			ctx, cancel := dst.WithTimeout(w, context.Background(), 500*time.Millisecond)
			defer cancel()
			started := dst.MakeChan[struct{}](w, 1)
			w.Go(func() {
				started.Recv() // wait for the op to be running
				w.Sleep(time.Millisecond)
				svc.Kill() // the service host dies mid-op
			})
			_, callerErr = dst.Call(w, ctx, "svc.put", callCtxErrs, func(opCtx context.Context) (int, error) {
				started.Send(struct{}{})
				dst.FromContext(opCtx).Sleep(200 * time.Millisecond) // the service working
				effected = true                                      // the effect: it never lands
				return 42, nil
			})
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if effected {
		t.Errorf("the effect landed although the service host was killed mid-op: the in-flight work wasn't ended with its host")
	}
	if !errors.Is(callerErr, context.DeadlineExceeded) {
		t.Errorf("the caller whose service died mid-op got %v, want context.DeadlineExceeded (no reply comes)", callerErr)
	}
}

// Verifies: [call-crosses-to-services]
// Fails if: a caller's host crashing while the service works ends the
// service's in-flight work -- its effect never landing -- instead of the
// work carrying on on the service host (the reply dropped, the effect
// landing), as a real service finishes a request whose client died.
func TestCallerHostCrashLeavesServiceWorking(t *testing.T) {
	var effected bool
	res := runSeed(1, Options{
		FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond,
	}, func(h *Harness) {
		h.Service("svc", func(w *dst.World) { w.Sleep(time.Hour) })
		var caller *Host
		caller = h.Host("caller", func(w *dst.World) {
			w.Sleep(time.Millisecond)
			ctx, cancel := dst.WithTimeout(w, context.Background(), 500*time.Millisecond)
			defer cancel()
			started := dst.MakeChan[struct{}](w, 1)
			w.Go(func() {
				started.Recv() // wait for the op to be running
				w.Sleep(time.Millisecond)
				caller.Kill() // the caller's host dies mid-op
			})
			dst.Call(w, ctx, "svc.put", callCtxErrs, func(opCtx context.Context) (int, error) {
				started.Send(struct{}{})
				dst.FromContext(opCtx).Sleep(200 * time.Millisecond) // the service working
				effected = true                                      // the effect lands though the caller died
				return 42, nil
			})
		})
	}, nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if !effected {
		t.Errorf("the effect never landed although only the caller's host crashed: the service's work wrongly died with the caller")
	}
}

// Verifies: [call-crosses-to-services]
// Fails if: dst.Do (whose context is never done) to a service host killed
// while the operation runs on it waits for good -- the call never returns
// -- instead of ending with dst.ErrInjected, the effect never landing; or,
// the negative case, a Do to a service host that lives returns other than
// the operation's nil, or its effect doesn't land.
func TestDoEndsWhenServiceHostDies(t *testing.T) {
	for _, kill := range []bool{true, false} {
		var effected, returned bool
		var doErr error
		res := runSeed(1, Options{
			FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond,
		}, func(h *Harness) {
			var svc *Host
			svc = h.Service("svc", func(w *dst.World) { w.Sleep(time.Hour) })
			h.Go(func(w *dst.World) {
				w.Sleep(time.Millisecond)
				started := dst.MakeChan[struct{}](w, 1)
				if kill {
					w.Go(func() {
						started.Recv() // the op is running
						w.Sleep(time.Millisecond)
						svc.Kill() // the service host dies mid-op
					})
				}
				doErr = dst.Do(w, "svc.put", func() error {
					started.TrySend(struct{}{})
					w.Sleep(200 * time.Millisecond) // the service working
					effected = true
					return nil
				})
				returned = true
			})
		}, nil)
		if res.Err != nil {
			t.Fatalf("kill %v: %v", kill, res.Err)
		}
		switch {
		case !returned:
			t.Errorf("kill %v: dst.Do never returned", kill)
		case kill && (!errors.Is(doErr, dst.ErrInjected) || effected):
			t.Errorf("a Do whose service host died mid-op: err %v, effect landed %v; want ErrInjected and no effect", doErr, effected)
		case !kill && (doErr != nil || !effected):
			t.Errorf("a Do to a live service host: err %v, effect landed %v; want nil and the effect", doErr, effected)
		}
	}
}
