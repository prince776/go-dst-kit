//go:build race

package dst

// Design D's buffer hand-off under -race (devwrap.go): the caller's side
// of a device Read or Write is recorded on its own goroutine, as
// syscall.Read and Write record theirs ($GOROOT/src/syscall/
// syscall_unix.go): Write ReleaseMerges ioSync first and records a read
// of the bytes written after; Read records a write of the bytes read,
// then, with no error, Acquires ioSync. The copies themselves are loops
// the race detector doesn't see: the recorded ranges stand for them,
// placed at the caller.

import (
	"runtime"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
)

//go:norace
func devCopyIn(p []byte) []byte {
	kb := make([]byte, len(p))
	for i := range p {
		kb[i] = p[i]
	}
	return kb
}

//go:norace
func devCopyOut(s *sched.Scheduler, p, kb []byte, acquire bool) {
	for i := range p {
		p[i] = kb[i]
	}
	if len(p) > 0 {
		runtime.RaceWriteRange(unsafe.Pointer(&p[0]), len(p))
	}
	if acquire {
		s.RaceIORead()
	}
}

func devIOWrite(s *sched.Scheduler) { s.RaceIOWrite() }

func devReadDone(p []byte) {
	if len(p) > 0 {
		runtime.RaceReadRange(unsafe.Pointer(&p[0]), len(p))
	}
}
