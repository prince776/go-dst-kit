package dst_test

import (
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/realworld"
)

// Verifies: [work-keeps-busy]
// Fails if: during 10ms of Work another goroutine doesn't run or a timer
// doesn't fire, a mutex the worker holds is free, or it takes other than
// 10ms; if a pause of its host, beginning before its end and ending after
// it, or two within it, doesn't lengthen it by exactly the pauses; if it
// ends though its host crashed meanwhile; or if none or a negative
// amount takes time; or a report doesn't say that the goroutine works.
func TestWorkKeepsBusy(t *testing.T) {
	const ms = time.Millisecond
	for _, c := range []struct {
		name   string
		pauses [][2]time.Duration
		crash  bool
		want   time.Duration // 0: it never ends
	}{
		{"alone", nil, false, 10 * ms},
		{"paused over its end", [][2]time.Duration{{8 * ms, 30 * ms}}, false, 32 * ms},
		{"paused twice", [][2]time.Duration{{2 * ms, 3 * ms}, {5 * ms, 9 * ms}}, false, 15 * ms},
		{"paused again in the time added", [][2]time.Duration{{2 * ms, 6 * ms}, {12 * ms, 20 * ms}}, false, 22 * ms},
		{"crashed", nil, true, 0},
	} {
		var took, fired, ran time.Duration
		var held bool
		var worker *sched.Task
		var waits string // how a report describes the worker
		s := simworld.New(simworld.Options{Seed: 1})
		a := s.Machine("a")
		r := s.Run(func(w *dst.World) {
			start := s.S.Now()
			var mu dst.Mutex
			a.World.Go(func() {
				mu.Lock()
				worker = sched.CurrentTask()
				dst.Work(a.World, "merge", 10*ms)
				took = s.S.Now() - start
				mu.Unlock()
				dst.Work(a.World, "none", 0)
				dst.Work(a.World, "less", -ms)
				if d := s.S.Now() - start; d != took {
					t.Errorf("%s: no work took %v", c.name, d-took)
				}
			})
			s.S.At(start+ms, func() { waits = worker.Blocked() })
			w.AfterFunc(ms, func() { fired = s.S.Now() - start })
			w.Go(func() {
				w.Sleep(ms)
				ran, held = s.S.Now()-start, !mu.TryLock()
			})
			for _, p := range c.pauses {
				s.S.At(start+p[0], a.Pause)
				s.S.At(start+p[1], a.Resume)
			}
			if c.crash {
				s.S.At(start+5*ms, a.Crash)
			}
			w.Sleep(time.Second)
		})
		if r.Err != nil {
			t.Fatalf("%s: %v", c.name, r.Err)
		}
		if !strings.HasPrefix(waits, "working (merge) until") {
			t.Errorf("%s: the worker is described as %q", c.name, waits)
		}
		if took != c.want || fired != ms || ran != ms || !held {
			t.Errorf("%s: took %v, want %v; a timer fired at %v and a goroutine ran at %v, want 1ms; the lock held: %v", c.name, took, c.want, fired, ran, held)
		}
	}
}

// Verifies: [work-real]
// Fails if: an hour of Work in the real World takes a second.
func TestWorkReal(t *testing.T) {
	start := time.Now()
	dst.Work(realworld.New(realworld.Options{}), "merge", time.Hour)
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v", d)
	}
}
