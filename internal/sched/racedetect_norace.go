//go:build !race

package sched

import "unsafe"

// Race detection's hooks, without -race: nothing, and the switch a
// constant false, so the race paths compile away (racedetect_race.go).

const raceSim = false

// RaceSim reports whether race detection under simulation is on in this
// process: never without -race.
func RaceSim() bool { return false }

func raceOff()                          {}
func raceOn()                           {}
func RaceOff()                          {}
func RaceOn()                           {}
func RaceAcquire(p unsafe.Pointer)      {}
func RaceRelease(p unsafe.Pointer)      {}
func RaceReleaseMerge(p unsafe.Pointer) {}
func RaceLoop() bool                    { return false }

type schedRace struct{}

// RaceNoteDevice and RaceDeviceTypes: nothing without -race.
func (s *Scheduler) RaceNoteDevice(v any)      {}
func (s *Scheduler) RaceDeviceTypes() []string { return nil }

type taskRace struct{}

func (t *Task) raceBlocked(f func() string)  {}
func (t *Task) raceBlockedFn() func() string { return nil }
func (t *Task) raceSetAcq(p unsafe.Pointer)  {}

// The device-call depth is race detection's (racedetect_race.go).
func (s *Scheduler) DevInside() bool { return false }
func (s *Scheduler) DevEnter() any   { return nil }
func (s *Scheduler) DevLeave(v any)  {}
func (s *Scheduler) ProgEnter() int  { return 0 }
func (s *Scheduler) ProgLeave(d int) {}

func (s *Scheduler) raceLoopWake()            {}
func (s *Scheduler) raceWatchGoing()          {}
func (s *Scheduler) raceWatchFirst()          {}
func (s *Scheduler) raceTaskWoke()            {}
func (s *Scheduler) raceTaskJoin(t *Task)     {}
func (s *Scheduler) raceRunJoined()           {}
func (s *Scheduler) devTimerFire(t *devTimer) { t.fn() } // never: DevAfter is race detection's

func (s *Scheduler) raceAfterStep() bool { return false }
func (s *Scheduler) RaceJoinAll()        {}
func (s *Scheduler) RaceIOWrite()        {}
func (s *Scheduler) RaceIORead()         {}

func raceSpawned(t *Task)        {}
func raceDepthReset()            {}
func raceFirst(p unsafe.Pointer) {}
func raceFirstAcq(t *Task)       {}
func raceGoing(p unsafe.Pointer) {}

type chanRace struct{}

type waiterRace struct{}

func (c *Chan[T]) TrySendTimer(v T, tok unsafe.Pointer) bool { return c.TrySend(v) }
func (c *Chan[T]) raceDrainBuf()                             {}
func (c *Chan[T]) RaceAddr() unsafe.Pointer                  { return nil }

func (c *Chan[T]) raceSendTo(r *Waiter[T])          {}
func (c *Chan[T]) raceSendBuf()                     {}
func (c *Chan[T]) raceRecvBuf()                     {}
func (c *Chan[T]) raceMoveIn(sw *Waiter[T])         {}
func (c *Chan[T]) raceRecvFrom(sw *Waiter[T])       {}
func (c *Chan[T]) raceRecvClosed()                  {}
func (c *Chan[T]) raceClose()                       {}
func (w *Waiter[T]) racePark()                      {}
func (c *Chan[T]) RaceWoke(w *Waiter[T], recv bool) {}

type machineRace struct{}

func raceRestarted(m *Machine) {}
func raceRebornSpawn(t *Task)  {}
func raceReborn(t *Task)       {}

func (s *Scheduler) raceRelease()                    {}
func (s *Scheduler) raceQueueOf(key any) []*Task     { return nil }
func (s *Scheduler) raceSetQueue(key any, q []*Task) {}

// RaceBuild is whether this is a -race build.
const RaceBuild = false

func racePlantRun()   {}
func racePlantStep()  {}
func racePlantWatch() {}
