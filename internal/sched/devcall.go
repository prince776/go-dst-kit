package sched

import (
	"time"
	"unsafe"
)

// Race detection's device boundary is a frame, not a goroutine
// (DESIGN-RACE §4.3): a device runs on the goroutine that calls it, as it
// does with race detection off, and the race filter reads whose code an
// access is from the first internal/devmark marker below it in its stack.
//
// What the scheduler adds is the running task's device-call depth:
// devmark.Call (with the scheduler as its Depth) counts it up and down,
// so that a goroutine the task starts inside a device call (World.Go,
// AfterFunc, AfterDone) is a device goroutine (dst wraps its body in
// devmark.Go). The program's code called back from inside a device call
// (devmark.Prog) runs at depth 0 again (ProgEnter, ProgLeave).
//
// The callers call devmark.Call themselves, never through a method here:
// a frame of this package below a device's code (inlined or not: stacks
// expand inlined calls) would make the stall sampler take the goroutine
// for one parked in the scheduler, and dst explain cut its stack there.
//
// Only race detection calls these (sched.RaceSim). The depth is the
// scheduler's state, so they are go:norace, as the rest of it is under
// race detection.
//
// Verified:
//   - [race-dev-depth] A device call (devmark.Call, the scheduler its
//     Depth) puts the running task inside a device call (DevInside) for
//     its duration and no longer, nested calls nest, and a panic out of
//     one ends it; the program's code it calls back (ProgEnter) is
//     outside any until ProgLeave, which puts the task back inside; the
//     depth is the task's own (another task that runs meanwhile is
//     outside), and with no task running a call counts nothing.

// DevInside reports whether the running task is inside a device call.
//
//go:norace
func (s *Scheduler) DevInside() bool { return s.cur != nil && s.cur.devDepth > 0 }

// DevEnter and DevLeave are internal/devmark's Depth: a device call by
// the running task (if any) starts and ends. DevEnter returns the task,
// for DevLeave: the call may end after the task has stopped being the
// running one (its goroutine exiting under a crash runs the defer).
//
//go:norace
func (s *Scheduler) DevEnter() any {
	t := s.cur
	if t == nil {
		return nil
	}
	t.devDepth++
	return t
}

//go:norace
func (s *Scheduler) DevLeave(v any) {
	if t, _ := v.(*Task); t != nil {
		t.devDepth--
	}
}

// ProgEnter and ProgLeave bracket the program's code called back from
// inside a device call (devmark.Prog): ProgEnter sets the running task's
// device-call depth to 0 and returns what it was, ProgLeave restores it.
// A goroutine the callback starts is the program's (a parallel walk's
// workers), and a device call the callback makes counts from 0 again.
//
//go:norace
func (s *Scheduler) ProgEnter() int {
	t := s.cur
	if t == nil {
		return 0
	}
	d := t.devDepth
	t.devDepth = 0
	return d
}

//go:norace
func (s *Scheduler) ProgLeave(d int) {
	if t := s.cur; t != nil {
		t.devDepth = d
	}
}

// DevAfter is AtFor for a device's own timer (sim.Env.After) under race
// detection (DESIGN-RACE §4.7, fireGo in racedetect_race.go): the
// calling goroutine, arming it, releases a token of this timer's own,
// which the callback acquires as it starts on a goroutine of its own.
// Go's timer edge ($GOROOT/src/runtime/time.go: racerelease in newTimer
// and Reset, raceacquirectx in unlockAndRun), and no other. Only race
// detection calls it (devenv's After, under sched.RaceSim, and AtGo);
// without it a device's timer is AtFor's, run on the loop.
//
//go:norace
func (s *Scheduler) DevAfter(i Inc, when time.Duration, fn func()) Timer {
	t := &devTimer{s: s, fn: fn}
	RaceRelease(unsafe.Pointer(t))
	return s.AtFire(i, when, t)
}

// devTimer is a timer DevAfter or AtGo armed; its address is the
// timer's token.
type devTimer struct {
	s  *Scheduler
	fn func()
}

// Fire runs on the loop, in its callback: the callback goes to a
// goroutine of its own.
//
//go:norace
func (t *devTimer) Fire() { t.s.devTimerFire(t) }
