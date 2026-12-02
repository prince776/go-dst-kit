//go:build race

package sched

import "sync/atomic"

// activeNow is Active's read of active: atomic under the race detector,
// which would report the plain read (see active_norace.go).
func activeNow() bool { return atomic.LoadInt32(&active) != 0 }
