//go:build !race

package sched

import "unsafe"

// Design D's race domain for the device side, without -race: nothing
// (see devside_race.go).

func raceDevEnter()                                    {}
func raceDevLeave()                                    {}
func (s *Scheduler) raceDevTurn()                      {}
func (s *Scheduler) raceDevYield()                     {}
func (s *Scheduler) raceDevRequest(t *Task, r *devReq) {}
func raceDevReqTurn(r *devReq)                         {}
func (s *Scheduler) raceDevWoke(t *Task)               {}
func (s *Scheduler) raceDevJoin(t *Task)               {}
func raceDevSpawned(s *Scheduler, t *Task)             {}
func raceDevFirst(t *Task)                             {}
func (s *Scheduler) raceDevSetup()                     {}
func (s *Scheduler) raceDevJoined()                    {}
func (s *Scheduler) raceDevJoinOnly()                  {}
func raceLoopTok(s *Scheduler) unsafe.Pointer          { return nil }
func (s *Scheduler) RaceIOWrite()                      {}
func (s *Scheduler) RaceIORead()                       {}
func (s *Scheduler) raceNoteOwner(t *Task)             {}

const raceDevPerTask = false

func raceDevOut(r *devReq)    {}
func raceDevResult(r *devReq) {}
