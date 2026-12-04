//go:build !darwin && !linux

package execution

// PhysicalMemory is 0 here: this platform's memory isn't read.
func PhysicalMemory() uint64 { return 0 }
