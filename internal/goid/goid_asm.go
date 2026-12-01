//go:build (amd64 || arm64) && !purego

package goid

// getg returns the address of the calling goroutine's g (goid_*.s).
func getg() uint64

// Fast reports that Cheap is a few nanoseconds and takes no lock: the
// scheduler checks identity on every call where Fast, on every 256th
// elsewhere.
const Fast = true
