package dst

//go:generate go run awgen.go

// Race POC "AW": the device boundary at the World layer, with no
// goroutine of its own.
//
// A simulated World hands the program its devices wrapped: the FS under
// the process's working directory, the files it opens, the Net, and the
// listeners, conns and packet conns it makes. Every device, built-in or
// user-written, is reached through these, so each gets exactly the same.
// The device still runs on the calling goroutine, as without the
// wrapper; the wrapper only
//
//   - runs the call inside devmark.Call, a marker frame the
//     race filter reads: an access with it below is device code;
//   - records the buffer hand-off and Go's ioSync edge on the caller,
//     as syscall.Read and Write do ($GOROOT/src/syscall/
//     syscall_unix.go:182-250): a Write ReleaseMerges ioSync first and
//     records a read of p[:n] after; a Read records a write of p[:n],
//     then, with no error, Acquires ioSync. A datagram (Recvfrom,
//     Sendto) has no ioSync edge in Go, so none here.
//
// The program can't tell it's there, but by its type:
//
//   - a wrapper has exactly the inner's optional methods on the list std
//     and the kit assert on (awgen.go: io.ReaderFrom, io.WriterTo,
//     io.StringWriter, CloseWrite, CloseRead): one generated type per
//     combination;
//   - it calls nothing on the device the program didn't call: no Name,
//     no RemoteAddr; only type assertions to pick the variant;
//   - a device's ReadFrom/WriteTo gets a shim around the program's reader
//     or writer, whose calls run as the program's (devmark.Prog);
//   - the dst helpers that find a capability through As (Chmod, LockFile,
//     Fdatasync, SetNoDelay, WalkDir, ...) find it past the wrapper and
//     run it as device code (asDev); WalkDir's and Walk's callbacks run
//     as the program's (devmark.Prog);
//   - Unwrap gives the device: As finds its own type.
//
// The wrapper is there only under -race with the switch on (DST_RACESIM=1),
// or with DST_AW_ALWAYS=1 (the POC's measurement of "always").

import (
	"context"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// awOn: see above.
var awOn = sched.RaceSim() || os.Getenv("DST_AW_ALWAYS") == "1"

// awWrapper is a race wrapper: its inner value and its run's scheduler.
type awWrapper interface {
	awUnwrap() (any, *sched.Scheduler)
}

// wrapAWFS and wrapAWNet are a simulated World's FS and Net, wrapped
// (the FS under its working directory: cwdFS stays the program's view,
// with its own method set).
func wrapAWFS(s *sched.Scheduler, f FS) FS {
	if !awOn || s == nil || f == nil {
		return f
	}
	if c, ok := f.(*cwdFS); ok {
		if _, done := c.inner.(*awFS); !done {
			c.inner = &awFS{s: s, in: c.inner}
		}
		return c
	}
	if _, done := f.(*awFS); done {
		return f
	}
	return &awFS{s: s, in: f}
}

func wrapAWNet(s *sched.Scheduler, n Net) Net {
	if !awOn || s == nil || n == nil {
		return n
	}
	if _, done := n.(*awNet); done {
		return n
	}
	return &awNet{s: s, in: n}
}

// asDev is As, and the scheduler of the first race wrapper passed on the
// way to the T found (nil if none was: then the T is the program's own,
// or the wrapper's, and is called as it is).
func asDev[T any](v any) (T, *sched.Scheduler, bool) {
	var s *sched.Scheduler
	for range 64 {
		if t, ok := v.(T); ok {
			return t, s, true
		}
		if k, ok := v.(awWrapper); ok && s == nil {
			_, s = k.awUnwrap()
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

// devCall runs fn as device code when s is a run's (asDev passed a
// wrapper), else just runs it.
func devCall(s *sched.Scheduler, fn func()) {
	if s == nil || !sched.RaceSim() {
		fn()
		return
	}
	devmark.Call(s, fn)
}

// devErr is devCall for a call returning an error.
func devErr(s *sched.Scheduler, fn func() error) (err error) {
	if s == nil || !sched.RaceSim() {
		return fn()
	}
	devmark.Call(s, func() { err = fn() })
	return
}

// devFunc is f made to run as device code when s is set (an unlock or
// unmap function a device returned).
func devFunc(s *sched.Scheduler, f func() error) func() error {
	if s == nil || f == nil || !sched.RaceSim() {
		return f
	}
	return func() error { return devErr(s, f) }
}

// progWalkDir and progWalk run a walk's callback as the program's code.
func progWalkDir(s *sched.Scheduler, fn fs.WalkDirFunc) fs.WalkDirFunc {
	if s == nil || !sched.RaceSim() {
		return fn
	}
	return func(p string, d fs.DirEntry, err error) (r error) {
		defer s.ProgLeave(s.ProgEnter())
		devmark.Prog(func() { r = fn(p, d, err) })
		return
	}
}

// ---- the FS ----

type awFS struct {
	s  *sched.Scheduler
	in FS
}

func (k *awFS) Unwrap() any                       { return k.in }
func (k *awFS) awUnwrap() (any, *sched.Scheduler) { return k.in, k.s }

func (k *awFS) file(f File, err error) (File, error) {
	if f == nil {
		return f, err
	}
	return newAWFile(k.s, f), err
}

func (k *awFS) OpenFile(name string, flag int, perm fs.FileMode) (f File, err error) {
	if !sched.RaceSim() {
		f, err = k.in.OpenFile(name, flag, perm)
	} else {
		devmark.Call(k.s, func() { f, err = k.in.OpenFile(name, flag, perm) })
	}
	return k.file(f, err)
}

func (k *awFS) Mkdir(name string, perm fs.FileMode) error {
	return devErr(k.s, func() error { return k.in.Mkdir(name, perm) })
}

func (k *awFS) MkdirAll(name string, perm fs.FileMode) error {
	return devErr(k.s, func() error { return k.in.MkdirAll(name, perm) })
}

func (k *awFS) Remove(name string) error {
	return devErr(k.s, func() error { return k.in.Remove(name) })
}

func (k *awFS) RemoveAll(name string) error {
	return devErr(k.s, func() error { return k.in.RemoveAll(name) })
}

func (k *awFS) Rename(a, b string) error {
	return devErr(k.s, func() error { return k.in.Rename(a, b) })
}

func (k *awFS) Stat(name string) (fi fs.FileInfo, err error) {
	if !sched.RaceSim() {
		return k.in.Stat(name)
	}
	devmark.Call(k.s, func() { fi, err = k.in.Stat(name) })
	return
}

func (k *awFS) ReadDir(name string) (es []fs.DirEntry, err error) {
	if !sched.RaceSim() {
		return k.in.ReadDir(name)
	}
	devmark.Call(k.s, func() { es, err = k.in.ReadDir(name) })
	return
}

// ---- files ----

type awFile struct {
	s  *sched.Scheduler
	in File
}

func (k *awFile) Unwrap() any                       { return k.in }
func (k *awFile) awUnwrap() (any, *sched.Scheduler) { return k.in, k.s }

func (k *awFile) Read(p []byte) (n int, err error) {
	if !sched.RaceSim() {
		return k.in.Read(p)
	}
	devmark.Call(k.s, func() { n, err = k.in.Read(p) })
	awReadDone(k.s, p, n, err, true)
	return
}

func (k *awFile) ReadAt(p []byte, off int64) (n int, err error) {
	if !sched.RaceSim() {
		return k.in.ReadAt(p, off)
	}
	devmark.Call(k.s, func() { n, err = k.in.ReadAt(p, off) })
	awReadDone(k.s, p, n, err, true)
	return
}

func (k *awFile) Write(p []byte) (n int, err error) {
	if !sched.RaceSim() {
		return k.in.Write(p)
	}
	k.s.RaceIOWrite()
	devmark.Call(k.s, func() { n, err = k.in.Write(p) })
	awWriteDone(p, n)
	return
}

func (k *awFile) WriteAt(p []byte, off int64) (n int, err error) {
	if !sched.RaceSim() {
		return k.in.WriteAt(p, off)
	}
	k.s.RaceIOWrite()
	devmark.Call(k.s, func() { n, err = k.in.WriteAt(p, off) })
	awWriteDone(p, n)
	return
}

func (k *awFile) Seek(off int64, whence int) (n int64, err error) {
	if !sched.RaceSim() {
		return k.in.Seek(off, whence)
	}
	devmark.Call(k.s, func() { n, err = k.in.Seek(off, whence) })
	return
}

func (k *awFile) Close() error { return devErr(k.s, k.in.Close) }

func (k *awFile) Name() (n string) {
	if !sched.RaceSim() {
		return k.in.Name()
	}
	devmark.Call(k.s, func() { n = k.in.Name() })
	return
}

func (k *awFile) Stat() (fi fs.FileInfo, err error) {
	if !sched.RaceSim() {
		return k.in.Stat()
	}
	devmark.Call(k.s, func() { fi, err = k.in.Stat() })
	return
}

func (k *awFile) Sync() error { return devErr(k.s, k.in.Sync) }

func (k *awFile) Truncate(size int64) error {
	return devErr(k.s, func() error { return k.in.Truncate(size) })
}

func (k *awFile) ReadDir(n int) (es []fs.DirEntry, err error) {
	if !sched.RaceSim() {
		return k.in.ReadDir(n)
	}
	devmark.Call(k.s, func() { es, err = k.in.ReadDir(n) })
	return
}

// The optional methods (awvar.go has them only where the inner does).
// ReadFrom writes the file (ioSync's release); WriteTo reads it (the
// acquire, with no error). The device's method calls the program's
// reader or writer from inside the device call; under the switch it gets
// a shim whose Read or Write runs as the program's code (devmark.Prog,
// the depth reset: race POC AW3, REVIEW-AW2 F4), as a WalkDir callback
// does. The shim is the one difference the device can see: its own type
// assertions on the reader or writer (*os.File's for *io.LimitedReader,
// copy_file_range and splice) find the shim, under the switch only.

func (k *awFile) readFrom(r io.Reader) (n int64, err error) {
	if !sched.RaceSim() {
		return k.in.(io.ReaderFrom).ReadFrom(r)
	}
	k.s.RaceIOWrite()
	r = &awProgReader{s: k.s, r: r}
	devmark.Call(k.s, func() { n, err = k.in.(io.ReaderFrom).ReadFrom(r) })
	return
}

func (k *awFile) writeTo(w io.Writer) (n int64, err error) {
	if !sched.RaceSim() {
		return k.in.(io.WriterTo).WriteTo(w)
	}
	w = &awProgWriter{s: k.s, w: w}
	devmark.Call(k.s, func() { n, err = k.in.(io.WriterTo).WriteTo(w) })
	if err == nil {
		k.s.RaceIORead()
	}
	return
}

// awProgReader and awProgWriter are the program's reader and writer
// handed to a device's ReadFrom and WriteTo under the switch: each call
// runs as the program's code.
type awProgReader struct {
	s *sched.Scheduler
	r io.Reader
}

func (p *awProgReader) Read(b []byte) (n int, err error) {
	defer p.s.ProgLeave(p.s.ProgEnter())
	devmark.Prog(func() { n, err = p.r.Read(b) })
	return
}

type awProgWriter struct {
	s *sched.Scheduler
	w io.Writer
}

func (p *awProgWriter) Write(b []byte) (n int, err error) {
	defer p.s.ProgLeave(p.s.ProgEnter())
	devmark.Prog(func() { n, err = p.w.Write(b) })
	return
}

func (k *awFile) writeString(str string) (n int, err error) {
	if !sched.RaceSim() {
		return k.in.(io.StringWriter).WriteString(str)
	}
	k.s.RaceIOWrite()
	devmark.Call(k.s, func() { n, err = k.in.(io.StringWriter).WriteString(str) })
	return
}

// ---- the network ----

type awNet struct {
	s  *sched.Scheduler
	in Net
}

func (k *awNet) Unwrap() any                       { return k.in }
func (k *awNet) awUnwrap() (any, *sched.Scheduler) { return k.in, k.s }

func (k *awNet) conn(c net.Conn, err error) (net.Conn, error) {
	if c == nil {
		return c, err
	}
	return newAWConn(k.s, c), err
}

func (k *awNet) Listen(network, address string) (l net.Listener, err error) {
	if !sched.RaceSim() {
		l, err = k.in.Listen(network, address)
	} else {
		devmark.Call(k.s, func() { l, err = k.in.Listen(network, address) })
	}
	if l == nil {
		return l, err
	}
	return &awListener{s: k.s, in: l}, err
}

func (k *awNet) Dial(network, address string) (c net.Conn, err error) {
	if !sched.RaceSim() {
		c, err = k.in.Dial(network, address)
	} else {
		devmark.Call(k.s, func() { c, err = k.in.Dial(network, address) })
	}
	return k.conn(c, err)
}

func (k *awNet) DialContext(ctx context.Context, network, address string) (c net.Conn, err error) {
	if !sched.RaceSim() {
		c, err = k.in.DialContext(ctx, network, address)
	} else {
		devmark.Call(k.s, func() { c, err = k.in.DialContext(ctx, network, address) })
	}
	return k.conn(c, err)
}

func (k *awNet) ListenPacket(network, address string) (pc net.PacketConn, err error) {
	if !sched.RaceSim() {
		pc, err = k.in.ListenPacket(network, address)
	} else {
		devmark.Call(k.s, func() { pc, err = k.in.ListenPacket(network, address) })
	}
	if pc == nil {
		return pc, err
	}
	return newAWPacketConn(k.s, pc), err
}

type awListener struct {
	s  *sched.Scheduler
	in net.Listener
}

func (k *awListener) Unwrap() any                       { return k.in }
func (k *awListener) awUnwrap() (any, *sched.Scheduler) { return k.in, k.s }

func (k *awListener) Accept() (c net.Conn, err error) {
	if !sched.RaceSim() {
		c, err = k.in.Accept()
	} else {
		devmark.Call(k.s, func() { c, err = k.in.Accept() })
	}
	if c == nil {
		return c, err
	}
	return newAWConn(k.s, c), err
}

func (k *awListener) Close() error { return devErr(k.s, k.in.Close) }

func (k *awListener) Addr() (a net.Addr) {
	if !sched.RaceSim() {
		return k.in.Addr()
	}
	devmark.Call(k.s, func() { a = k.in.Addr() })
	return
}

type awConn struct {
	s  *sched.Scheduler
	in net.Conn
}

func (k *awConn) Unwrap() any                       { return k.in }
func (k *awConn) awUnwrap() (any, *sched.Scheduler) { return k.in, k.s }

func (k *awConn) Read(p []byte) (n int, err error) {
	if !sched.RaceSim() {
		return k.in.Read(p)
	}
	devmark.Call(k.s, func() { n, err = k.in.Read(p) })
	awReadDone(k.s, p, n, err, true)
	return
}

func (k *awConn) Write(p []byte) (n int, err error) {
	if !sched.RaceSim() {
		return k.in.Write(p)
	}
	k.s.RaceIOWrite()
	devmark.Call(k.s, func() { n, err = k.in.Write(p) })
	awWriteDone(p, n)
	return
}

func (k *awConn) Close() error { return devErr(k.s, k.in.Close) }

func (k *awConn) LocalAddr() (a net.Addr) {
	if !sched.RaceSim() {
		return k.in.LocalAddr()
	}
	devmark.Call(k.s, func() { a = k.in.LocalAddr() })
	return
}

func (k *awConn) RemoteAddr() (a net.Addr) {
	if !sched.RaceSim() {
		return k.in.RemoteAddr()
	}
	devmark.Call(k.s, func() { a = k.in.RemoteAddr() })
	return
}

func (k *awConn) SetDeadline(t time.Time) error {
	return devErr(k.s, func() error { return k.in.SetDeadline(t) })
}

func (k *awConn) SetReadDeadline(t time.Time) error {
	return devErr(k.s, func() error { return k.in.SetReadDeadline(t) })
}

func (k *awConn) SetWriteDeadline(t time.Time) error {
	return devErr(k.s, func() error { return k.in.SetWriteDeadline(t) })
}

func (k *awConn) readFrom(r io.Reader) (n int64, err error) {
	if !sched.RaceSim() {
		return k.in.(io.ReaderFrom).ReadFrom(r)
	}
	k.s.RaceIOWrite()
	r = &awProgReader{s: k.s, r: r}
	devmark.Call(k.s, func() { n, err = k.in.(io.ReaderFrom).ReadFrom(r) })
	return
}

func (k *awConn) writeTo(w io.Writer) (n int64, err error) {
	if !sched.RaceSim() {
		return k.in.(io.WriterTo).WriteTo(w)
	}
	w = &awProgWriter{s: k.s, w: w}
	devmark.Call(k.s, func() { n, err = k.in.(io.WriterTo).WriteTo(w) })
	if err == nil {
		k.s.RaceIORead()
	}
	return
}

func (k *awConn) writeString(str string) (n int, err error) {
	if !sched.RaceSim() {
		return k.in.(io.StringWriter).WriteString(str)
	}
	k.s.RaceIOWrite()
	devmark.Call(k.s, func() { n, err = k.in.(io.StringWriter).WriteString(str) })
	return
}

func (k *awConn) closeWrite() error {
	return devErr(k.s, k.in.(interface{ CloseWrite() error }).CloseWrite)
}

func (k *awConn) closeRead() error {
	return devErr(k.s, k.in.(interface{ CloseRead() error }).CloseRead)
}

// awPacketConn is a datagram socket: Recvfrom and Sendto add no ioSync
// edge in Go (syscall_unix.go), so neither does it. The ranges are
// recorded, as for a stream (where the device's own copy, on the caller,
// is the access anyway).
type awPacketConn struct {
	s  *sched.Scheduler
	in net.PacketConn
}

func (k *awPacketConn) Unwrap() any                       { return k.in }
func (k *awPacketConn) awUnwrap() (any, *sched.Scheduler) { return k.in, k.s }

func (k *awPacketConn) ReadFrom(p []byte) (n int, addr net.Addr, err error) {
	if !sched.RaceSim() {
		return k.in.ReadFrom(p)
	}
	devmark.Call(k.s, func() { n, addr, err = k.in.ReadFrom(p) })
	awReadDone(k.s, p, n, err, false)
	return
}

func (k *awPacketConn) WriteTo(p []byte, addr net.Addr) (n int, err error) {
	if !sched.RaceSim() {
		return k.in.WriteTo(p, addr)
	}
	devmark.Call(k.s, func() { n, err = k.in.WriteTo(p, addr) })
	awWriteDone(p, n)
	return
}

func (k *awPacketConn) Close() error { return devErr(k.s, k.in.Close) }

func (k *awPacketConn) LocalAddr() (a net.Addr) {
	if !sched.RaceSim() {
		return k.in.LocalAddr()
	}
	devmark.Call(k.s, func() { a = k.in.LocalAddr() })
	return
}

func (k *awPacketConn) SetDeadline(t time.Time) error {
	return devErr(k.s, func() error { return k.in.SetDeadline(t) })
}

func (k *awPacketConn) SetReadDeadline(t time.Time) error {
	return devErr(k.s, func() error { return k.in.SetReadDeadline(t) })
}

func (k *awPacketConn) SetWriteDeadline(t time.Time) error {
	return devErr(k.s, func() error { return k.in.SetWriteDeadline(t) })
}

func (k *awPacketConn) writeString(str string) (n int, err error) {
	if !sched.RaceSim() {
		return k.in.(io.StringWriter).WriteString(str)
	}
	devmark.Call(k.s, func() { n, err = k.in.(io.StringWriter).WriteString(str) })
	return
}

// awOf: v's inner and scheduler when v is itself a race wrapper (the net
// helpers assert on the value they're given, not through As).
func awOf(v any) (any, *sched.Scheduler, bool) {
	k, ok := v.(awWrapper)
	if !ok {
		return nil, nil, false
	}
	in, s := k.awUnwrap()
	return in, s, true
}

func progWalk(s *sched.Scheduler, fn filepath.WalkFunc) filepath.WalkFunc {
	if s == nil || !sched.RaceSim() {
		return fn
	}
	return func(p string, info fs.FileInfo, err error) (r error) {
		defer s.ProgLeave(s.ProgEnter())
		devmark.Prog(func() { r = fn(p, info, err) })
		return
	}
}

// devGoBody is fn as the body of a goroutine w starts (race POC AW): a
// device's own when w is a device's World (a machine of the simulation's
// own) or the starter is inside a device call, under the switch.
func devGoBody(w *World, fn func()) func() {
	if !sched.RaceSim() || w.s == nil || !(w.m != nil && w.m.Internal || w.s.DevInside()) {
		return fn
	}
	return func() { devmark.Go(fn) }
}
