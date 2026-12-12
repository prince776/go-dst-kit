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

func (s *Scheduler) AtomicWrote() {
	raceOff()
	s.atomicWroteSync()
	raceOn()
}

func (s *Scheduler) Ready(t *Task) {
	raceOff()
	s.readySync(t)
	raceOn()
}

func (s *Scheduler) WakeOne(key any) bool {
	raceOff()
	r := s.wakeOneSync(key)
	raceOn()
	return r
}

func (s *Scheduler) WakeAll(key any) {
	raceOff()
	s.wakeAllSync(key)
	raceOn()
}

func (s *Scheduler) At(when time.Duration, fn func()) Timer {
	raceOff()
	r := s.atSync(when, fn)
	raceOn()
	return r
}

func (s *Scheduler) AtFor(i Inc, when time.Duration, fn func()) Timer {
	raceOff()
	r := s.atForSync(i, when, fn)
	raceOn()
	return r
}

func (s *Scheduler) AtFire(i Inc, when time.Duration, f Firer) Timer {
	raceOff()
	r := s.atFireSync(i, when, f)
	raceOn()
	return r
}

func (s *Scheduler) Sleep(d time.Duration) {
	raceOff()
	s.sleepSync(d)
	raceOn()
}

func (s *Scheduler) Interrupt(t *Task) {
	raceOff()
	s.interruptSync(t)
	raceOn()
}

func (s *Scheduler) NoteNilWorld(fromCtx bool) {
	raceOff()
	s.noteNilWorldSync(fromCtx)
	raceOn()
}
