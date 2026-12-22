package dst_test

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [cond-wakes-within-step]
// Fails if: a Broadcast from a scheduler callback (a timer between
// steps) or from a goroutine's deferred end (a drain hook) doesn't wake a
// waiter (it stays parked until the run ends); or a WaitAs goroutine's
// why isn't in Waiting; or WaitAsFor returns before d by the caller's
// clock (one running fast), or long after it.
func TestCondWakesWithinStep(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1})
	fast := sim.AddMachine("fast", simworld.MachineOptions{Clock: sched.Clock{Rate: 2}})
	other := sim.Machine("other")
	var got []string
	res := sim.Run(func(w *dst.World) {
		c := dst.NewCond(nopLock{})
		woken := 0
		wait := func(why string) {
			w.Go(func() {
				c.WaitAs(why)
				woken++
			})
		}

		// A timer callback, between steps.
		wait("waiting for the timer")
		w.Sleep(time.Millisecond)
		if ws := sim.Machine("main").M.Waiting(); !slices.ContainsFunc(ws, func(s string) bool { return strings.Contains(s, "waiting for the timer") }) {
			got = append(got, "Waiting doesn't show WaitAs's why: "+strings.Join(ws, ", "))
		}
		sim.S.At(sim.S.Now()+time.Millisecond, c.Broadcast)
		w.Sleep(10 * time.Millisecond)
		if woken != 1 {
			got = append(got, "a Broadcast from a timer callback didn't wake the waiter")
		}

		// A goroutine's deferred end: other's last goroutine returning.
		wait("waiting for the drain")
		other.M.OnDrain(c.Broadcast)
		other.World.Go(func() { other.World.Sleep(time.Millisecond) })
		w.Sleep(10 * time.Millisecond)
		if woken != 2 {
			got = append(got, "a Broadcast from a goroutine's deferred end didn't wake the waiter")
		}

		// WaitAsFor on a clock running twice as fast: 100ms of its clock
		// is 50ms of true time.
		start := sim.S.Now()
		done := false
		fast.World.Go(func() {
			t0 := fast.World.Now()
			c.WaitAsFor("a timed wait", 100*time.Millisecond)
			if d := fast.World.Since(t0); d < 100*time.Millisecond || d > 101*time.Millisecond {
				got = append(got, "WaitAsFor(100ms) returned after "+d.String()+" by the caller's clock")
			}
			if d := sim.S.Now() - start; d > 51*time.Millisecond {
				got = append(got, "WaitAsFor(100ms) on a clock twice as fast took "+d.String()+" of true time")
			}
			done = true
		})
		w.Sleep(time.Second)
		if !done {
			got = append(got, "WaitAsFor never returned")
		}
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if len(got) > 0 {
		t.Fatal(strings.Join(got, "\n"))
	}
}

type nopLock struct{}

func (nopLock) Lock()   {}
func (nopLock) Unlock() {}

// Verifies: [wait-for-returns]
// Fails if: in the real World, a WaitAsFor so short that its timer fires
// before the wait began hangs, with a Mutex or a read lock as L (the lone
// Broadcast it sent once did: within 100,000 waits of 0 to 20us).
func TestWaitAsForAlwaysReturns(t *testing.T) {
	var mu dst.Mutex
	var rw dst.RWMutex
	for name, l := range map[string]sync.Locker{"Mutex": &mu, "RLocker": rw.RLocker()} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := dst.NewCond(l)
			var n atomic.Int64
			done := make(chan struct{})
			go func() {
				defer close(done)
				for start := time.Now(); time.Since(start) < 2*time.Second; n.Add(1) {
					l.Lock()
					c.WaitAsFor("x", time.Duration(n.Load()%3)*10*time.Microsecond)
					l.Unlock()
				}
			}()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatalf("wait %d never returned", n.Load())
			}
		})
	}
}
