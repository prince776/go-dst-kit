// Code for the race spike: each Scheduler entry point a task reaches hides
// its synchronisation from the race detector (raceOff/raceOn are nothing
// without -race, and inline away). The bodies are the *Sync methods.

package sched

import "time"

func (s *Scheduler) OnLoop() bool {
	raceOff()
	r := s.onLoopSync()
	raceOn()
	return r
}

func (s *Scheduler) Logf(format string, args ...any) {
	raceOff()
	s.logfSync(format, args...)
	raceOn()
}

func (s *Scheduler) Fail(err error) {
	raceOff()
	s.failSync(err)
	raceOn()
}

func (s *Scheduler) Err() error {
	raceOff()
	r := s.errSync()
	raceOn()
	return r
}

func (s *Scheduler) Current() *Task {
	raceOff()
	r := s.currentSync()
	raceOn()
	return r
}

func (s *Scheduler) Owns() bool {
	raceOff()
	r := s.ownsSync()
	raceOn()
	return r
}

func (s *Scheduler) Reads() bool {
	raceOff()
	r := s.readsSync()
	raceOn()
	return r
}

func (s *Scheduler) HeldByCaller() bool {
	raceOff()
	r := s.heldByCallerSync()
	raceOn()
	return r
}

func (s *Scheduler) Live() bool {
	raceOff()
	r := s.liveSync()
	raceOn()
	return r
}

func (s *Scheduler) Misuse(msg string) {
	raceOff()
	s.misuseSync(msg)
	raceOn()
}

func (s *Scheduler) Escape(msg string) {
	raceOff()
	s.escapeSync(msg)
	raceOn()
}

//go:norace
func (s *Scheduler) Park(why string) {
	if kitRoute { // Design B: on the task's executor
		s.Kit(func() { s.parkSync(why) })
		return
	}
	raceOff()
	s.parkSync(why)
	raceOn()
}

//go:norace
func (s *Scheduler) ParkLazy(why func() string) {
	if kitRoute { // Design B: on the task's executor
		s.Kit(func() { s.parkLazySync(why) })
		return
	}
	raceOff()
	s.parkLazySync(why)
	raceOn()
}

//go:norace
func (s *Scheduler) AtomicPoint(addr uintptr, write bool) {
	if kitRoute { // Design B: on the task's executor
		s.Kit(func() { s.atomicPointSync(addr, write) })
		return
	}
	raceOff()
	s.atomicPointSync(addr, write)
	raceOn()
}

//go:norace
func (s *Scheduler) AtomicWrote() {
	if kitRoute { // Design B: on the task's executor
		s.Kit(func() { s.atomicWroteSync() })
		return
	}
	raceOff()
	s.atomicWroteSync()
	raceOn()
}

//go:norace
func (s *Scheduler) YieldOn(kind string, id *ObjID) bool {
	if kitRoute { // Design B: on the task's executor
		var r bool
		s.Kit(func() { r = s.yieldOnSync(kind, id) })
		return r
	}
	raceOff()
	r := s.yieldOnSync(kind, id)
	raceOn()
	return r
}

//go:norace
func (s *Scheduler) Yield() bool {
	if kitRoute { // Design B: on the task's executor
		var r bool
		s.Kit(func() { r = s.yieldSync() })
		return r
	}
	raceOff()
	r := s.yieldSync()
	raceOn()
	return r
}

//go:norace
func (s *Scheduler) YieldToOthers() {
	if kitRoute { // Design B: on the task's executor
		s.Kit(func() { s.yieldToOthersSync() })
		return
	}
	raceOff()
	s.yieldToOthersSync()
	raceOn()
}

//go:norace
func (s *Scheduler) Ready(t *Task) {
	if kitRoute { // Design B: on the task's executor
		s.Kit(func() { s.readySync(t) })
		return
	}
	raceOff()
	s.readySync(t)
	raceOn()
}

//go:norace
func (s *Scheduler) ParkOn(key any, why string) {
	if kitRoute { // Design B: on the task's executor
		s.Kit(func() { s.parkOnSync(key, why) })
		return
	}
	raceOff()
	s.parkOnSync(key, why)
	raceOn()
}

//go:norace
func (s *Scheduler) ParkOnLock(key any, why string, heldBy func(key any, s *Scheduler) string) {
	if kitRoute { // Design B: on the task's executor
		s.Kit(func() { s.parkOnLockSync(key, why, heldBy) })
		return
	}
	raceOff()
	s.parkOnLockSync(key, why, heldBy)
	raceOn()
}

//go:norace
func (s *Scheduler) WakeOne(key any) bool {
	if kitRoute { // Design B: on the task's executor
		var r bool
		s.Kit(func() { r = s.wakeOneSync(key) })
		return r
	}
	raceOff()
	r := s.wakeOneSync(key)
	raceOn()
	return r
}

//go:norace
func (s *Scheduler) WakeAll(key any) {
	if kitRoute { // Design B: on the task's executor
		s.Kit(func() { s.wakeAllSync(key) })
		return
	}
	raceOff()
	s.wakeAllSync(key)
	raceOn()
}

//go:norace
func (s *Scheduler) At(when time.Duration, fn func()) Timer {
	if kitRoute { // Design B: on the task's executor
		var r Timer
		s.Kit(func() { r = s.atSync(when, fn) })
		return r
	}
	raceOff()
	r := s.atSync(when, fn)
	raceOn()
	return r
}

//go:norace
func (s *Scheduler) AtFor(i Inc, when time.Duration, fn func()) Timer {
	if kitRoute { // Design B: on the task's executor
		var r Timer
		s.Kit(func() { r = s.atForSync(i, when, fn) })
		return r
	}
	raceOff()
	r := s.atForSync(i, when, fn)
	raceOn()
	return r
}

//go:norace
func (s *Scheduler) AtFire(i Inc, when time.Duration, f Firer) Timer {
	if kitRoute { // Design B: on the task's executor
		var r Timer
		s.Kit(func() { r = s.atFireSync(i, when, f) })
		return r
	}
	raceOff()
	r := s.atFireSync(i, when, f)
	raceOn()
	return r
}

//go:norace
func (s *Scheduler) Sleep(d time.Duration) {
	if kitRoute { // Design B: on the task's executor
		s.Kit(func() { s.sleepSync(d) })
		return
	}
	raceOff()
	s.sleepSync(d)
	raceOn()
}

//go:norace
func (s *Scheduler) Interrupt(t *Task) {
	if kitRoute { // Design B: on the task's executor
		s.Kit(func() { s.interruptSync(t) })
		return
	}
	raceOff()
	s.interruptSync(t)
	raceOn()
}

func (s *Scheduler) NoteNilWorld(fromCtx bool) {
	raceOff()
	s.noteNilWorldSync(fromCtx)
	raceOn()
}
