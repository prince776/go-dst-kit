//go:build !race

package sched

import "unsafe"

// Design BD's race domains without -race: nothing (see bd_race.go).

const raceKitDepth = 0

func raceKitNote(s *Scheduler)                         {}
func RaceKitPeers(g1, g2 uint64) bool                  { return false }
func (s *Scheduler) raceKitForget()                    {}
func raceKitEnter(s *Scheduler)                        {}
func (s *Scheduler) raceKitRequest(t *Task, r *kitReq) {}
func (s *Scheduler) raceKitTurn(r *kitReq)             {}
func (s *Scheduler) raceKitOut(r *kitReq)              {}
func raceKitResult(r *kitReq)                          {}
func (s *Scheduler) raceKitWoke(t *Task)               {}
func (s *Scheduler) raceKitJoin(t *Task)               {}
func raceKitFirst(t *Task)                             {}
func (s *Scheduler) raceDevSetup()                     {}
func (s *Scheduler) raceDevJoined()                    {}
func (s *Scheduler) RaceIOWrite()                      {}
func (s *Scheduler) RaceIORead()                       {}
func (s *Scheduler) raceNoteOwner(t *Task)             {}
func raceStartTok(t *Task) unsafe.Pointer              { return nil }
func raceLoopLeave()                                   {}
func (s *Scheduler) raceLoopTook()                     {}

type waiterRace struct{}

// Without -race a request's struct is reused (nothing outlives it), one
// per executor; a nested request (inside an upcall) gets its own.
//
//go:norace
func newKitReq(x *executor) *kitReq {
	if x.spare.fn == nil {
		return &x.spare
	}
	return &kitReq{}
}

//go:norace
func freeKitReq(x *executor, r *kitReq) {
	if r == &x.spare {
		*r = kitReq{}
	}
}
