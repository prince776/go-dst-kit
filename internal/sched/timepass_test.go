package sched_test

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [same-instant-any-order]
// Fails if: over 200 seeds, three timers due together don't fire in each of
// the six orders; what the first of two events started always, or
// never, gets three steps in before the second fires; four goroutines woken together never
// lose an update (each runs until it waits before the next wakes), or
// always do (none ever does); three events of one line fire in another
// order than they were armed in, whatever else is due; or, the negative
// case, the same three on lines of their own never do.
func TestSameInstantAnyOrder(t *testing.T) {
	orders, lost, lines := map[string]int{}, map[bool]int{}, map[string]int{}
	between := map[bool]int{} // the first one's goroutine got 3 steps in before the second fired
	for seed := uint64(1); seed <= 200; seed++ {
		s := simworld.New(simworld.Options{Seed: seed})
		r := s.Run(func(w *dst.World) {
			got := ""
			// The callbacks themselves: goroutines they started would run in
			// any order whatever theirs.
			for _, n := range []string{"a", "b", "c"} {
				s.S.AtFor(sched.Inc{}, s.S.Now()+time.Millisecond, func() { got += n })
			}
			w.Sleep(2 * time.Millisecond)
			orders[got]++

			steps, fired, atSecond := 0, 0, 0
			var mu dst.Mutex
			c := dst.NewCond(&mu)
			w.Go(func() { // woken by the first
				mu.Lock()
				for fired == 0 {
					c.Wait()
				}
				mu.Unlock()
				for range 10 {
					w.Gosched()
					steps++
				}
			})
			for range 2 {
				s.S.AtFor(sched.Inc{}, s.S.Now()+time.Millisecond, func() {
					fired++
					atSecond = steps
					c.Broadcast()
				})
			}
			w.Sleep(2 * time.Millisecond)
			between[atSecond >= 3]++

			var x dst.Int64
			var wg dst.WaitGroup
			for range 4 {
				wg.Go(w, func() { w.Sleep(time.Millisecond); v := x.Load(); x.Store(v + 1) })
			}
			wg.Wait()
			lost[x.Load() < 4]++

			one, own := s.S.NewLine(), ""
			at, line := s.S.Now()+time.Millisecond, ""
			for i := range 3 {
				s.S.AtLine(one, sched.Inc{}, at, func() { line += fmt.Sprint(i) })
				s.S.AtLine(s.S.NewLine(), sched.Inc{}, at, func() { own += fmt.Sprint(i) })
				w.AfterFunc(time.Millisecond, func() {})
			}
			w.Sleep(2 * time.Millisecond)
			if line != "012" {
				t.Errorf("seed %d: a line's events fired in the order %s", seed, line)
			}
			lines[own]++
		})
		if r.Err != nil {
			t.Fatal(r.Err)
		}
	}
	if len(orders) != 6 {
		t.Errorf("orders of three timers due together: %v, want all six", orders)
	}
	if lost[true] < 20 || lost[false] < 20 {
		t.Errorf("updates lost in %d seeds of 200, kept in %d: want both", lost[true], lost[false])
	}
	if between[true] < 20 || between[false] < 20 {
		t.Errorf("what the first event started got 3 steps in before the second fired in %d seeds of 200, not in %d: want both", between[true], between[false])
	}
	if len(lines) != 6 {
		t.Errorf("events of three lines fired in the orders %v, want all six", lines)
	}
}

// stretch runs a goroutine that takes steps without waiting for up to
// limit of simulated time, and returns the times it saw.
func stretch(w *dst.World, steps int) (saw []time.Duration) {
	start := w.Now()
	for range steps {
		w.Gosched()
		if d := w.Since(start); len(saw) == 0 || saw[len(saw)-1] != d {
			saw = append(saw, d)
		}
	}
	return saw
}

// Verifies: [work-takes-time]
// Fails if: with WorkChance, no seed of 50 moves the clock during 500
// steps of a goroutine that never waits; one moves it more than WorkMax
// past the instant the goroutine woke at, moves it back, or past an event
// due meanwhile that hasn't fired (looked at after every step); a paused machine with a runnable goroutine
// uses the allowance up for another; or, the negative cases, the clock
// moves without WorkChance or after StopWork.
func TestWorkTakesTime(t *testing.T) {
	const most = 5 * time.Millisecond
	moved, reached := 0, 0
	for seed := uint64(1); seed <= 50; seed++ {
		var s *simworld.Sim
		var last, due time.Duration // due: a pending event's time, 0 if none
		s = simworld.New(simworld.Options{Seed: seed, WorkChance: 0.05, WorkMax: most, AfterStep: func() error {
			now := s.S.Now()
			if now < last || due != 0 && now > due {
				return fmt.Errorf("the clock went from %v to %v, with an event due at %v", last, now, due)
			}
			last = now
			return nil
		}})
		a := s.Machine("a")
		r := s.Run(func(w *dst.World) {
			a.World.Go(func() {
				for {
					a.World.Gosched()
					a.World.Sleep(time.Microsecond)
				}
			})
			w.Sleep(10 * time.Microsecond)
			s.S.Pause(a.M) // for good, its goroutine runnable or soon so
			w.Sleep(20 * time.Millisecond)

			from := s.S.Now()
			var fired time.Duration
			w.AfterFunc(most/2, func() {})
			due = from + most/2
			s.S.At(due, func() { fired, due = s.S.Now(), 0 })
			saw := stretch(w, 500)
			end := saw[len(saw)-1]
			if end > 0 {
				moved++
			}
			if end > most/2 {
				reached++
				if fired != from+most/2 {
					t.Errorf("seed %d: the clock went on to %v with a timer due at %v, which fired at %v", seed, end, most/2, fired-from)
				}
			}
			if end > most {
				t.Errorf("seed %d: a stretch took %v, want %v at most", seed, end, most)
			}
			w.Sleep(20 * time.Millisecond)
			s.S.StopWork()
			if saw := stretch(w, 500); len(saw) != 1 {
				t.Errorf("seed %d: after StopWork the clock moved: %v", seed, saw)
			}
		})
		if r.Err != nil {
			t.Fatal(r.Err)
		}
	}
	if moved < 40 || reached < 10 {
		t.Errorf("the clock moved in %d seeds of 50, past the timer's time in %d", moved, reached)
	}
	r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		if saw := stretch(w, 500); len(saw) != 1 {
			t.Errorf("without WorkChance the clock moved: %v", saw)
		}
	})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
}

// Verifies: [busy-loop-takes-time] [clock-poll-progresses]
// Fails if: a loop that waits for 5ms to pass by yielding (Gosched, Yield),
// by locking, by reading the clock alone or with an atomic, with a timer
// an hour away, with one every 100µs or with nothing else pending, never
// ends (the step limit or the watchdog ends it) or ends much later than
// asked; or a spin on an atomic, or on Yield, takes more than 100,000
// steps to wait an hour.
func TestPollingLoopsEnd(t *testing.T) {
	var mu dst.Mutex
	var stop dst.Bool
	for _, other := range []string{"an hour away", "every 100µs", "none"} {
		for name, body := range map[string]func(w *dst.World){
			"yielding":       func(w *dst.World) { w.Gosched() },
			"locking":        func(w *dst.World) { mu.Lock(); mu.Unlock() },
			"clock":          func(w *dst.World) {},
			"atomic":         func(w *dst.World) { stop.Load() },
			"Yield":          func(w *dst.World) { w.Yield() },
			"Yield, locking": func(w *dst.World) { mu.Lock(); mu.Unlock(); w.Yield() },
		} {
			if other == "none" && strings.HasPrefix(name, "Yield") {
				continue // a deadlock: dst's TestYieldWaitsForProgress
			}
			var took time.Duration
			var s *simworld.Sim
			s = simworld.New(simworld.Options{Seed: 1, MaxSteps: 200_000})
			r := s.Run(func(w *dst.World) {
				switch other {
				case "an hour away":
					w.AfterFunc(time.Hour, func() {})
				case "every 100µs":
					var tick func()
					tick = func() { s.S.At(s.S.Now()+100*time.Microsecond, tick) }
					tick()
				}
				start := w.Now()
				for w.Since(start) < 5*time.Millisecond {
					body(w)
				}
				took = w.Since(start)
			})
			if r.Err != nil || took > 6*time.Millisecond {
				t.Errorf("%s, other events %s: %v, took %v, want 5ms or a little more", name, other, r.Err, took)
			}
		}
	}
	for name, spin := range map[string]func(w *dst.World){"atomic": func(*dst.World) {}, "Yield": (*dst.World).Yield} {
		var stop dst.Bool
		r := simworld.Run(simworld.Options{Seed: 1, MaxSteps: 100_000}, func(w *dst.World) {
			w.AfterFunc(time.Hour, func() { stop.Store(true) })
			for !stop.Load() {
				spin(w)
			}
		})
		if r.Err != nil {
			t.Errorf("%s: waiting an hour: %v", name, r.Err)
		}
	}
}

// Verifies: [clock-poll-progresses] [busy-loop-takes-time]
// Fails if: a loop that isn't waiting loses time by looking like one that
// is: 100,000 reads of the clock take any, a million more than 100ms,
// 10,000 reads of an atomic more than a millisecond (also after a spin of
// a second), 5,000 steps any; or a read of the clock, under a raw lock
// others wait for, lets another goroutine run.
func TestWorkingLoopsLoseLittle(t *testing.T) {
	r := simworld.Run(simworld.Options{Seed: 1}, func(w *dst.World) {
		w.AfterFunc(time.Hour, func() {})
		var stop dst.Bool
		took := func(n int, body func()) time.Duration {
			w.Sleep(time.Millisecond)
			start := w.Now()
			for range n {
				body()
			}
			return w.Since(start)
		}
		if d := took(99_000, func() { w.Now() }); d != 0 {
			t.Errorf("99,000 clock reads took %v", d)
		}
		if d := took(1_000_000, func() { w.Now() }); d == 0 || d > 100*time.Millisecond {
			t.Errorf("a million clock reads took %v", d)
		}
		if d := took(10_000, func() { stop.Load() }); d > time.Millisecond {
			t.Errorf("10,000 atomic reads took %v", d)
		}
		w.AfterFunc(time.Second, func() { stop.Store(true) })
		for !stop.Load() {
		}
		if d := took(10_000, func() { stop.Load() }); d > time.Millisecond {
			t.Errorf("10,000 atomic reads after a spin took %v", d)
		}
		if d := took(5000, w.Gosched); d != 0 {
			t.Errorf("5,000 steps took %v", d)
		}
	})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	var raw sync.Mutex //dst:ok the raw lock under test
	r = simworld.Run(simworld.Options{Seed: 1, Watchdog: 2 * time.Second}, func(w *dst.World) {
		var wg dst.WaitGroup
		for range 2 {
			wg.Go(w, func() {
				w.Gosched()
				raw.Lock()
				for range 300_000 {
					w.Now()
				}
				raw.Unlock()
			})
		}
		wg.Wait()
	})
	if r.Err != nil {
		t.Errorf("clock reads under a raw lock: %v", r.Err)
	}
}

// Verifies: [polls-ignore-addresses]
// Fails if: a goroutine reading an atomic on its own stack, which the
// collector shrinks and moves while it reads, gives a seed different
// histories in 40 runs.
func TestPollsIgnoreAddresses(t *testing.T) {
	var deep func(n int) int
	deep = func(n int) int {
		var pad [512]byte
		if n == 0 {
			return int(pad[0])
		}
		return deep(n-1) + int(pad[n%512])
	}
	stop, stopped := make(chan struct{}), make(chan struct{}) //dst:ok outside the run
	go func() {                                               //dst:ok outside the run
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
				runtime.GC()
			}
		}
	}()
	defer func() { close(stop); <-stopped }()
	seen := map[uint64]int{}
	for range 40 {
		r := simworld.Run(simworld.Options{Seed: 1, WorkChance: 0.01, WorkMax: time.Millisecond}, func(w *dst.World) {
			w.AfterFunc(time.Hour, func() {})
			deep(500)
			var x dst.Int64 // on this stack
			for range 20_000 {
				x.Load()
			}
		})
		if r.Err != nil {
			t.Fatal(r.Err)
		}
		seen[r.Fingerprint]++
	}
	if len(seen) != 1 {
		t.Errorf("one seed gave %d histories: %v", len(seen), seen)
	}
}
