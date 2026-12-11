package dst

// Design D (the race POC): a simulated World hands the program its
// devices wrapped, so every call the program makes on them runs as device
// code, on a device-side goroutine (sched.Scheduler.Device), whoever
// wrote the device. The wrappers sit at the World layer that every dst.FS
// and dst.Net device goes through (under the process's working
// directory, over the host's disk or mounts; over the host's network
// attachment); a device needs no change and gets no special treatment.
//
// A buffer crosses the boundary on the caller's goroutine, as it does in
// syscall.Read and Write: a Write's bytes are copied before the device
// sees them, a Read's after it filled the kit's copy (devio_race.go
// records the caller's accesses and Go's ioSync edge under -race). The
// device never holds the program's memory, nor the program the device's
// through a Read or Write.
//
// Every optional method the dst helpers look for is the wrapper's own,
// routed (the helper on the device's FS, file or connection), so a
// helper never reaches a device past the wrapper. Unwrap still gives the
// device (As finds its own type and capabilities). Always on: with and
// without -race, the program sees the same execution.

import (
	"context"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"path/filepath"
	"time"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// wrapSimFS and wrapSimNet are a simulated World's FS and Net: the
// device under the working directory, wrapped.
//
//go:norace
func wrapSimFS(s *sched.Scheduler, f FS) FS {
	if s == nil || f == nil {
		return f
	}
	if c, ok := f.(*cwdFS); ok {
		if _, done := c.inner.(*devFS); !done {
			c.inner = &devFS{s: s, inner: c.inner}
		}
		return c
	}
	if _, done := f.(*devFS); done {
		return f
	}
	return &devFS{s: s, inner: f}
}

//go:norace
func wrapSimNet(s *sched.Scheduler, n Net) Net {
	if s == nil || n == nil {
		return n
	}
	if _, done := n.(*devNet); done {
		return n
	}
	return &devNet{s: s, inner: n}
}

type devFS struct {
	s     *sched.Scheduler
	inner FS
}

//go:norace
func (k *devFS) Unwrap() any { return k.inner }

//go:norace
func (k *devFS) file(f File, err error) (File, error) {
	if err != nil || f == nil {
		return f, err
	}
	return devFileVariant(&devFile{s: k.s, inner: f}), nil
}

//go:norace
func (k *devFS) OpenFile(name string, flag int, perm fs.FileMode) (f File, err error) {
	k.s.Device(func() { f, err = k.inner.OpenFile(name, flag, perm) })
	return k.file(f, err)
}

//go:norace
func (k *devFS) Mkdir(name string, perm fs.FileMode) (err error) {
	k.s.Device(func() { err = k.inner.Mkdir(name, perm) })
	return
}

//go:norace
func (k *devFS) MkdirAll(name string, perm fs.FileMode) (err error) {
	k.s.Device(func() { err = k.inner.MkdirAll(name, perm) })
	return
}

//go:norace
func (k *devFS) Remove(name string) (err error) {
	k.s.Device(func() { err = k.inner.Remove(name) })
	return
}

//go:norace
func (k *devFS) RemoveAll(name string) (err error) {
	k.s.Device(func() { err = k.inner.RemoveAll(name) })
	return
}

//go:norace
func (k *devFS) Rename(a, b string) (err error) {
	k.s.Device(func() { err = k.inner.Rename(a, b) })
	return
}

//go:norace
func (k *devFS) Stat(name string) (fi fs.FileInfo, err error) {
	k.s.Device(func() { fi, err = k.inner.Stat(name) })
	return
}

//go:norace
func (k *devFS) ReadDir(name string) (es []fs.DirEntry, err error) {
	k.s.Device(func() { es, err = k.inner.ReadDir(name) })
	return
}

// The optional interfaces: the helper on the device, routed.

//go:norace
func (k *devFS) Chmod(name string, mode fs.FileMode) (err error) {
	k.s.Device(func() { err = Chmod(k.inner, name, mode) })
	return
}

//go:norace
func (k *devFS) Chtimes(name string, atime, mtime time.Time) (err error) {
	k.s.Device(func() { err = Chtimes(k.inner, name, atime, mtime) })
	return
}

//go:norace
func (k *devFS) Truncate(name string, size int64) (err error) {
	k.s.Device(func() { err = Truncate(k.inner, name, size) })
	return
}

//go:norace
func (k *devFS) MkdirTemp(dir, pattern string) (n string, err error) {
	k.s.Device(func() { n, err = MkdirTemp(k.inner, dir, pattern) })
	return
}

//go:norace
func (k *devFS) CreateTemp(dir, pattern string) (f File, err error) {
	k.s.Device(func() { f, err = CreateTemp(k.inner, dir, pattern) })
	return k.file(f, err)
}

//go:norace
func (k *devFS) Link(oldname, newname string) (err error) {
	k.s.Device(func() { err = Link(k.inner, oldname, newname) })
	return
}

//go:norace
func (k *devFS) LockFile(name string) (unlock func() error, err error) {
	var inner func() error
	k.s.Device(func() { inner, err = LockFile(k.inner, name) })
	if err != nil || inner == nil {
		return inner, err
	}
	return func() (err error) {
		k.s.Device(func() { err = inner() })
		return
	}, nil
}

//go:norace
func (k *devFS) Getwd() (d string, err error) {
	k.s.Device(func() { d, err = Getwd(k.inner) })
	return
}

//go:norace
func (k *devFS) Abs(name string) (a string, err error) {
	k.s.Device(func() { a, err = Abs(k.inner, name) })
	return
}

//go:norace
func (k *devFS) Chdir(dir string) (err error) {
	k.s.Device(func() { err = Chdir(k.inner, dir) })
	return
}

//go:norace
func (k *devFS) FreeSpace() (free uint64, ok bool) {
	k.s.Device(func() { free, ok = FreeSpace(k.inner) })
	return
}

//go:norace
func (k *devFS) Glob(pattern string) (m []string, err error) {
	k.s.Device(func() { m, err = Glob(k.inner, pattern) })
	return
}

// WalkDir, Walk and DirFS call the program back (fn; the fs.FS's
// methods): they run the dst algorithm over the wrapper, so each device
// call is routed and fn runs on the caller's goroutine. A device's own
// WalkDir, Walk or DirFS isn't used.
//
//go:norace
func (k *devFS) WalkDir(root string, fn fs.WalkDirFunc) error { return walkDirOver(k, root, fn) }

//go:norace
func (k *devFS) Walk(root string, fn filepath.WalkFunc) error { return walkOver(k, root, fn) }

//go:norace
func (k *devFS) DirFS(dir string) fs.FS { return dirFS{k, dir} }

type devFile struct {
	s     *sched.Scheduler
	inner File
}

//go:norace
func (k *devFile) Unwrap() any { return k.inner }

//go:norace
func (k *devFile) Read(p []byte) (int, error) { return devRead(k.s, p, k.inner.Read, true) }

//go:norace
func (k *devFile) Write(p []byte) (int, error) {
	return devWrite(k.s, p, k.inner.Write, true)
}

//go:norace
func (k *devFile) ReadAt(p []byte, off int64) (int, error) {
	return devRead(k.s, p, func(b []byte) (int, error) { return k.inner.ReadAt(b, off) }, true)
}

//go:norace
func (k *devFile) WriteAt(p []byte, off int64) (int, error) {
	return devWrite(k.s, p, func(b []byte) (int, error) { return k.inner.WriteAt(b, off) }, true)
}

//go:norace
func (k *devFile) Seek(off int64, whence int) (n int64, err error) {
	k.s.Device(func() { n, err = k.inner.Seek(off, whence) })
	return
}

//go:norace
func (k *devFile) Close() (err error) {
	k.s.Device(func() { err = k.inner.Close() })
	return
}

//go:norace
func (k *devFile) Name() (n string) {
	k.s.Device(func() { n = k.inner.Name() })
	return
}

//go:norace
func (k *devFile) Stat() (fi fs.FileInfo, err error) {
	k.s.Device(func() { fi, err = k.inner.Stat() })
	return
}

//go:norace
func (k *devFile) Sync() (err error) {
	k.s.Device(func() { err = k.inner.Sync() })
	return
}

//go:norace
func (k *devFile) Truncate(size int64) (err error) {
	k.s.Device(func() { err = k.inner.Truncate(size) })
	return
}

//go:norace
func (k *devFile) ReadDir(n int) (es []fs.DirEntry, err error) {
	k.s.Device(func() { es, err = k.inner.ReadDir(n) })
	return
}

type devNet struct {
	s     *sched.Scheduler
	inner Net
}

//go:norace
func (k *devNet) Unwrap() any { return k.inner }

//go:norace
func (k *devNet) Listen(network, address string) (l net.Listener, err error) {
	k.s.Device(func() { l, err = k.inner.Listen(network, address) })
	if err != nil || l == nil {
		return l, err
	}
	return &devListener{s: k.s, inner: l}, nil
}

//go:norace
func (k *devNet) Dial(network, address string) (c net.Conn, err error) {
	k.s.Device(func() { c, err = k.inner.Dial(network, address) })
	return devConnOf(k.s, c, err)
}

//go:norace
func (k *devNet) DialContext(ctx context.Context, network, address string) (c net.Conn, err error) {
	k.s.Device(func() { c, err = k.inner.DialContext(ctx, network, address) })
	return devConnOf(k.s, c, err)
}

//go:norace
func (k *devNet) ListenPacket(network, address string) (pc net.PacketConn, err error) {
	k.s.Device(func() { pc, err = k.inner.ListenPacket(network, address) })
	if err != nil || pc == nil {
		return pc, err
	}
	return devPacketConnVariant(&devPacketConn{s: k.s, inner: pc}), nil
}

//go:norace
func devConnOf(s *sched.Scheduler, c net.Conn, err error) (net.Conn, error) {
	if err != nil || c == nil {
		return c, err
	}
	return devConnVariant(&devConn{s: s, inner: c}), nil
}

type devListener struct {
	s     *sched.Scheduler
	inner net.Listener
}

//go:norace
func (k *devListener) Unwrap() any { return k.inner }

//go:norace
func (k *devListener) Accept() (c net.Conn, err error) {
	k.s.Device(func() { c, err = k.inner.Accept() })
	return devConnOf(k.s, c, err)
}

//go:norace
func (k *devListener) Close() (err error) {
	k.s.Device(func() { err = k.inner.Close() })
	return
}

//go:norace
func (k *devListener) Addr() (a net.Addr) {
	k.s.Device(func() { a = k.inner.Addr() })
	return
}

type devConn struct {
	s     *sched.Scheduler
	inner net.Conn
}

//go:norace
func (k *devConn) Unwrap() any { return k.inner }

//go:norace
func (k *devConn) Read(p []byte) (int, error) { return devRead(k.s, p, k.inner.Read, true) }

//go:norace
func (k *devConn) Write(p []byte) (int, error) { return devWrite(k.s, p, k.inner.Write, true) }

//go:norace
func (k *devConn) Close() (err error) {
	k.s.Device(func() { err = k.inner.Close() })
	return
}

//go:norace
func (k *devConn) LocalAddr() (a net.Addr) {
	k.s.Device(func() { a = k.inner.LocalAddr() })
	return
}

//go:norace
func (k *devConn) RemoteAddr() (a net.Addr) {
	k.s.Device(func() { a = k.inner.RemoteAddr() })
	return
}

//go:norace
func (k *devConn) SetDeadline(t time.Time) (err error) {
	k.s.Device(func() { err = k.inner.SetDeadline(t) })
	return
}

//go:norace
func (k *devConn) SetReadDeadline(t time.Time) (err error) {
	k.s.Device(func() { err = k.inner.SetReadDeadline(t) })
	return
}

//go:norace
func (k *devConn) SetWriteDeadline(t time.Time) (err error) {
	k.s.Device(func() { err = k.inner.SetWriteDeadline(t) })
	return
}

// devPacketConn is a datagram socket: Recvfrom and Sendto add no ioSync
// edge in Go (syscall_unix.go), so neither does it.
type devPacketConn struct {
	s     *sched.Scheduler
	inner net.PacketConn
}

//go:norace
func (k *devPacketConn) Unwrap() any { return k.inner }

//go:norace
func (k *devPacketConn) ReadFrom(p []byte) (n int, addr net.Addr, err error) {
	n, err = devRead(k.s, p, func(b []byte) (int, error) {
		var n int
		var err error
		n, addr, err = k.inner.ReadFrom(b)
		return n, err
	}, false)
	return
}

//go:norace
func (k *devPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	return devWrite(k.s, p, func(b []byte) (int, error) { return k.inner.WriteTo(b, addr) }, false)
}

// ReadFromUDP, WriteToUDP and their AddrPort forms aren't the wrapper's:
// the dst helpers fall back to its ReadFrom and WriteTo.

//go:norace
func (k *devPacketConn) Close() (err error) {
	k.s.Device(func() { err = k.inner.Close() })
	return
}

//go:norace
func (k *devPacketConn) LocalAddr() (a net.Addr) {
	k.s.Device(func() { a = k.inner.LocalAddr() })
	return
}

//go:norace
func (k *devPacketConn) SetDeadline(t time.Time) (err error) {
	k.s.Device(func() { err = k.inner.SetDeadline(t) })
	return
}

//go:norace
func (k *devPacketConn) SetReadDeadline(t time.Time) (err error) {
	k.s.Device(func() { err = k.inner.SetReadDeadline(t) })
	return
}

//go:norace
func (k *devPacketConn) SetWriteDeadline(t time.Time) (err error) {
	k.s.Device(func() { err = k.inner.SetWriteDeadline(t) })
	return
}

// The wrappers are go:norace: the user half's reads of what the device
// side returned (the closures' results) are the boundary's, not the
// program's.
//
// devRead runs read on the device side into a buffer of the kit's, then
// copies what it read into p on the caller's goroutine. devWrite copies p
// first. io says whether the call is read(2)/write(2)-like (Go's ioSync
// edge), not a datagram's.
//
//go:norace
func devRead(s *sched.Scheduler, p []byte, read func([]byte) (int, error), io bool) (n int, err error) {
	kb := make([]byte, len(p))
	s.Device(func() { n, err = read(kb) })
	k := min(max(n, 0), len(p))
	devCopyOut(s, p[:k], kb[:k], err == nil && io)
	return n, err
}

//go:norace
func devWrite(s *sched.Scheduler, p []byte, write func([]byte) (int, error), io bool) (n int, err error) {
	if io {
		devIOWrite(s)
	}
	kb := devCopyIn(p)
	s.Device(func() { n, err = write(kb) })
	devReadDone(p[:min(max(n, 0), len(p))])
	return n, err
}

// devRouted is every wrapper's: the dst helpers that reach a handle's
// other optional methods (SetLinger, Fdatasync, a listener's SetDeadline,
// the UDP forms...) call them on the inner handle through it, on the
// device side, as they would on the handle itself without BD.
type devRouted interface {
	devRoute(f func(inner any))
}

//go:norace
func (k *devFile) devRoute(f func(any)) { k.s.Device(func() { f(k.inner) }) }

//go:norace
func (k *devConn) devRoute(f func(any)) { k.s.Device(func() { f(k.inner) }) }

//go:norace
func (k *devListener) devRoute(f func(any)) { k.s.Device(func() { f(k.inner) }) }

//go:norace
func (k *devPacketConn) devRoute(f func(any)) { k.s.Device(func() { f(k.inner) }) }

// The optional methods std asserts (the variants', devvar.go). A
// ReaderFrom or WriterTo of the device calls the program's reader or
// writer back: on the program's goroutine (an upcall).

//go:norace
func devReadFrom(s *sched.Scheduler, inner any, r io.Reader) (n int64, err error) {
	s.Device(func() { n, err = inner.(io.ReaderFrom).ReadFrom(upReader{s, r}) })
	return
}

//go:norace
func devWriteTo(s *sched.Scheduler, inner any, w io.Writer) (n int64, err error) {
	s.Device(func() { n, err = inner.(io.WriterTo).WriteTo(upWriter{s, w}) })
	return
}

//go:norace
func devWriteString(s *sched.Scheduler, inner any, str string, io bool) (n int, err error) {
	if io {
		devIOWrite(s)
	}
	s.Device(func() { n, err = inner.(interface{ WriteString(string) (int, error) }).WriteString(str) })
	return
}

type upReader struct {
	s *sched.Scheduler
	r io.Reader
}

//go:norace
func (u upReader) Read(p []byte) (n int, err error) {
	u.s.UpCall(func() { n, err = u.r.Read(p) })
	return
}

type upWriter struct {
	s *sched.Scheduler
	w io.Writer
}

//go:norace
func (u upWriter) Write(p []byte) (n int, err error) {
	u.s.UpCall(func() { n, err = u.w.Write(p) })
	return
}

func (k *devConn) readFrom(r io.Reader) (int64, error) { return devReadFrom(k.s, k.inner, r) }
func (k *devConn) writeTo(w io.Writer) (int64, error)  { return devWriteTo(k.s, k.inner, w) }
func (k *devConn) writeString(s string) (int, error)   { return devWriteString(k.s, k.inner, s, true) }
func (k *devFile) readFrom(r io.Reader) (int64, error) { return devReadFrom(k.s, k.inner, r) }
func (k *devFile) writeTo(w io.Writer) (int64, error)  { return devWriteTo(k.s, k.inner, w) }
func (k *devFile) writeString(s string) (int, error)   { return devWriteString(k.s, k.inner, s, true) }
func (k *devPacketConn) writeString(s string) (int, error) {
	return devWriteString(k.s, k.inner, s, false) // a datagram: no ioSync edge
}

//go:norace
func (k *devConn) closeWrite() (err error) {
	k.s.Device(func() { err = k.inner.(interface{ CloseWrite() error }).CloseWrite() })
	return
}

//go:norace
func (k *devConn) closeRead() (err error) {
	k.s.Device(func() { err = k.inner.(interface{ CloseRead() error }).CloseRead() })
	return
}

// devUDP: the typed UDP helpers on a wrapped packet conn: the device's
// own form when it has one (as without BD), its buffer crossing as
// ReadFrom's and WriteTo's do (no ioSync edge: a datagram's).
type devUDP interface {
	readFromUDP(b []byte) (int, *net.UDPAddr, error)
	writeToUDP(b []byte, addr *net.UDPAddr) (int, error)
	readFromUDPAddrPort(b []byte) (int, netip.AddrPort, error)
	writeToUDPAddrPort(b []byte, addr netip.AddrPort) (int, error)
}

//go:norace
func (k *devPacketConn) readFromUDP(b []byte) (n int, addr *net.UDPAddr, err error) {
	n, err = devRead(k.s, b, func(kb []byte) (int, error) {
		var n int
		var err error
		n, addr, err = ReadFromUDP(k.inner, kb)
		return n, err
	}, false)
	return
}

//go:norace
func (k *devPacketConn) writeToUDP(b []byte, addr *net.UDPAddr) (int, error) {
	return devWrite(k.s, b, func(kb []byte) (int, error) { return WriteToUDP(k.inner, kb, addr) }, false)
}

//go:norace
func (k *devPacketConn) readFromUDPAddrPort(b []byte) (n int, addr netip.AddrPort, err error) {
	n, err = devRead(k.s, b, func(kb []byte) (int, error) {
		var n int
		var err error
		n, addr, err = ReadFromUDPAddrPort(k.inner, kb)
		return n, err
	}, false)
	return
}

//go:norace
func (k *devPacketConn) writeToUDPAddrPort(b []byte, addr netip.AddrPort) (int, error) {
	return devWrite(k.s, b, func(kb []byte) (int, error) { return WriteToUDPAddrPort(k.inner, kb, addr) }, false)
}

// The std types' own methods a wrapper always has (*net.TCPConn's,
// *net.TCPListener's, *net.UDPConn's, *os.File's), each the dst helper on
// the inner handle, on the device side: a device without one answers
// errors.ErrUnsupported (or fs's), as the helper does. (A raw assertion
// on one of these is true on every wrapper; without BD it is the
// device's own answer. The built-in devices have them all.)

//go:norace
func (k *devConn) SetLinger(sec int) (err error) {
	k.s.Device(func() { err = SetLinger(k.inner, sec) })
	return
}

//go:norace
func (k *devConn) SetNoDelay(b bool) (err error) {
	k.s.Device(func() { err = SetNoDelay(k.inner, b) })
	return
}

//go:norace
func (k *devConn) SetKeepAlive(b bool) (err error) {
	k.s.Device(func() { err = SetKeepAlive(k.inner, b) })
	return
}

//go:norace
func (k *devConn) SetKeepAlivePeriod(d time.Duration) (err error) {
	k.s.Device(func() { err = SetKeepAlivePeriod(k.inner, d) })
	return
}

//go:norace
func (k *devConn) SetKeepAliveConfig(c net.KeepAliveConfig) (err error) {
	k.s.Device(func() { err = SetKeepAliveConfig(k.inner, c) })
	return
}

//go:norace
func (k *devConn) SetReadBuffer(n int) (err error) {
	k.s.Device(func() { err = SetReadBuffer(k.inner, n) })
	return
}

//go:norace
func (k *devConn) SetWriteBuffer(n int) (err error) {
	k.s.Device(func() { err = SetWriteBuffer(k.inner, n) })
	return
}

//go:norace
func (k *devListener) SetDeadline(t time.Time) (err error) {
	k.s.Device(func() { err = SetAcceptDeadline(k.inner, t) })
	return
}

//go:norace
func (k *devPacketConn) SetReadBuffer(n int) (err error) {
	k.s.Device(func() { err = SetReadBuffer(k.inner, n) })
	return
}

//go:norace
func (k *devPacketConn) SetWriteBuffer(n int) (err error) {
	k.s.Device(func() { err = SetWriteBuffer(k.inner, n) })
	return
}

//go:norace
func (k *devFile) Chmod(mode fs.FileMode) (err error) {
	k.s.Device(func() { err = FileChmod(k.inner, mode) })
	return
}

//go:norace
func (k *devFile) Readdirnames(n int) (names []string, err error) {
	k.s.Device(func() { names, err = Readdirnames(k.inner, n) })
	return
}

//go:norace
func (k *devFile) Readdir(n int) (infos []fs.FileInfo, err error) {
	k.s.Device(func() { infos, err = Readdir(k.inner, n) })
	return
}
