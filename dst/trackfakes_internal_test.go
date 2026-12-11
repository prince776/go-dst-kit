// The tracking layer's test fakes, shared by the race and !race builds
// (track_race_internal_test.go and track_internal_test.go).

package dst

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"time"

	"github.com/prince776/go-dst-kit/internal/sched"
)

func testMachine(name string) *sched.Machine { return &sched.Machine{Name: name} }

// fakeFS is a test filesystem: it keeps every file it opens (as a device
// does), can fail an open, and has a capability of its own that only As
// finds through a wrapper's Unwrap.
type fakeFS struct {
	open     map[string]*fakeFile
	failOpen error
}

func (d *fakeFS) OpenFile(name string, _ int, _ fs.FileMode) (File, error) {
	if d.failOpen != nil {
		return nil, d.failOpen
	}
	f := &fakeFile{name: name}
	if d.open == nil {
		d.open = map[string]*fakeFile{}
	}
	d.open[name] = f
	return f, nil
}
func (d *fakeFS) Mkdir(string, fs.FileMode) error       { return nil }
func (d *fakeFS) MkdirAll(string, fs.FileMode) error    { return nil }
func (d *fakeFS) Remove(string) error                   { return fs.ErrNotExist }
func (d *fakeFS) RemoveAll(string) error                { return nil }
func (d *fakeFS) Rename(string, string) error           { return fs.ErrNotExist }
func (d *fakeFS) Stat(string) (fs.FileInfo, error)      { return nil, fs.ErrNotExist }
func (d *fakeFS) ReadDir(string) ([]fs.DirEntry, error) { return nil, fs.ErrNotExist }
func (d *fakeFS) Caps() string                          { return "fake caps" }

// lockerFS is a fakeFS that is also a FileLocker, in simdisk's shape:
// LockFile creates the file and holds an exclusive lock per name until
// the unlock func runs, and a second lock of a held name fails with
// ErrLocked.
type lockerFS struct {
	fakeFS
	locked map[string]bool
}

func (d *lockerFS) LockFile(name string) (func() error, error) {
	if _, err := d.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600); err != nil {
		return nil, err
	}
	if d.locked[name] {
		return nil, &fs.PathError{Op: "flock", Path: name, Err: ErrLocked}
	}
	if d.locked == nil {
		d.locked = map[string]bool{}
	}
	d.locked[name] = true
	return func() error {
		delete(d.locked, name)
		return nil
	}, nil
}

// tmpFS is a fakeFS that is also a TempMaker, and can fail a create.
type tmpFS struct {
	fakeFS
	failTemp error
}

func (d *tmpFS) MkdirTemp(dir, pattern string) (string, error) {
	return dir + "/" + pattern, nil
}

func (d *tmpFS) CreateTemp(dir, pattern string) (File, error) {
	if d.failTemp != nil {
		return nil, d.failTemp
	}
	return d.OpenFile("created"+pattern, os.O_RDWR, 0o600)
}

// fakeFile is a test file: bytes in memory, closed flagged. named
// counts Name calls: tracking must not ask a handle's name (the user's
// arguments name the entry).
type fakeFile struct {
	name   string
	named  int
	closed bool
	data   []byte
	off    int64
}

func (f *fakeFile) Read(p []byte) (int, error) {
	if f.off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.off:])
	f.off += int64(n)
	return n, nil
}
func (f *fakeFile) Write(p []byte) (int, error) {
	f.data = append(f.data, p...)
	return len(p), nil
}
func (f *fakeFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	return copy(p, f.data[off:]), nil
}
func (f *fakeFile) WriteAt(p []byte, off int64) (int, error) {
	for int64(len(f.data)) < off+int64(len(p)) {
		f.data = append(f.data, 0)
	}
	copy(f.data[off:], p)
	return len(p), nil
}
func (f *fakeFile) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		f.off = off
	case io.SeekCurrent:
		f.off += off
	case io.SeekEnd:
		f.off = int64(len(f.data)) + off
	}
	return f.off, nil
}
func (f *fakeFile) Close() error                       { f.closed = true; return nil }
func (f *fakeFile) Name() string                       { f.named++; return f.name }
func (f *fakeFile) Caps() string                       { return "fake file caps" }
func (f *fakeFile) Stat() (fs.FileInfo, error)         { return nil, fs.ErrNotExist }
func (f *fakeFile) Sync() error                        { return nil }
func (f *fakeFile) Truncate(size int64) error          { f.data = f.data[:size]; return nil }
func (f *fakeFile) ReadDir(int) ([]fs.DirEntry, error) { return nil, errors.New("not a directory") }

// countedConn is a connection with the optional socket methods directly,
// as the net package's types have them, counting each call.
type countedConn struct {
	ra               *net.TCPAddr
	nCloseWrite      int
	nCloseRead       int
	nLinger          int
	nNoDelay         int
	nKeepAlive       int
	nKeepAlivePeriod int
	nKeepAliveConfig int
	nReadBuffer      int
	nWriteBuffer     int
	closed           bool
}

func (c *countedConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (c *countedConn) Write(p []byte) (int, error)      { return len(p), nil }
func (c *countedConn) Close() error                     { c.closed = true; return nil }
func (c *countedConn) LocalAddr() net.Addr              { return c.ra }
func (c *countedConn) RemoteAddr() net.Addr             { return c.ra }
func (c *countedConn) SetDeadline(time.Time) error      { return nil }
func (c *countedConn) SetReadDeadline(time.Time) error  { return nil }
func (c *countedConn) SetWriteDeadline(time.Time) error { return nil }

func (c *countedConn) CloseWrite() error                      { c.nCloseWrite++; return nil }
func (c *countedConn) CloseRead() error                       { c.nCloseRead++; return nil }
func (c *countedConn) SetLinger(int) error                    { c.nLinger++; return nil }
func (c *countedConn) SetNoDelay(bool) error                  { c.nNoDelay++; return nil }
func (c *countedConn) SetKeepAlive(bool) error                { c.nKeepAlive++; return nil }
func (c *countedConn) SetKeepAlivePeriod(time.Duration) error { c.nKeepAlivePeriod++; return nil }
func (c *countedConn) SetKeepAliveConfig(net.KeepAliveConfig) error {
	c.nKeepAliveConfig++
	return nil
}
func (c *countedConn) SetReadBuffer(int) error  { c.nReadBuffer++; return nil }
func (c *countedConn) SetWriteBuffer(int) error { c.nWriteBuffer++; return nil }

// countedPC is a packet connection with the UDP methods directly,
// counting each call.
type countedPC struct {
	la                   *net.UDPAddr
	ua                   *net.UDPAddr
	nReadFromUDP         int
	nWriteToUDP          int
	nReadFromUDPAddrPort int
	nWriteToUDPAddrPort  int
	nReadBuffer          int
	nWriteBuffer         int
	closed               bool
}

func (p *countedPC) ReadFrom([]byte) (int, net.Addr, error) { return 0, p.la, nil }
func (p *countedPC) WriteTo([]byte, net.Addr) (int, error)  { return 0, nil }
func (p *countedPC) Close() error                           { p.closed = true; return nil }
func (p *countedPC) LocalAddr() net.Addr                    { return p.la }
func (p *countedPC) SetDeadline(time.Time) error            { return nil }
func (p *countedPC) SetReadDeadline(time.Time) error        { return nil }
func (p *countedPC) SetWriteDeadline(time.Time) error       { return nil }
func (p *countedPC) ReadFromUDP(b []byte) (int, *net.UDPAddr, error) {
	p.nReadFromUDP++
	return len(b), p.ua, nil
}
func (p *countedPC) WriteToUDP(b []byte, addr *net.UDPAddr) (int, error) {
	p.nWriteToUDP++
	return len(b), nil
}
func (p *countedPC) ReadFromUDPAddrPort(b []byte) (int, netip.AddrPort, error) {
	p.nReadFromUDPAddrPort++
	return len(b), netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), 53), nil
}
func (p *countedPC) WriteToUDPAddrPort(b []byte, addr netip.AddrPort) (int, error) {
	p.nWriteToUDPAddrPort++
	return len(b), nil
}
func (p *countedPC) SetReadBuffer(int) error  { p.nReadBuffer++; return nil }
func (p *countedPC) SetWriteBuffer(int) error { p.nWriteBuffer++; return nil }

// countedLn is a listener with SetDeadline directly, counting it.
type countedLn struct {
	la           *net.TCPAddr
	queued       []*countedConn
	nAccept      int
	nSetDeadline int
	closed       bool
}

func (l *countedLn) Accept() (net.Conn, error) {
	l.nAccept++
	if len(l.queued) == 0 {
		return nil, io.EOF
	}
	c := l.queued[0]
	l.queued = l.queued[1:]
	return c, nil
}
func (l *countedLn) Close() error                { l.closed = true; return nil }
func (l *countedLn) Addr() net.Addr              { return l.la }
func (l *countedLn) SetDeadline(time.Time) error { l.nSetDeadline++; return nil }

// bareConn and barePC have none of the optional methods.
type bareConn struct{ closed bool }

func (b *bareConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (b *bareConn) Write(p []byte) (int, error)      { return len(p), nil }
func (b *bareConn) Close() error                     { b.closed = true; return nil }
func (b *bareConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (b *bareConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (b *bareConn) SetDeadline(time.Time) error      { return nil }
func (b *bareConn) SetReadDeadline(time.Time) error  { return nil }
func (b *bareConn) SetWriteDeadline(time.Time) error { return nil }

// fakeNet makes the counted fakes.
type fakeNet struct{ fail error }

func (n *fakeNet) Listen(network, address string) (net.Listener, error) {
	if n.fail != nil {
		return nil, n.fail
	}
	return &countedLn{
		la:     &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)},
		queued: []*countedConn{{ra: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 4444}}},
	}, nil
}

func (n *fakeNet) Dial(network, address string) (net.Conn, error) {
	if n.fail != nil {
		return nil, n.fail
	}
	return &countedConn{ra: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 5432}}, nil
}

func (n *fakeNet) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return n.Dial(network, address)
}

func (n *fakeNet) ListenPacket(network, address string) (net.PacketConn, error) {
	if n.fail != nil {
		return nil, n.fail
	}
	return &countedPC{la: &net.UDPAddr{}, ua: &net.UDPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 53}}, nil
}
