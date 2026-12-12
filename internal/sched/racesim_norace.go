//go:build !race

package sched

import (
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/devmark"
)

// The race spike's hooks, without -race: nothing (see racesim_race.go).

const raceSim = false
const raceNoSink = false
const raceChecks = false

func RaceSim() bool { return false }

func raceOff()                          {}
func raceOn()                           {}
func RaceOff()                          {}
func RaceOn()                           {}
func RaceAcquire(p unsafe.Pointer)      {}
func RaceRelease(p unsafe.Pointer)      {}
func RaceReleaseMerge(p unsafe.Pointer) {}
func raceLoopEnter()                    {}

type schedRace struct{}

func (s *Scheduler) raceLoopWake()        {}
func (s *Scheduler) raceWatchGoing()      {}
func (s *Scheduler) raceWatchFirst()      {}
func (s *Scheduler) raceTaskWoke()        {}
func (s *Scheduler) raceTaskJoin(t *Task) {}
func (s *Scheduler) raceRunJoined()       {}
func (s *Scheduler) raceStart()           {}
func (s *Scheduler) RaceJoinAll()         {}
func (s *Scheduler) RaceIOWrite()         {}
func (s *Scheduler) RaceIORead()          {}
func (s *Scheduler) raceDevTokAcquire()   {}

// DevTimer runs a device's timer callback as device code (racesim_race.go).
func (s *Scheduler) DevTimer(fn func()) { devmark.Call(s, fn) }

// DevArm and DevTimerArmed: AW3-T (racesim_race.go).
func (s *Scheduler) DevArm() *byte                      { return nil }
func (s *Scheduler) DevTimerArmed(tok *byte, fn func()) { s.DevTimer(fn) }
func (s *Scheduler) raceDevTokRelease()                 {}
func (s *Scheduler) raceDevHide(*Task)                  {}
func (s *Scheduler) raceTimerTokRelease()               {}
func (s *Scheduler) raceDevUnhide(*Task)                {}
func (s *Scheduler) raceProgEnter(*Task)                {}
func (s *Scheduler) raceProgLeave(*Task)                {}

// RaceOwner: no reports without -race.
func (s *Scheduler) RaceOwner(i int) (t *Task, loop, ok bool) { return nil, false, false }

func raceSpawned(t *Task)        {}
func raceFirst(p unsafe.Pointer) {}
func raceGoing(p unsafe.Pointer) {}

type chanRace struct{}

func (c *Chan[T]) raceSendTo(r *Waiter[T])          {}
func (c *Chan[T]) raceSendBuf()                     {}
func (c *Chan[T]) raceRecvBuf()                     {}
func (c *Chan[T]) raceMoveIn(sw *Waiter[T])         {}
func (c *Chan[T]) raceRecvFrom(sw *Waiter[T])       {}
func (c *Chan[T]) raceRecvClosed()                  {}
func (c *Chan[T]) raceClose()                       {}
func (w *Waiter[T]) racePark()                      {}
func (c *Chan[T]) RaceWoke(w *Waiter[T], recv bool) {}

// RaceErrors: no reports without -race.
func RaceErrors() int { return 0 }

type machineRace struct{}

func raceRestarted(m *Machine) {}
func raceRebornSpawn(t *Task)  {}
func raceReborn(t *Task)       {}

func (s *Scheduler) betweenSteps(what string, owner Inc, fn func()) { s.callback(what, owner, fn) }
func (s *Scheduler) raceSinkStop()                                  {}
func (s *Scheduler) racePoll()                                      {}

func (s *Scheduler) raceQueueOf(key any) []*Task     { return nil }
func (s *Scheduler) raceSetQueue(key any, q []*Task) {}
