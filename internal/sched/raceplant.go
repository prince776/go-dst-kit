package sched

// Planted kit races for the race POC's corpus (kind 3, truly concurrent
// kit code): DST_RACEPLANT names one. Off (the default) every hook returns
// at once. Not go:norace, so the race detector sees their accesses.
//
//   - watch: the stall watcher reads a field the loop writes after every
//     step, with nothing ordering them (a kit bug);
//     watch-atomic: the same through an atomic (its safe twin).
//   - global: every Run's loop bumps a package-level counter, unlocked,
//     as it starts and after each step, so two runs in parallel in one
//     process race (a kit bug);
//     global-locked: the same under a mutex (its safe twin).

import (
	"os"
	"sync"
	"sync/atomic"
)

var racePlant = os.Getenv("DST_RACEPLANT")

var (
	plantMu     sync.Mutex
	plantGlobal int
)

type plantState struct {
	steps  uint64
	stepsA atomic.Uint64
	seen   uint64 // the watcher's own
}

// plantLoopStep is the loop's side, after each step.
//
//go:noinline
func (s *Scheduler) plantLoopStep() {
	switch racePlant {
	case "watch":
		s.plant.steps = s.steps
	case "watch-atomic":
		s.plant.stepsA.Store(s.steps)
	case "global", "global-locked":
		plantRun()
	}
}

// plantWatch is the watcher's side, at each tick.
//
//go:noinline
func (s *Scheduler) plantWatch() {
	switch racePlant {
	case "watch":
		s.plant.seen += s.plant.steps
	case "watch-atomic":
		s.plant.seen += s.plant.stepsA.Load()
	}
}

// plantRun is each loop's side as it starts.
//
//go:noinline
func plantRun() {
	switch racePlant {
	case "global":
		plantGlobal++
	case "global-locked":
		plantMu.Lock()
		plantGlobal++
		plantMu.Unlock()
	}
}
