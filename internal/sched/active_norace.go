//go:build !race

package sched

// activeNow is Active's read of active: a plain one. Every dst
// primitive's real-World path makes it, so it is the whole of their cost
// over std; an atomic load (a load-acquire on arm64) cost a typed
// atomic's Load as much again. Go's memory model lets a racy read of a
// word return any value a write stored: a stale nonzero sends the caller
// to the slow path, which finds no task (correct, slower); a stale zero
// is only possible on a goroutine that is no simulation's (a task's own
// registration happened before it ran), whose operation is the plain
// one anyway.
func activeNow() bool { return active != 0 }

// raceSlowdown is 1 without -race (see active_race.go).
const raceSlowdown = 1
