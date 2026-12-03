//go:build !unix && !windows

package sched

import "time"

// processCPU has no reading here (js, wasip1, plan9): the watchdog times
// wall time alone, as it did before it read CPU ([watchdog-counts-cpu]).
func processCPU() (time.Duration, bool) { return 0, false }
