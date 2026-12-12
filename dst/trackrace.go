package dst

import (
	"io"
	"io/fs"
	"path/filepath"

	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// Race detection's path through the tracking layer (DESIGN-RACE §4.4,
// §4.5). With race detection on, a simulated World's FS and Net are the
// tracking layer's wrappers (with or without tracking), and every handle
// they make is one of its variants. The device still runs on the calling
// goroutine, as without race detection; each wrapper method only
//
//   - runs the device's call inside devmark.Call, the marker frame the
//     race filter reads (an access with it below is device code), with
//     the run's scheduler as its depth;
//   - records the buffer hand-off and Go's ioSync edge on the caller, as
//     syscall.Read, Write, Pread and Pwrite record theirs
//     ($GOROOT/src/syscall/syscall_unix.go:182-250): a Write or WriteAt
//     ReleaseMerges ioSync first and records a read of p[:n] after; a
//     Read or ReadAt records a write of p[:n], then, with no error,
//     Acquires ioSync. A datagram (ReadFrom, WriteTo on a packet conn)
//     has no ioSync edge in Go (Recvfrom, Sendto), so none here; its
//     ranges are recorded as a stream's;
//   - copies nothing: the device sees the program's buffer as it does
//     without race detection, so a device that keeps or aliases it is
//     seen doing so.
//
// A device's ReadFrom and WriteTo (io.Copy's fast paths) get a shim
// around the program's reader or writer whose calls run as the program's
// code (devmark.Prog, the device-call depth reset): progReader and
// progWriter. The dst helpers that reach a capability through As run it
// as device code when they passed one of these wrappers on the way
// (asDev), and WalkDir's and Walk's callbacks run as the program's.
//
// The program can't tell race detection is on but by type: the wrapper
// types (shared with tracking), and the shim inside a device's ReadFrom
// and WriteTo.
//
// The helpers that find a capability through As and that the FS wrapper
// itself has (MkdirTemp, CreateTemp, LockFile, DirFS) find the wrapper
// first, and it takes its own race path; the others (Chmod, Link,
// Fdatasync, SetNoDelay, the UDP forms, ...) find it past the wrapper,
// and asDev says so. The layer's own bookkeeping adds no edge between
// two goroutines' calls (track.go's trackSync; the working directory's
// lock, cwdfs.go).
//
// Verified:
//   - [race-wrapper-path] With race detection on, every method of every
//     wrapper variant, with tracking on and off, reaches the inner
//     exactly once and inside a device call (devmark.Call); with it off,
//     never inside one.
//   - [race-wrapper-io] With race detection on, a buffer a program hands
//     a device through the World's FS or Net is seen read by a write and
//     written by a read, on the caller, as pwrite and pread record them,
//     even by a device that never touches it; a stream's write before a
//     successful read orders the two goroutines (ioSync) and a
//     datagram's doesn't; opening, closing and stat'ing order nothing;
//     the same over the built-in devices and a user's, with tracking on
//     and off.

// raceWrapper is a tracking-layer wrapper: its run's scheduler when it
// takes the race path, nil when it doesn't.
type raceWrapper interface {
	raceSched() *sched.Scheduler
}

func (t *trackFS) raceSched() *sched.Scheduler  { return t.th.race() }
func (t *trackNet) raceSched() *sched.Scheduler { return t.th.race() }

// asDev is As, and the scheduler of the first wrapper taking the race
// path passed on the way to the T found: nil when none was (the T is
// then the program's own, or a wrapper's that takes its own race path,
// and is called as it is), always nil with race detection off.
func asDev[T any](v any) (T, *sched.Scheduler, bool) {
	if !sched.RaceSim() {
		t, ok := As[T](v)
		return t, nil, ok
	}
	var s *sched.Scheduler
	for range 64 { // as As
		if t, ok := v.(T); ok {
			return t, s, true
		}
		if k, ok := v.(raceWrapper); ok && s == nil {
			s = k.raceSched()
		}
		switch u := v.(type) {
		case Unwrapper:
			v = u.Unwrap()
		case interface{ Unwrap() FS }:
			v = u.Unwrap()
		case interface{ Unwrap() File }:
			v = u.Unwrap()
		default:
			v = nil
		}
		if v == nil {
			break
		}
	}
	var zero T
	return zero, nil, false
}

// devFunc is f made to run as device code under s (an unlock or unmap
// function a device returned); f itself when s is nil. Never inlined, as
// progWalkDir and progWalk: its closure keeps its own name in a stack,
// never one under its caller's.
//
//go:noinline
func devFunc(s *sched.Scheduler, f func() error) func() error {
	if s == nil || f == nil {
		return f
	}
	return func() error { return devmark.Ret0(s, f) }
}

// progReader and progWriter are the program's reader and writer handed
// to a device's ReadFrom and WriteTo with race detection on: each call
// runs as the program's code.
type progReader struct {
	s *sched.Scheduler
	r io.Reader
}

func newProgReader(s *sched.Scheduler, r io.Reader) io.Reader { return &progReader{s: s, r: r} }

func (p *progReader) Read(b []byte) (n int, err error) {
	defer p.s.ProgLeave(p.s.ProgEnter())
	devmark.Prog(func() { n, err = p.r.Read(b) })
	return
}

type progWriter struct {
	s *sched.Scheduler
	w io.Writer
}

func newProgWriter(s *sched.Scheduler, w io.Writer) io.Writer { return &progWriter{s: s, w: w} }

func (p *progWriter) Write(b []byte) (n int, err error) {
	defer p.s.ProgLeave(p.s.ProgEnter())
	devmark.Prog(func() { n, err = p.w.Write(b) })
	return
}

// progWalkDir and progWalk are a walk's callback run as the program's
// code under s; fn itself when s is nil.
//
//go:noinline
func progWalkDir(s *sched.Scheduler, fn fs.WalkDirFunc) fs.WalkDirFunc {
	if s == nil {
		return fn
	}
	return func(p string, d fs.DirEntry, err error) (r error) {
		defer s.ProgLeave(s.ProgEnter())
		devmark.Prog(func() { r = fn(p, d, err) })
		return
	}
}

//go:noinline
func progWalk(s *sched.Scheduler, fn filepath.WalkFunc) filepath.WalkFunc {
	if s == nil {
		return fn
	}
	return func(p string, info fs.FileInfo, err error) (r error) {
		defer s.ProgLeave(s.ProgEnter())
		devmark.Prog(func() { r = fn(p, info, err) })
		return
	}
}
