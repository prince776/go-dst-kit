//go:build race

package dst

import (
	"runtime"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// The caller's side of a device read or write with race detection on
// (trackrace.go), as syscall.Read and Write record theirs: a write of the
// bytes read, then ioSync's acquire when the read returned no error and
// is a stream's (ioSync); a read of the bytes written.

func raceReadDone(s *sched.Scheduler, p []byte, n int, err error, ioSync bool) {
	if n = min(max(n, 0), len(p)); n > 0 {
		runtime.RaceWriteRange(unsafe.Pointer(&p[0]), n)
	}
	if ioSync && err == nil {
		s.RaceIORead()
	}
}

func raceWriteDone(p []byte, n int) {
	if n = min(max(n, 0), len(p)); n > 0 {
		runtime.RaceReadRange(unsafe.Pointer(&p[0]), n)
	}
}
