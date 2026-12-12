//go:build race

package sched

import "sync/atomic"

// activeNow is Active's read of active: atomic under the race detector,
// which would report the plain read (see active_norace.go).
func activeNow() bool {
	raceOff() // race detection: the kit's own atomic, hidden
	r := atomic.LoadInt32(&active) != 0
	raceOn()
	return r
}

// raceSlowdown scales the default Watchdog in a -race build
// ([watchdog-race-scaled]): the race detector makes the same work 5 to 20
// times slower (Go's documentation says 2-20x CPU; the kit's own sweeps
// measure 5-10x), so a step that takes 2s plainly can take 10s under it
// and fail as stuck. 5 keeps a step's plain budget about the same without
// letting a real loop run for more than a minute before it fails.
const raceSlowdown = 5
