//go:build race

package dst

import (
	"runtime"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// DeviceReads tells the race detector that the calling goroutine reads
// p: a device calls it, on the caller's goroutine, as it takes the
// program's buffer (a Write's), as syscall.Write does for the kernel
// ($GOROOT/src/syscall/syscall_unix.go: race.ReadRange). DeviceWrote is
// the same for a buffer the device filled (a Read's: race.WriteRange).
// Under the race spike's switch only (DST_RACESIM=1 in a -race build);
// otherwise, and without -race, they do nothing. The filter places such
// an access at the program's call (the first frame past the device's
// and the kit's), so a race on a handed-off buffer is the program's.
//
// The race POC (Design A's boundary fix): a public helper, because a
// device is written on the public API only.
//
//go:noinline
func DeviceReads(p []byte) {
	if len(p) > 0 && sched.RaceSim() {
		runtime.RaceReadRange(unsafe.Pointer(&p[0]), len(p))
	}
}

// DeviceWrote: see DeviceReads.
//
//go:noinline
func DeviceWrote(p []byte) {
	if len(p) > 0 && sched.RaceSim() {
		runtime.RaceWriteRange(unsafe.Pointer(&p[0]), len(p))
	}
}
