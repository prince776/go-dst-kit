package sched_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

const stallFor = 400 * time.Millisecond // above StallWarn's 100ms here, well under the watchdog

func stallOpts(strict bool) simworld.Options {
	return simworld.Options{Seed: 1, StallWarn: 100 * time.Millisecond, BusyAfter: 300 * time.Millisecond, StrictEscapes: strict}
}

func spin(d time.Duration) int {
	n := 0
	for end := time.Now().Add(d); time.Now().Before(end); n++ {
	}
	return n
}

// Verifies: [stall-warns-blocked]
// Fails if: a task blocked outside the World for longer than StallWarn
// (in time.Sleep, a select on a real timer, a receive on a raw channel, a
// raw lock) gets no "blocked" warning naming what it waits on and the
// program's frame it waits in, or gets a busy one; the run fails without
// StrictEscapes or passes with it; or a short real sleep (under
// StallWarn) or plain World waiting gets a warning.
func TestStallWarnsBlocked(t *testing.T) {
	for _, c := range []struct {
		what  string
		block func()
	}{
		{"time.Sleep", func() { time.Sleep(stallFor) }},
		{"select", func() {
			tm := time.NewTimer(stallFor)
			never := make(chan int)
			select {
			case <-tm.C:
			case <-never:
			}
		}},
		{"chan receive", func() {
			ch := make(chan int)
			go func() { time.Sleep(stallFor); ch <- 1 }()
			<-ch
		}},
		{"lock or WaitGroup", func() {
			var mu sync.Mutex
			mu.Lock()
			go func() { time.Sleep(stallFor); mu.Unlock() }()
			mu.Lock()
		}},
	} {
		for _, strict := range []bool{false, true} {
			r := simworld.Run(stallOpts(strict), func(w *dst.World) {
				w.Sleep(time.Millisecond)
				c.block()
				w.Sleep(time.Millisecond)
			})
			var st *sched.StallError
			switch {
			case strict && !errors.As(r.Err, &st):
				t.Errorf("%s, strict: %v, want a StallError", c.what, r.Err)
			case !strict && r.Err != nil:
				t.Errorf("%s: the run failed: %v", c.what, r.Err)
			}
			ws := r.Warnings
			if strict && st != nil {
				ws = []sched.Warning{st.Warning}
			}
			if len(ws) != 1 || ws[0].Kind != "blocked" || ws[0].What != c.what || !strings.Contains(ws[0].Site, "TestStallWarnsBlocked") {
				t.Errorf("%s (strict %v): warnings %+v; want one blocked in %s at TestStallWarnsBlocked", c.what, strict, ws, c.what)
			}
		}
	}
	r := simworld.Run(stallOpts(true), func(w *dst.World) {
		for range 5 {
			time.Sleep(10 * time.Millisecond) // short real sleeps: dstlint's
			w.Sleep(time.Second)
		}
	})
	if r.Err != nil || len(r.Warnings) > 0 {
		t.Errorf("short real sleeps and World sleeps: %v, %+v; want no warning", r.Err, r.Warnings)
	}
}

// Verifies: [busy-is-not-escape]
// Fails if: a task computing for longer than BusyAfter is called blocked,
// gets no "busy" warning naming its frame, or fails the run under
// StrictEscapes; or a task computing for less than BusyAfter gets one.
func TestBusyIsNotEscape(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want int
	}{{stallFor + 200*time.Millisecond, 1}, {200 * time.Millisecond, 0}} {
		r := simworld.Run(stallOpts(true), func(w *dst.World) {
			w.Sleep(time.Millisecond)
			spin(c.d)
			w.Sleep(time.Millisecond)
		})
		if r.Err != nil {
			t.Errorf("busy %v under StrictEscapes: %v", c.d, r.Err)
		}
		busy := 0
		for _, w := range r.Warnings {
			if w.Kind != "busy" || !strings.Contains(w.Site, "spin") {
				t.Errorf("busy %v: warning %+v", c.d, w)
			}
			busy++
		}
		if busy != c.want {
			t.Errorf("busy %v: %d busy warnings, want %d", c.d, busy, c.want)
		}
	}
}

// Verifies: [stall-warns-blocked]
// Fails if: with two simulations running at once, the stall of one is
// put on the other (the watcher finds a run's goroutines by its label),
// or the watchdog's failure doesn't say what the goroutine is blocked in.
func TestStallFindsItsOwnRun(t *testing.T) {
	var wg sync.WaitGroup
	var a, b simworld.Result
	wg.Add(2)
	go func() {
		defer wg.Done()
		a = simworld.Run(stallOpts(false), func(w *dst.World) { w.Sleep(time.Millisecond); time.Sleep(stallFor) })
	}()
	go func() {
		defer wg.Done()
		o := stallOpts(false)
		o.Watchdog = 600 * time.Millisecond
		b = simworld.Run(o, func(w *dst.World) {
			for end := time.Now().Add(stallFor); time.Now().Before(end); {
				w.Sleep(time.Millisecond) // busy with World operations: no stall
			}
			ch := make(chan int)
			<-ch // the watchdog ends it
		})
	}()
	wg.Wait()
	if len(a.Warnings) != 1 || a.Warnings[0].What != "time.Sleep" {
		t.Errorf("the sleeping run: %+v", a.Warnings)
	}
	if len(b.Warnings) != 1 || b.Warnings[0].What != "chan receive" {
		t.Errorf("the other run: %+v; want only its own chan receive", b.Warnings)
	}
	if b.Err == nil || !strings.Contains(b.Err.Error(), "blocked outside the World, in chan receive at") {
		t.Errorf("the watchdog: %v", b.Err)
	}
}
