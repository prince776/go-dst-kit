//go:build race

package dst

import (
	"runtime"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// The caller's side of a device Read or Write under -race (race POC AW,
// awwrap.go), as syscall.Read and Write record theirs: a write of the
// bytes read, then ioSync's acquire when the read returned no error
// (io: a stream's, not a datagram's); a read of the bytes written.

func awReadDone(s *sched.Scheduler, p []byte, n int, err error, io bool) {
	if n = min(max(n, 0), len(p)); n > 0 {
		runtime.RaceWriteRange(unsafe.Pointer(&p[0]), n)
	}
	if io && err == nil {
		s.RaceIORead()
	}
}

func awWriteDone(p []byte, n int) {
	if n = min(max(n, 0), len(p)); n > 0 {
		runtime.RaceReadRange(unsafe.Pointer(&p[0]), n)
	}
}
