package sched_test

import (
	"errors"
	"github.com/prince776/go-dst-kit/internal/execution"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/cthread"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

const stallFor = 400 * time.Millisecond // above StallWarn's 100ms here, well under the watchdog

// stallCap bounds TestStallFindsItsOwnRun's stalls, which last until
// their run is warned: a run never warned of fails the test then. It is
// far above any sample's cost (the goroutine profile's walk grows with
// the process's leftover goroutines, about 100µs per goroutine under
// -race), and under the runs' watchdog.
const stallCap = 30 * time.Second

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
	// Real time on purpose (the watcher is a wall-clock one), with room
	// for a loaded machine: computing is busy after 600ms; the long spin
	// has 600ms more than that to be sampled in, the short one ends 300ms
	// short of it.
	opts := stallOpts(true)
	opts.BusyAfter = 600 * time.Millisecond
	for _, c := range []struct {
		d    time.Duration
		want int
	}{{1200 * time.Millisecond, 1}, {300 * time.Millisecond, 0}} {
		r := simworld.Run(opts, func(w *dst.World) {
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
// Fails if: with three simulations stalled at once, each in a different
// wait, one is warned of another's (the watcher finds a run's goroutines
// by its label); or the watchdog's failure doesn't say what the
// goroutine is blocked in.
//
// Each run stays stalled until it is warned (up to stallCap), so however
// slow a sample is (a busy process, many leftover goroutines), the step
// it was for is still holding the baton when it is done
// ([sample-is-the-step]): the test proves the watcher finds its own run,
// not a timing bound. A run warned of another's wait ends its stall with
// that wrong warning, which the check below names.
func TestStallFindsItsOwnRun(t *testing.T) {
	// Each wait ends once warned() (polled from a raw goroutine, or
	// between short sleeps: a sample is very unlikely to catch the poll,
	// and one that did would be followed by another, at BusyAfter).
	waits := map[string]func(warned func() bool){
		"time.Sleep": func(warned func() bool) {
			for !warned() {
				time.Sleep(20 * time.Millisecond)
			}
		},
		"chan receive": func(warned func() bool) {
			ch := make(chan int)
			go func() { untilWarned(warned); ch <- 1 }()
			<-ch
		},
		"lock or WaitGroup": func(warned func() bool) {
			var wg sync.WaitGroup
			wg.Add(1)
			go func() { untilWarned(warned); wg.Done() }()
			wg.Wait()
		},
	}
	var mu sync.Mutex
	got := map[string][]sched.Warning{}
	var all sync.WaitGroup
	for what, wait := range waits {
		all.Add(1)
		go func() {
			defer all.Done()
			o := stallOpts(false)
			o.Watchdog = 2 * stallCap
			s := simworld.New(o)
			deadline := time.Now().Add(stallCap)
			warned := func() bool { return len(s.S.Warnings()) > 0 || time.Now().After(deadline) }
			r := s.Run(func(w *dst.World) { w.Sleep(time.Millisecond); wait(warned) })
			mu.Lock()
			got[what] = r.Warnings
			mu.Unlock()
		}()
	}
	all.Wait()
	for what, ws := range got {
		if len(ws) != 1 || ws[0].What != what {
			t.Errorf("the run waiting in %s was warned of %+v", what, ws)
		}
	}
	o := stallOpts(false)
	o.Watchdog = 5 * time.Second
	ch := make(chan int)
	r := simworld.Run(o, func(w *dst.World) {
		w.Sleep(time.Millisecond)
		<-ch // the watchdog ends it
	})
	if r.Err == nil || !strings.Contains(r.Err.Error(), "blocked outside the World, in chan receive at") {
		t.Errorf("the watchdog: %v", r.Err)
	}
	// Let the goroutine the watchdog gave up on go: left blocked it stays
	// a simulation's for the life of the process (Active), which a later
	// test of what runs leave behind would see.
	close(ch)
	for deadline := time.Now().Add(5 * time.Second); sched.Active() && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	if sched.Active() {
		t.Error("the goroutine the watchdog gave up on is still a simulation's 5s after its wait ended")
	}
}

// untilWarned polls warned in real time until it holds.
func untilWarned(warned func() bool) {
	for !warned() {
		time.Sleep(10 * time.Millisecond)
	}
}

// Verifies: [in-c-is-escape]
// Fails if: a task in a C call for longer than StallWarn gets no "in C"
// warning (or a "busy" one), or doesn't fail the run under
// StrictEscapes with a StallError of that kind; or, the negative case
// (a short C call), it is warned of.
func TestInCIsEscape(t *testing.T) {
	if !cthread.Available {
		t.Skip("cgo is off")
	}
	for _, strict := range []bool{false, true} {
		r := simworld.Run(stallOpts(strict), func(w *dst.World) {
			cthread.Usleep(int(stallFor / time.Microsecond))
			w.Sleep(time.Millisecond)
		})
		var se *sched.StallError
		switch {
		case strict && (!errors.As(r.Err, &se) || se.Warning.Kind != "in C"):
			t.Fatalf("strict: got %v, want a StallError in C", r.Err)
		case !strict && (r.Err != nil || len(r.Warnings) != 1 || r.Warnings[0].Kind != "in C"):
			t.Fatalf("not strict: err %v, warnings %+v; want one in C", r.Err, r.Warnings)
		}
	}
	r := simworld.Run(stallOpts(true), func(w *dst.World) {
		cthread.Usleep(1000)
		w.Sleep(time.Millisecond)
	})
	if r.Err != nil || len(r.Warnings) != 0 {
		t.Fatalf("a short C call: err %v, warnings %+v", r.Err, r.Warnings)
	}
}

var rawLock, rawLockAlone sync.Mutex

// Verifies: [dead-lock-hinted]
// Fails if: a watchdog failure whose holder waits on a raw lock a killed
// process's goroutine holds doesn't say it is possibly a lock a dead
// process holds; or, the negative case (the lock held by a live raw
// goroutine, in a process where no goroutine was ever killed or left
// parked), it says so.
func TestDeadLockHinted(t *testing.T) {
	if execution.Isolate(t) { // Parked must be 0 for the negative case
		return
	}
	opts := simworld.Options{Seed: 1, Watchdog: 300 * time.Millisecond, StallWarn: -1}
	const hint = "possibly a lock a dead process holds"
	rawLockAlone.Lock()
	r := simworld.Run(opts, func(w *dst.World) {
		rawLockAlone.Lock() // held by the test's goroutine: no one died
		rawLockAlone.Unlock()
	})
	rawLockAlone.Unlock()
	if r.Err == nil || strings.Contains(r.Err.Error(), hint) {
		t.Fatalf("no dead process: got %v", r.Err)
	}
	s := simworld.New(opts)
	a := s.Machine("a")
	r = s.Run(func(w *dst.World) {
		a.World.Go(func() {
			rawLock.Lock()
			dst.MakeChan[int](a.World, 0).Recv() // holds it, parked
		})
		w.Sleep(time.Millisecond)
		s.S.Kill(a.M)
		rawLock.Lock() // a package-level lock the dead process holds
		rawLock.Unlock()
	})
	if r.Err == nil || !strings.Contains(r.Err.Error(), hint) {
		t.Fatalf("a lock a killed process holds: got %v, want the hint", r.Err)
	}
	rawLock.Unlock() // let the stuck main go on to its next World operation, where it halts
}
