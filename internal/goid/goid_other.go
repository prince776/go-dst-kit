//go:build !(amd64 || arm64) || purego

package goid

func getg() uint64 { return ID() }

// Fast reports that Cheap is a few nanoseconds and takes no lock: false
// here, where Cheap is ID (runtime.Stack, under a process-wide lock).
const Fast = false
