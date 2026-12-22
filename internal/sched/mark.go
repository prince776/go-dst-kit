package sched

import "sync/atomic"

// Mark is the last step at which something happened to an object (a lock
// was taken or released), with the run it happened in: another run's
// counts as never. It is written within the run's steps or by its
// callbacks, one at a time.
type Mark struct{ v atomic.Uint64 } // the run's serial, 31 bits of the step, 1 for a callback after it

// Set marks the current step of s, or, in a callback, the moment after it.
// A check between steps (AfterStep) marks nothing, so that adding one
// changes no run.
//
//go:norace
func (m *Mark) Set(s *Scheduler) {
	if s.checking {
		return
	}
	v := uint64(s.serial)<<32 | uint64(uint32(s.steps)<<1)
	if s.cur == nil {
		v |= 1
	}
	m.v.Store(v)
}

// Value identifies the moment last marked.
func (m *Mark) Value() uint64 { return m.v.Load() }

// After reports whether s's run marked m after step.
//
//go:norace
func (m *Mark) After(s *Scheduler, step uint64) bool {
	v := m.v.Load()
	return v>>32 == uint64(s.serial) && int32(uint32(v)&^1-uint32(step)<<1) > 0
}

// LookedSince reports whether the program asked what a machine's
// goroutines wait on (Machine.Waiting) since the step of the mark v.
//
//go:norace
func (s *Scheduler) LookedSince(v uint64) bool {
	return s.looked != 0 && int32(uint32(s.looked)<<1-uint32(v)&^1) > 0
}

//go:norace
func (s *Scheduler) look() {
	if !s.checking { // a check's asking changes no run
		s.looked = s.steps
	}
}

//go:norace
func (s *Scheduler) setChecking(on bool) { s.checking = on }

// OneIn is true once in n, by the seed (a fork's, once the run took one):
// for an operation that may have either of two outcomes at one point of
// the schedule. It is no draw of the scheduler's own, so asking changes
// no other choice; the answer is part of the fingerprint.
//
//go:norace
func (s *Scheduler) OneIn(n uint64) bool {
	s.asked++
	r := mix64(s.curSeed^mix64(s.asked^0x6f6e65696e))%n == 0
	v := uint64(0x6f6e65)
	if r {
		v++
	}
	s.Trace(v)
	return r
}

// Hooking reports whether crash hooks are running ([hooks-dont-wait]).
//
//go:norace
func (s *Scheduler) Hooking() bool { return s.hooking }

// Waiting is how many live tasks are parked on key, and the last of them.
//
//go:norace
func (s *Scheduler) Waiting(key any) (n int, last *Task) {
	for _, t := range s.queueOf(key) {
		if t.state == parked && !t.killed && !t.Machine.dead {
			n, last = n+1, t
		}
	}
	return n, last
}
