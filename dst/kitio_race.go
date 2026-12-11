//go:build race

package dst

import (
	"runtime"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// KitRead and KitWrite run a device's Read or Write (read, write) as kit
// code (Design B, the race POC): on the calling task's executor, with a
// buffer of the kit's own; the program's buffer is touched only on the
// caller's goroutine: copied in before a Write (an access the race
// detector sees, as the kernel's read of a write(2) buffer), copied out
// after a Read (recorded as the caller's write, as read(2)'s). Under the
// race spike's switch only; otherwise, and without -race, they call
// read(p) or write(p).
//
// A public helper because a device is written on the public API only;
// a device that doesn't call them runs on the caller's goroutine, as
// without the switch.
//
//go:norace
func KitRead(p []byte, read func([]byte) (int, error)) (n int, err error) {
	t := kitTask()
	if t == nil {
		return read(p)
	}
	kb := make([]byte, len(p))
	t.Sched().Kit(func() { n, err = read(kb) })
	if n > 0 {
		kitCopyOut(p[:n], kb[:n])
	}
	return n, err
}

// KitWrite: see KitRead.
//
//go:norace
func KitWrite(p []byte, write func([]byte) (int, error)) (n int, err error) {
	t := kitTask()
	if t == nil {
		return write(p)
	}
	kb := kitCopyIn(p)
	t.Sched().Kit(func() { n, err = write(kb) })
	return n, err
}

// kitTask is the calling task when KitRead/KitWrite should route (the
// switch on, a task's goroutine holding its baton), else nil.
//
//go:norace
func kitTask() *sched.Task {
	if !sched.RaceSim() {
		return nil
	}
	t := sched.CurrentTask()
	if t == nil || !t.Sched().HeldByCaller() {
		return nil
	}
	return t
}

// kitCopyIn is the caller's read of the program's buffer (instrumented:
// the hand-off's access).
//
//go:noinline
func kitCopyIn(p []byte) []byte {
	kb := make([]byte, len(p))
	copy(kb, p)
	return kb
}

// kitCopyOut copies the kit's bytes into the program's buffer: the kit's
// side unseen (its executor wrote kb, and nothing of the kit's is
// released to the caller), the caller's write recorded as one range.
//
//go:norace
func kitCopyOut(p, kb []byte) {
	for i := range p {
		p[i] = kb[i]
	}
	runtime.RaceWriteRange(unsafe.Pointer(&p[0]), len(p))
}
