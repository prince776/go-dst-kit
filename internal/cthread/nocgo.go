//go:build !cgo

package cthread

// Available reports whether Run can run fn on a C thread (cgo is on).
const Available = false

// Usleep is a no-op without cgo.
func Usleep(us int) {}

// Run runs f on the calling goroutine: without cgo there are no C threads.
func Run(f func()) { f() }
