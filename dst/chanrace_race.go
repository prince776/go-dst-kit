//go:build race

package dst

import (
	"runtime"
	"unsafe"
)

// chanValueSent and chanValueReceived are the channel-value boundary of
// Design D (the race POC): a simulated channel's send records a read of
// the value sent, on the sender's goroutine, and a receive a write of the
// value received, on the receiver's, as the runtime records them for a
// real channel (runtime/select.go: raceReadObjectPC for a send case,
// raceWriteObjectPC for a receive's). The kit's own copy of the value
// (its buffer, go:norace) isn't seen.
func chanValueSent[T any](v *T) {
	if n := unsafe.Sizeof(*v); n > 0 {
		runtime.RaceReadRange(unsafe.Pointer(v), int(n))
	}
}

func chanValueReceived[T any](v *T) {
	if n := unsafe.Sizeof(*v); n > 0 {
		runtime.RaceWriteRange(unsafe.Pointer(v), int(n))
	}
}
