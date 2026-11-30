package sched_test

import (
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [one-registry]
// Fails if: Foreign reports a task's goroutine (the root, one started with
// w.Go) or the scheduler's loop (AfterStep, between steps) as foreign; or
// doesn't report a raw go statement's goroutine as foreign while the run
// goes on; or reports the test's goroutine as foreign with no simulation
// running.
func TestOneRegistry(t *testing.T) {
	if sched.Foreign() {
		t.Fatal("no simulation runs, yet the test's goroutine is foreign")
	}
	var task, child, loop, raw bool
	steps := 0
	r := simworld.Run(simworld.Options{Seed: 1, AfterStep: func() error {
		loop = loop || sched.Foreign()
		steps++
		return nil
	}}, func(w *dst.World) {
		task = sched.Foreign()
		done := dst.MakeChan[bool](w, 1)
		w.Go(func() { child = sched.Foreign(); done.Send(true) })
		done.Recv()
		got := make(chan bool)
		go func() { got <- sched.Foreign() }()
		raw = <-got // blocks the baton briefly; the watchdog is far
		w.Sleep(time.Millisecond)
	})
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if task || child || loop || !raw || steps == 0 {
		t.Fatalf("foreign: task %v, w.Go child %v, loop %v (want all false); raw go %v (want true)", task, child, loop, raw)
	}
}
