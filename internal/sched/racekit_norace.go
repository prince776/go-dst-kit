//go:build !race

package sched

import "unsafe"

// Design B's executors, without -race: nothing (see racekit_race.go).

type taskRace struct{}
type waiterRace struct{}

// Kit runs fn.
func (s *Scheduler) Kit(fn func()) { fn() }

func raceOnX(t *Task) bool                { return false }
func raceIsX(t *Task, g uint64) bool      { return false }
func raceTaskEnd(t *Task)                 {}
func raceSiteHint(t *Task) uint64         { return 0 }
func raceStartTok(t *Task) unsafe.Pointer { return nil }
func raceLoopLeave()                      {}
func (s *Scheduler) raceLoopTook()        {}

func raceGoHide() {}
func raceGoShow() {}

func raceKitTask(t *Task) {}
