//go:build !race

package dst

// Design B (the race POC): under the switch, a simulated World hands the
// program its devices wrapped, so every call the program makes on them
// runs as kit code, on the calling task's executor (sched.Scheduler.Kit),
// with the program's buffers copied on the caller's goroutine
// (KitRead/KitWrite). A device then runs only on the kit's goroutines,
// whoever wrote it, and needs no change. What the wrappers don't route:
// optional interfaces the dst helpers find through Unwrap (As) run on the
// caller's goroutine as before (Chmod, Link, LockFile, Chdir, DirFS,
// Fdatasync, ...), UDP sockets (ListenPacket's PacketConn, returned
// unwrapped), and named devices (dst.Device: any type, any methods).
//
// The wrappers change what the program holds: a *kitConn, not the
// device's own type (a type assertion to it fails under the switch).

import (
	"context"
	"io/fs"
	"net"
	"time"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// raceWrapFS and raceWrapNet are w.FS() and w.Net() under the switch.
func raceWrapFS(w *World, f FS) FS {
	if w.s == nil || !sched.KitAlways() || f == nil {
		return f
	}
	return &kitFS{s: w.s, inner: f}
}

func raceWrapNet(w *World, n Net) Net {
	if w.s == nil || !sched.KitAlways() || n == nil {
		return n
	}
	return &kitNet{s: w.s, inner: n}
}

type kitFS struct {
	s     *sched.Scheduler
	inner FS
}

func (k *kitFS) Unwrap() any { return k.inner }

//go:norace
func (k *kitFS) OpenFile(name string, flag int, perm fs.FileMode) (f File, err error) {
	k.s.Kit(func() { f, err = k.inner.OpenFile(name, flag, perm) })
	if err != nil {
		return nil, err
	}
	return &kitFile{s: k.s, inner: f}, nil
}

//go:norace
func (k *kitFS) Mkdir(name string, perm fs.FileMode) (err error) {
	k.s.Kit(func() { err = k.inner.Mkdir(name, perm) })
	return
}

//go:norace
func (k *kitFS) MkdirAll(name string, perm fs.FileMode) (err error) {
	k.s.Kit(func() { err = k.inner.MkdirAll(name, perm) })
	return
}

//go:norace
func (k *kitFS) Remove(name string) (err error) {
	k.s.Kit(func() { err = k.inner.Remove(name) })
	return
}

//go:norace
func (k *kitFS) RemoveAll(name string) (err error) {
	k.s.Kit(func() { err = k.inner.RemoveAll(name) })
	return
}

//go:norace
func (k *kitFS) Rename(a, b string) (err error) {
	k.s.Kit(func() { err = k.inner.Rename(a, b) })
	return
}

//go:norace
func (k *kitFS) Stat(name string) (fi fs.FileInfo, err error) {
	k.s.Kit(func() { fi, err = k.inner.Stat(name) })
	return
}

//go:norace
func (k *kitFS) ReadDir(name string) (es []fs.DirEntry, err error) {
	k.s.Kit(func() { es, err = k.inner.ReadDir(name) })
	return
}

type kitFile struct {
	s     *sched.Scheduler
	inner File
}

func (k *kitFile) Unwrap() any { return k.inner }

func (k *kitFile) Read(p []byte) (int, error)  { return KitRead(p, k.inner.Read) }
func (k *kitFile) Write(p []byte) (int, error) { return KitWrite(p, k.inner.Write) }
func (k *kitFile) ReadAt(p []byte, off int64) (int, error) {
	return KitRead(p, func(b []byte) (int, error) { return k.inner.ReadAt(b, off) })
}
func (k *kitFile) WriteAt(p []byte, off int64) (int, error) {
	return KitWrite(p, func(b []byte) (int, error) { return k.inner.WriteAt(b, off) })
}

//go:norace
func (k *kitFile) Seek(off int64, whence int) (n int64, err error) {
	k.s.Kit(func() { n, err = k.inner.Seek(off, whence) })
	return
}

//go:norace
func (k *kitFile) Close() (err error) {
	k.s.Kit(func() { err = k.inner.Close() })
	return
}

//go:norace
func (k *kitFile) Name() (n string) {
	k.s.Kit(func() { n = k.inner.Name() })
	return
}

//go:norace
func (k *kitFile) Stat() (fi fs.FileInfo, err error) {
	k.s.Kit(func() { fi, err = k.inner.Stat() })
	return
}

//go:norace
func (k *kitFile) Sync() (err error) {
	k.s.Kit(func() { err = k.inner.Sync() })
	return
}

//go:norace
func (k *kitFile) Truncate(size int64) (err error) {
	k.s.Kit(func() { err = k.inner.Truncate(size) })
	return
}

//go:norace
func (k *kitFile) ReadDir(n int) (es []fs.DirEntry, err error) {
	k.s.Kit(func() { es, err = k.inner.ReadDir(n) })
	return
}

type kitNet struct {
	s     *sched.Scheduler
	inner Net
}

func (k *kitNet) Unwrap() any { return k.inner }

//go:norace
func (k *kitNet) Listen(network, address string) (l net.Listener, err error) {
	k.s.Kit(func() { l, err = k.inner.Listen(network, address) })
	if err != nil {
		return nil, err
	}
	return &kitListener{s: k.s, inner: l}, nil
}

//go:norace
func (k *kitNet) Dial(network, address string) (c net.Conn, err error) {
	k.s.Kit(func() { c, err = k.inner.Dial(network, address) })
	return k.conn(c, err)
}

//go:norace
func (k *kitNet) DialContext(ctx context.Context, network, address string) (c net.Conn, err error) {
	k.s.Kit(func() { c, err = k.inner.DialContext(ctx, network, address) })
	return k.conn(c, err)
}

func (k *kitNet) conn(c net.Conn, err error) (net.Conn, error) {
	if err != nil || c == nil {
		return c, err
	}
	return &kitConn{s: k.s, inner: c}, nil
}

// ListenPacket: UDP isn't routed (the POC's slice).
func (k *kitNet) ListenPacket(network, address string) (net.PacketConn, error) {
	return k.inner.ListenPacket(network, address)
}

type kitListener struct {
	s     *sched.Scheduler
	inner net.Listener
}

func (k *kitListener) Unwrap() any { return k.inner }

//go:norace
func (k *kitListener) Accept() (c net.Conn, err error) {
	k.s.Kit(func() { c, err = k.inner.Accept() })
	if err != nil || c == nil {
		return c, err
	}
	return &kitConn{s: k.s, inner: c}, nil
}

//go:norace
func (k *kitListener) Close() (err error) {
	k.s.Kit(func() { err = k.inner.Close() })
	return
}

//go:norace
func (k *kitListener) Addr() (a net.Addr) {
	k.s.Kit(func() { a = k.inner.Addr() })
	return
}

type kitConn struct {
	s     *sched.Scheduler
	inner net.Conn
}

func (k *kitConn) Unwrap() any { return k.inner }

func (k *kitConn) Read(p []byte) (int, error)  { return KitRead(p, k.inner.Read) }
func (k *kitConn) Write(p []byte) (int, error) { return KitWrite(p, k.inner.Write) }

//go:norace
func (k *kitConn) Close() (err error) {
	k.s.Kit(func() { err = k.inner.Close() })
	return
}

//go:norace
func (k *kitConn) LocalAddr() (a net.Addr) {
	k.s.Kit(func() { a = k.inner.LocalAddr() })
	return
}

//go:norace
func (k *kitConn) RemoteAddr() (a net.Addr) {
	k.s.Kit(func() { a = k.inner.RemoteAddr() })
	return
}

//go:norace
func (k *kitConn) SetDeadline(t time.Time) (err error) {
	k.s.Kit(func() { err = k.inner.SetDeadline(t) })
	return
}

//go:norace
func (k *kitConn) SetReadDeadline(t time.Time) (err error) {
	k.s.Kit(func() { err = k.inner.SetReadDeadline(t) })
	return
}

//go:norace
func (k *kitConn) SetWriteDeadline(t time.Time) (err error) {
	k.s.Kit(func() { err = k.inner.SetWriteDeadline(t) })
	return
}

// The optional methods the dst helpers assert directly (not through As):
// each is the helper on the device's connection, so a connection without
// it still says errors.ErrUnsupported.

//go:norace
func (k *kitConn) CloseWrite() (err error) {
	k.s.Kit(func() { err = CloseWrite(k.inner) })
	return
}

//go:norace
func (k *kitConn) CloseRead() (err error) {
	k.s.Kit(func() { err = CloseRead(k.inner) })
	return
}

//go:norace
func (k *kitConn) SetLinger(sec int) (err error) {
	k.s.Kit(func() { err = SetLinger(k.inner, sec) })
	return
}

//go:norace
func (k *kitConn) SetNoDelay(b bool) (err error) {
	k.s.Kit(func() { err = SetNoDelay(k.inner, b) })
	return
}

//go:norace
func (k *kitConn) SetKeepAlive(b bool) (err error) {
	k.s.Kit(func() { err = SetKeepAlive(k.inner, b) })
	return
}

//go:norace
func (k *kitConn) SetKeepAlivePeriod(d time.Duration) (err error) {
	k.s.Kit(func() { err = SetKeepAlivePeriod(k.inner, d) })
	return
}

//go:norace
func (k *kitConn) SetKeepAliveConfig(c net.KeepAliveConfig) (err error) {
	k.s.Kit(func() { err = SetKeepAliveConfig(k.inner, c) })
	return
}

//go:norace
func (k *kitConn) SetReadBuffer(n int) (err error) {
	k.s.Kit(func() { err = SetReadBuffer(k.inner, n) })
	return
}

//go:norace
func (k *kitConn) SetWriteBuffer(n int) (err error) {
	k.s.Kit(func() { err = SetWriteBuffer(k.inner, n) })
	return
}
