//go:build race

package dst

import (
	"io"
	"runtime"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// The caller's side of a device read or write with race detection on
// (trackrace.go), as syscall.Read and Write record theirs: a write of the
// bytes read, then ioSync's acquire when the read was a stream's (ioSync)
// and an underlying read succeeded ([race-iosync-eof]); a read of the
// bytes written.
//
// syscall.Read and Pread acquire ioSync whenever the system call returns
// no error ($GOROOT/src/syscall/syscall_unix.go), a read of 0 bytes at
// the end of a file included: the os layer's io.EOF is not a system
// call's error (os.File.Read returns it for a successful read of 0
// bytes; ReadAt for a short read whose preads all succeeded). So the
// acquire is taken for err == nil, for io.EOF, and for any read that
// returned bytes (a pread before the failing one succeeded).
func raceReadDone(s *sched.Scheduler, p []byte, n int, err error, ioSync bool) {
	if n = min(max(n, 0), len(p)); n > 0 {
		runtime.RaceWriteRange(unsafe.Pointer(&p[0]), n)
	}
	if ioSync && (err == nil || err == io.EOF || n > 0) {
		s.RaceIORead()
	}
}

func raceWriteDone(p []byte, n int) {
	if n = min(max(n, 0), len(p)); n > 0 {
		runtime.RaceReadRange(unsafe.Pointer(&p[0]), n)
	}
}
