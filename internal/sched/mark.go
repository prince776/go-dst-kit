package sched

import "sync/atomic"

// Mark is the last step at which something happened to an object (a lock
// was taken or released), with the run it happened in: another run's
// counts as never. It is written by a run's own goroutines, one at a time.
type Mark struct{ v atomic.Uint64 } // the run's serial, then the step's low 32 bits

// Set marks the current step of s.
func (m *Mark) Set(s *Scheduler) { m.v.Store(uint64(s.serial)<<32 | uint64(uint32(s.steps))) }

// Value identifies the moment last marked.
func (m *Mark) Value() uint64 { return m.v.Load() }

// After reports whether s's run marked m after step.
func (m *Mark) After(s *Scheduler, step uint64) bool {
	v := m.v.Load()
	return v>>32 == uint64(s.serial) && int32(uint32(v)-uint32(step)) > 0
}

// OneIn is true once in n, by the seed (a fork's, once the run took one):
// for an operation that may have either of two outcomes at one point of
// the schedule. It is no draw of the scheduler's own, so asking changes
// no other choice.
//
//go:norace
func (s *Scheduler) OneIn(n uint64) bool {
	s.asked++
	return mix64(s.curSeed^mix64(s.asked^0x6f6e65696e))%n == 0
}

// Hooking reports whether crash hooks are running ([hooks-dont-wait]).
func (s *Scheduler) Hooking() bool { return s.hooking }

// Waiting is how many live tasks are parked on key.
//
//go:norace
func (s *Scheduler) Waiting(key any) int {
	n := 0
	for _, t := range s.queueOf(key) {
		if t.state == parked && !t.killed && !t.Machine.dead {
			n++
		}
	}
	return n
}
