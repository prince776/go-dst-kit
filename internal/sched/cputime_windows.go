//go:build windows

package sched

import (
	"syscall"
	"time"
)

// processCPU is the CPU time (user and kernel) this process has used.
func processCPU() (time.Duration, bool) {
	var creation, exit, kernel, user syscall.Filetime
	h, err := syscall.GetCurrentProcess()
	if err != nil || syscall.GetProcessTimes(h, &creation, &exit, &kernel, &user) != nil {
		return 0, false
	}
	// A Filetime here is a span in 100ns intervals (not a date: its
	// Nanoseconds method would subtract the 1601 epoch).
	span := func(f syscall.Filetime) int64 { return int64(f.HighDateTime)<<32 | int64(f.LowDateTime) }
	return time.Duration((span(kernel) + span(user)) * 100), true
}
