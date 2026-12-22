package dsttest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/sim"
)

// The resource differential: a user disk and a user network, written in
// the test, where every method yields (takes a scheduler step at its
// entry, the pattern blobfs's enter() writes), and a workload that
// touches every method the tracking wrappers wrap. With faults on, over
// twenty seeds, the run's error, fingerprint, steps and simulated time
// must come out identical with tracking off and on: tracking that made
// a device call the user never made, dropped one, or reordered one
// shows up as a different schedule.

// yieldDisk is the differential's disk: an in-memory tree with none of
// the built-in disk's code. Every method a simulated caller reaches
// yields at its entry. One host uses it and the scheduler runs one
// goroutine at a time, so its maps need no locking of their own. It
// keeps its contents across restarts, as RootDisk promises.
type yieldDisk struct {
	env   sim.Env
	files map[string]*yobj
	dirs  map[string]bool
	temp  int
}

type yobj struct{ data []byte }

func newYieldDisk(env sim.Env) *yieldDisk {
	return &yieldDisk{env: env, files: map[string]*yobj{}, dirs: map[string]bool{".": true}}
}

func (d *yieldDisk) enter() { d.env.World().Gosched() }

// yclean resolves a name to a tree key: clean, relative, no "..", not
// the root.
func yclean(op, name string) (string, error) {
	c := path.Clean(name)
	if c == "." || !fs.ValidPath(c) {
		return "", &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	return c, nil
}

func (d *yieldDisk) hasParents(c string) bool {
	for dir := path.Dir(c); dir != "." && dir != "/"; dir = path.Dir(dir) {
		if !d.dirs[dir] {
			return false
		}
	}
	return true
}

func (d *yieldDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	d.enter()
	c, err := yclean("open", name)
	if err != nil {
		return nil, err
	}
	if d.dirs[c] {
		return nil, &fs.PathError{Op: "open", Path: name, Err: syscall.EISDIR}
	}
	obj, ok := d.files[c]
	if !ok {
		if flag&os.O_CREATE == 0 || !d.hasParents(c) {
			return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
		}
		obj = &yobj{}
		d.files[c] = obj
	}
	if flag&os.O_TRUNC != 0 {
		obj.data = nil
	}
	return &yfile{d: d, name: c, obj: obj}, nil
}

func (d *yieldDisk) Mkdir(name string, perm fs.FileMode) error {
	d.enter()
	c, err := yclean("mkdir", name)
	if err != nil {
		return err
	}
	if d.dirs[c] {
		return &fs.PathError{Op: "mkdir", Path: name, Err: syscall.EEXIST}
	}
	if !d.hasParents(c) {
		return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrNotExist}
	}
	d.dirs[c] = true
	return nil
}

func (d *yieldDisk) MkdirAll(name string, perm fs.FileMode) error {
	d.enter()
	c, err := yclean("mkdirall", name)
	if err != nil {
		return err
	}
	if d.dirs[c] {
		return nil
	}
	for dir := path.Dir(c); !d.dirs[dir] && dir != "." && dir != "/"; dir = path.Dir(dir) {
		d.dirs[dir] = true
	}
	d.dirs[c] = true
	return nil
}

func (d *yieldDisk) Remove(name string) error {
	d.enter()
	c, err := yclean("remove", name)
	if err != nil {
		return err
	}
	if obj := d.files[c]; obj != nil {
		delete(d.files, c)
		return nil
	}
	if d.dirs[c] {
		for f := range d.files {
			if strings.HasPrefix(f, c+"/") {
				return &fs.PathError{Op: "remove", Path: name, Err: syscall.ENOTEMPTY}
			}
		}
		delete(d.dirs, c)
		return nil
	}
	return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
}

func (d *yieldDisk) RemoveAll(name string) error {
	d.enter()
	c, err := yclean("removeall", name)
	if err != nil {
		return err
	}
	delete(d.files, c)
	delete(d.dirs, c)
	for f := range d.files {
		if strings.HasPrefix(f, c+"/") {
			delete(d.files, f)
		}
	}
	for dir := range d.dirs {
		if strings.HasPrefix(dir, c+"/") {
			delete(d.dirs, dir)
		}
	}
	return nil
}

func (d *yieldDisk) Rename(oldpath, newpath string) error {
	d.enter()
	o, err := yclean("rename", oldpath)
	if err != nil {
		return err
	}
	n, err := yclean("rename", newpath)
	if err != nil {
		return err
	}
	if obj := d.files[o]; obj != nil {
		if _, ok := d.files[n]; ok {
			return &fs.PathError{Op: "rename", Path: newpath, Err: syscall.EEXIST}
		}
		if !d.hasParents(n) {
			return &fs.PathError{Op: "rename", Path: newpath, Err: fs.ErrNotExist}
		}
		delete(d.files, o)
		d.files[n] = obj
		return nil
	}
	if d.dirs[o] {
		if !d.dirs[n] {
			if !d.hasParents(n) {
				return &fs.PathError{Op: "rename", Path: newpath, Err: fs.ErrNotExist}
			}
			d.dirs[n] = true
			delete(d.dirs, o)
			for f := range d.files {
				if strings.HasPrefix(f, o+"/") {
					d.files[n+f[len(o):]] = d.files[f]
					delete(d.files, f)
				}
			}
			for dir := range d.dirs {
				if strings.HasPrefix(dir, o+"/") {
					d.dirs[n+dir[len(o):]] = true
					delete(d.dirs, dir)
				}
			}
			return nil
		}
		return &fs.PathError{Op: "rename", Path: newpath, Err: syscall.EEXIST}
	}
	return &fs.PathError{Op: "rename", Path: oldpath, Err: fs.ErrNotExist}
}

func (d *yieldDisk) Stat(name string) (fs.FileInfo, error) {
	d.enter()
	c, err := yclean("stat", name)
	if name == "." || name == "" {
		c = "."
	}
	if err != nil && c != "." {
		return nil, err
	}
	if d.dirs[c] {
		return yinfo{name: path.Base(c), isDir: true}, nil
	}
	if obj := d.files[c]; obj != nil {
		return yinfo{name: path.Base(c), size: int64(len(obj.data))}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
}

func (d *yieldDisk) ReadDir(name string) ([]fs.DirEntry, error) {
	d.enter()
	c, err := yclean("readdir", name)
	if err != nil {
		// The root lists too.
		if name != "." && name != "" {
			return nil, err
		}
		c = "."
	}
	if !d.dirs[c] {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: syscall.ENOTDIR}
	}
	prefix := c + "/"
	if c == "." {
		prefix = ""
	}
	var ents []fs.DirEntry
	for f := range d.files {
		if rest, ok := strings.CutPrefix(f, prefix); ok && !strings.Contains(rest, "/") {
			ents = append(ents, yentry{yinfo{name: rest, size: int64(len(d.files[f].data))}})
		}
	}
	for dir := range d.dirs {
		if dir == "." {
			continue
		}
		if rest, ok := strings.CutPrefix(dir, prefix); ok && !strings.Contains(rest, "/") {
			ents = append(ents, yentry{yinfo{name: rest, isDir: true}})
		}
	}
	slices.SortFunc(ents, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return ents, nil
}

func (d *yieldDisk) Chmod(name string, mode fs.FileMode) error {
	d.enter()
	if _, err := yclean("chmod", name); err != nil {
		return err
	}
	return nil
}

func (d *yieldDisk) MkdirTemp(dir, pattern string) (string, error) {
	d.enter()
	d.temp++
	name := "tmptemp-" + strconv.Itoa(d.temp)
	if dir != "" {
		if !d.dirs[path.Clean(dir)] {
			return "", &fs.PathError{Op: "mkdirtemp", Path: dir, Err: fs.ErrNotExist}
		}
		name = path.Clean(dir) + "/" + name
	}
	d.dirs[name] = true
	return name, nil
}

func (d *yieldDisk) CreateTemp(dir, pattern string) (dst.File, error) {
	d.enter()
	d.temp++
	c := "createtemp-" + strconv.Itoa(d.temp)
	if dir != "" {
		if !d.dirs[path.Clean(dir)] {
			return nil, &fs.PathError{Op: "createtemp", Path: dir, Err: fs.ErrNotExist}
		}
		c = path.Clean(dir) + "/" + c
	}
	obj := &yobj{}
	d.files[c] = obj
	return &yfile{d: d, name: c, obj: obj}, nil
}

// Crash and ProcessGone are the runner's, not a simulated caller's:
// they don't yield (the pattern hubnet's Crash writes). The disk keeps
// its contents across restarts, as RootDisk promises, so a crash loses
// nothing here.
func (d *yieldDisk) Crash()             {}
func (d *yieldDisk) ProcessGone(string) {}
func (d *yieldDisk) StopFaults()        {}
func (d *yieldDisk) Release()           {}

var (
	_ device.Disk   = (*yieldDisk)(nil)
	_ dst.TempMaker = (*yieldDisk)(nil)
	_ interface {
		Chmod(name string, mode fs.FileMode) error
	} = (*yieldDisk)(nil)
)

// yfile is a yieldDisk's open file.
type yfile struct {
	d      *yieldDisk
	name   string
	obj    *yobj
	off    int64
	closed bool
}

func (f *yfile) enter() { f.d.enter() }

func (f *yfile) Read(p []byte) (int, error) {
	f.enter()
	if f.closed {
		return 0, fs.ErrClosed
	}
	if f.off >= int64(len(f.obj.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.obj.data[f.off:])
	f.off += int64(n)
	return n, nil
}

func (f *yfile) Write(p []byte) (int, error) {
	f.enter()
	if f.closed {
		return 0, fs.ErrClosed
	}
	if f.off > int64(len(f.obj.data)) {
		f.obj.data = append(f.obj.data, make([]byte, f.off-int64(len(f.obj.data)))...)
	}
	n := copy(f.obj.data[f.off:], p)
	f.obj.data = append(f.obj.data[:f.off+int64(n)], p[n:]...)
	f.off += int64(n)
	return n, nil
}

func (f *yfile) ReadAt(p []byte, off int64) (int, error) {
	f.enter()
	if f.closed {
		return 0, fs.ErrClosed
	}
	if off < 0 || off >= int64(len(f.obj.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.obj.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *yfile) WriteAt(p []byte, off int64) (int, error) {
	f.enter()
	if f.closed {
		return 0, fs.ErrClosed
	}
	if off < 0 {
		return 0, &fs.PathError{Op: "writeat", Path: f.name, Err: fs.ErrInvalid}
	}
	if off > int64(len(f.obj.data)) {
		f.obj.data = append(f.obj.data, make([]byte, off-int64(len(f.obj.data)))...)
	}
	n := copy(f.obj.data[off:], p)
	f.obj.data = append(f.obj.data[:off+int64(n)], p[n:]...)
	return n, nil
}

func (f *yfile) Seek(off int64, whence int) (int64, error) {
	f.enter()
	if f.closed {
		return 0, fs.ErrClosed
	}
	var base int64
	switch whence {
	case io.SeekStart:
		base = 0
	case io.SeekCurrent:
		base = f.off
	case io.SeekEnd:
		base = int64(len(f.obj.data))
	default:
		return 0, fs.ErrInvalid
	}
	if base+off < 0 {
		return f.off, fs.ErrInvalid
	}
	f.off = base + off
	return f.off, nil
}

func (f *yfile) Close() error {
	f.enter()
	if f.closed {
		return fs.ErrClosed
	}
	f.closed = true
	return nil
}

func (f *yfile) Name() string { return f.name }

func (f *yfile) Stat() (fs.FileInfo, error) {
	f.enter()
	if f.closed {
		return nil, fs.ErrClosed
	}
	return yinfo{name: path.Base(f.name), size: int64(len(f.obj.data))}, nil
}

func (f *yfile) Sync() error {
	f.enter()
	if f.closed {
		return fs.ErrClosed
	}
	return nil
}

func (f *yfile) Truncate(size int64) error {
	f.enter()
	if f.closed {
		return fs.ErrClosed
	}
	if size < 0 {
		return fs.ErrInvalid
	}
	if size <= int64(len(f.obj.data)) {
		f.obj.data = f.obj.data[:size]
	} else {
		f.obj.data = append(f.obj.data, make([]byte, size-int64(len(f.obj.data)))...)
	}
	return nil
}

func (f *yfile) ReadDir(int) ([]fs.DirEntry, error) {
	f.enter()
	return nil, &fs.PathError{Op: "readdir", Path: f.name, Err: syscall.ENOTDIR}
}

// The io optionals a file of the user's may have: io.Copy asserts them
// directly, so the tracking wrapper must expose exactly what this has.
func (f *yfile) ReadFrom(r io.Reader) (int64, error) {
	f.enter()
	if f.closed {
		return 0, fs.ErrClosed
	}
	buf := make([]byte, 512)
	var total int64
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if f.off > int64(len(f.obj.data)) {
				f.obj.data = append(f.obj.data, make([]byte, f.off-int64(len(f.obj.data)))...)
			}
			m := copy(f.obj.data[f.off:], buf[:n])
			f.obj.data = append(f.obj.data[:f.off+int64(m)], buf[m:]...)
			f.off += int64(m)
			total += int64(n)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = nil
			}
			return total, err
		}
	}
}

func (f *yfile) WriteTo(w io.Writer) (int64, error) {
	f.enter()
	if f.closed {
		return 0, fs.ErrClosed
	}
	if f.off < 0 || f.off > int64(len(f.obj.data)) {
		return 0, fs.ErrInvalid
	}
	n, err := w.Write(f.obj.data[f.off:])
	if n < 0 {
		n = 0
	}
	return int64(n), err
}

func (f *yfile) WriteString(s string) (int, error) {
	f.enter()
	if f.closed {
		return 0, fs.ErrClosed
	}
	f.obj.data = append(f.obj.data, s...)
	f.off += int64(len(s))
	return len(s), nil
}

// The kit-only optionals (dst.As reaches them through the wrapper).
func (f *yfile) Fdatasync() error { f.enter(); return nil }
func (f *yfile) Preallocate(off, n int64) error {
	f.enter()
	return nil
}
func (f *yfile) MmapRead() ([]byte, func() error, error) {
	f.enter()
	if f.closed {
		return nil, nil, fs.ErrClosed
	}
	return append([]byte(nil), f.obj.data...), func() error { return nil }, nil
}
func (f *yfile) Chmod(fs.FileMode) error { f.enter(); return nil }
func (f *yfile) Readdirnames(int) ([]string, error) {
	f.enter()
	return nil, &fs.PathError{Op: "readdirnames", Path: f.name, Err: syscall.ENOTDIR}
}
func (f *yfile) Readdir(int) ([]fs.FileInfo, error) {
	f.enter()
	return nil, &fs.PathError{Op: "readdir", Path: f.name, Err: syscall.ENOTDIR}
}

var _ dst.File = (*yfile)(nil)

type yinfo struct {
	name  string
	size  int64
	isDir bool
}

func (i yinfo) Name() string { return i.name }
func (i yinfo) Size() int64  { return i.size }
func (i yinfo) Mode() fs.FileMode {
	if i.isDir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}
func (i yinfo) ModTime() time.Time { return time.Time{} }
func (i yinfo) IsDir() bool        { return i.isDir }
func (i yinfo) Sys() any           { return nil }

type yentry struct{ i yinfo }

func (e yentry) Name() string               { return e.i.name }
func (e yentry) IsDir() bool                { return e.i.isDir }
func (e yentry) Type() fs.FileMode          { return e.i.Mode().Type() }
func (e yentry) Info() (fs.FileInfo, error) { return e.i, nil }

// yieldNet is the differential's network: one fabric, every host
// attached at its boots, every method a simulated caller reaches
// yielding at its entry. Delivery is direct (a write lands in the
// peer's buffer and wakes it); there is no latency to model, and the
// point is the schedule a yielding method makes visible, not the wire.
type yieldNet struct {
	env      sim.Env
	hosts    map[string]*yhost
	attaches int // host boots, for the test's vacuity guard
}

func newYieldNet(env sim.Env) *yieldNet {
	return &yieldNet{env: env, hosts: map[string]*yhost{}}
}

func (n *yieldNet) Attach(h sim.Host) device.HostNet {
	n.attaches++
	x := &yhost{n: n, h: h, name: h.Name(), listeners: map[string]*ylistener{}, packets: map[int]*ypacket{}}
	n.hosts[h.Name()] = x
	return x
}

func (n *yieldNet) Block(from, to string) {}
func (n *yieldNet) Heal()                 {}
func (n *yieldNet) StopFaults()           {}
func (n *yieldNet) Release()              {}

var _ device.Network = (*yieldNet)(nil)

// yport resolves a workload address ("tcp", "localhost:7777") to a port
// on this host: the host part must be empty, localhost, the wildcard,
// or this host's name (a single host's fabric).
func yport(network, address, host string) (int, error) {
	if network != "tcp" && network != "udp" {
		return 0, fmt.Errorf("yieldnet: no %s networks", network)
	}
	hname, ps, err := net.SplitHostPort(address)
	if err != nil {
		return 0, err
	}
	port, err := strconv.Atoi(ps)
	if err != nil {
		return 0, err
	}
	switch hname {
	case "", "localhost", "0.0.0.0", "::1", host:
		return port, nil
	default:
		return 0, fmt.Errorf("yieldnet: %s is not this host", hname)
	}
}

type yhost struct {
	n         *yieldNet
	h         sim.Host
	name      string
	listeners map[string]*ylistener
	packets   map[int]*ypacket
	conns     []*yend
}

func (x *yhost) enter() { x.h.World().Gosched() }

// owner is the process the current caller belongs to, for
// ProcessGone's sake (hubnet's owner(), the pattern a device of one's
// own writes).
func (x *yhost) owner() string {
	if c := x.n.env.Caller(); c == x.name || strings.HasPrefix(c, x.name+"/") {
		return c
	}
	return x.name
}

func (x *yhost) Listen(network, address string) (net.Listener, error) {
	x.enter()
	port, err := yport(network, address, x.name)
	if err != nil {
		return nil, err
	}
	key := net.JoinHostPort(x.name, strconv.Itoa(port))
	if _, busy := x.listeners[key]; busy {
		return nil, &net.OpError{Op: "listen", Net: network, Err: syscall.EADDRINUSE}
	}
	l := &ylistener{x: x, key: key, port: port, owner: x.owner(), cond: dst.NewCond(sim.NoLock{})}
	x.listeners[key] = l
	return l, nil
}

func (x *yhost) Dial(network, address string) (net.Conn, error) {
	x.enter()
	port, err := yport(network, address, x.name)
	if err != nil {
		return nil, err
	}
	key := net.JoinHostPort(x.name, strconv.Itoa(port))
	l := x.listeners[key]
	if l == nil || l.closed {
		return nil, &net.OpError{Op: "dial", Net: network, Err: syscall.ECONNREFUSED}
	}
	a := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}
	dialer, accepted := newYconn(x, a, a, x.owner())
	l.queue = append(l.queue, accepted)
	l.cond.Broadcast()
	return dialer, nil
}

func (x *yhost) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return x.Dial(network, address)
}

func (x *yhost) ListenPacket(network, address string) (net.PacketConn, error) {
	x.enter()
	port, err := yport(network, address, x.name)
	if err != nil {
		return nil, err
	}
	if _, busy := x.packets[port]; busy {
		return nil, &net.OpError{Op: "listen", Net: network, Err: syscall.EADDRINUSE}
	}
	p := &ypacket{x: x, port: port, owner: x.owner(), cond: dst.NewCond(sim.NoLock{})}
	x.packets[port] = p
	return p, nil
}

// Crash and ProcessGone are the runner's: they don't yield.
func (x *yhost) Crash() {
	for _, c := range x.conns {
		c.reset()
	}
	for _, key := range slices.Sorted(maps.Keys(x.listeners)) {
		x.listeners[key].shutdown()
	}
	for _, port := range slices.Sorted(maps.Keys(x.packets)) {
		x.packets[port].shutdown()
	}
}

func (x *yhost) ProcessGone(p string) {
	gone := func(owner string) bool { return owner == p || strings.HasPrefix(owner, p+"/") }
	for _, c := range x.conns {
		if gone(c.owner) {
			c.reset()
		}
	}
	for _, key := range slices.Sorted(maps.Keys(x.listeners)) {
		if l := x.listeners[key]; gone(l.owner) {
			l.shutdown()
			delete(x.listeners, key)
		}
	}
	for _, port := range slices.Sorted(maps.Keys(x.packets)) {
		if pk := x.packets[port]; gone(pk.owner) {
			pk.shutdown()
			delete(x.packets, port)
		}
	}
}

func (x *yhost) StopFaults() {}

var _ device.HostNet = (*yhost)(nil)

type ylistener struct {
	x      *yhost
	key    string
	port   int
	owner  string
	queue  []*yend
	closed bool
	cond   *dst.Cond
}

func (l *ylistener) Accept() (net.Conn, error) {
	l.x.enter()
	for {
		if l.closed {
			return nil, &net.OpError{Op: "accept", Net: "tcp", Addr: l.Addr(), Err: net.ErrClosed}
		}
		if len(l.queue) > 0 {
			c := l.queue[0]
			l.queue = l.queue[1:]
			return c, nil
		}
		l.cond.WaitAs("accept on " + l.key)
	}
}

func (l *ylistener) Addr() net.Addr {
	l.x.enter()
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: l.port}
}

func (l *ylistener) Close() error {
	l.x.enter()
	if l.closed {
		return &net.OpError{Op: "close", Net: "tcp", Addr: l.Addr(), Err: net.ErrClosed}
	}
	l.shutdown()
	return nil
}

func (l *ylistener) shutdown() {
	l.closed = true
	for _, c := range l.queue {
		c.reset()
	}
	l.queue = nil
	l.cond.Broadcast()
}

func (l *ylistener) SetDeadline(time.Time) error { l.x.enter(); return nil }

var _ net.Listener = (*ylistener)(nil)

// yend is one end of a connection: what Dial and Accept hand out are a
// pair. Every method yields, RemoteAddr and LocalAddr included: a
// wrapper that asked an accepted conn where its peer is would shift the
// schedule, and this is where that shows.
type yend struct {
	x      *yhost
	owner  string
	local  net.Addr
	remote net.Addr
	peer   *yend
	in     []byte
	eof    bool
	err    error
	closed bool
	wshut  bool
	rshut  bool
	cond   *dst.Cond
}

func newYconn(x *yhost, local, remote net.Addr, owner string) (*yend, *yend) {
	a := &yend{x: x, owner: owner, local: local, remote: remote, cond: dst.NewCond(sim.NoLock{})}
	b := &yend{x: x, owner: owner, local: remote, remote: local, cond: dst.NewCond(sim.NoLock{})}
	a.peer, b.peer = b, a
	x.conns = append(x.conns, a, b)
	return a, b
}

func (c *yend) enter() { c.x.enter() }

func (c *yend) opErr(op string, err error) error {
	return &net.OpError{Op: op, Net: "tcp", Err: err}
}

func (c *yend) reset() {
	if c.err == nil && !c.closed {
		c.err = syscall.ECONNRESET
		c.cond.Broadcast()
	}
}

func (c *yend) Read(p []byte) (int, error) {
	c.enter()
	for {
		if c.err != nil {
			return 0, c.opErr("read", c.err)
		}
		if c.closed {
			return 0, c.opErr("read", net.ErrClosed)
		}
		if len(c.in) > 0 {
			n := copy(p, c.in)
			if n == len(c.in) {
				c.in = nil
			} else {
				c.in = c.in[n:]
			}
			return n, nil
		}
		if c.eof || c.rshut {
			return 0, io.EOF
		}
		c.cond.WaitAs("read on " + c.local.String())
	}
}

func (c *yend) Write(p []byte) (int, error) {
	c.enter()
	if c.err != nil {
		return 0, c.opErr("write", c.err)
	}
	if c.closed || c.wshut {
		return 0, c.opErr("write", net.ErrClosed)
	}
	peer := c.peer
	if peer.err != nil {
		return 0, c.opErr("write", peer.err)
	}
	if peer.closed {
		return 0, c.opErr("write", syscall.EPIPE)
	}
	peer.in = append(peer.in, p...)
	peer.cond.Broadcast()
	return len(p), nil
}

func (c *yend) Close() error {
	c.enter()
	if c.closed {
		return c.opErr("close", net.ErrClosed)
	}
	c.closed = true
	c.peer.err = syscall.ECONNRESET
	c.peer.cond.Broadcast()
	c.cond.Broadcast()
	return nil
}

// CloseWrite leaves the peer reading what arrived and then EOF.
func (c *yend) CloseWrite() error {
	c.enter()
	if c.closed || c.wshut {
		return c.opErr("close-write", net.ErrClosed)
	}
	if c.peer.err != nil {
		return c.opErr("close-write", c.peer.err)
	}
	c.wshut = true
	c.peer.eof = true
	c.peer.cond.Broadcast()
	return nil
}

// CloseRead shuts the reading side: reads return EOF, as dst.CloseRead
// documents.
func (c *yend) CloseRead() error {
	c.enter()
	if c.closed || c.rshut {
		return c.opErr("close-read", net.ErrClosed)
	}
	c.rshut = true
	return nil
}

func (c *yend) LocalAddr() net.Addr  { c.enter(); return c.local }
func (c *yend) RemoteAddr() net.Addr { c.enter(); return c.remote }

func (c *yend) SetDeadline(time.Time) error      { c.enter(); return nil }
func (c *yend) SetReadDeadline(time.Time) error  { c.enter(); return nil }
func (c *yend) SetWriteDeadline(time.Time) error { c.enter(); return nil }

// ReadFrom delivers what it reads to the peer, as a socket's does.
func (c *yend) ReadFrom(r io.Reader) (int64, error) {
	c.enter()
	peer := c.peer
	if c.closed || c.wshut || peer.err != nil || peer.closed {
		return 0, c.opErr("read-from", net.ErrClosed)
	}
	buf := make([]byte, 512)
	var total int64
	for {
		n, err := r.Read(buf)
		if n > 0 {
			peer.in = append(peer.in, buf[:n]...)
			peer.cond.Broadcast()
			total += int64(n)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = nil
			}
			return total, err
		}
	}
}

// WriteTo drains what arrived, then EOF ends it.
func (c *yend) WriteTo(w io.Writer) (int64, error) {
	c.enter()
	var total int64
	for {
		if len(c.in) > 0 {
			n, err := w.Write(c.in)
			if n > 0 {
				c.in = c.in[n:]
				total += int64(n)
			}
			if err != nil {
				return total, err
			}
			continue
		}
		if c.eof || c.err != nil || c.closed {
			return total, nil
		}
		c.cond.WaitAs("write-to drain")
	}
}

func (c *yend) WriteString(s string) (int, error) {
	c.enter()
	if c.err != nil {
		return 0, c.opErr("write", c.err)
	}
	if c.closed || c.wshut {
		return 0, c.opErr("write", net.ErrClosed)
	}
	peer := c.peer
	if peer.err != nil {
		return 0, c.opErr("write", peer.err)
	}
	if peer.closed {
		return 0, c.opErr("write", syscall.EPIPE)
	}
	peer.in = append(peer.in, s...)
	peer.cond.Broadcast()
	return len(s), nil
}

// The socket options, no-ops: the point is that the net.go helpers
// reach them, and that they are part of the conn's interface set (the
// variant's mask).
func (c *yend) SetLinger(int) error                          { c.enter(); return nil }
func (c *yend) SetNoDelay(bool) error                        { c.enter(); return nil }
func (c *yend) SetKeepAlive(bool) error                      { c.enter(); return nil }
func (c *yend) SetKeepAlivePeriod(time.Duration) error       { c.enter(); return nil }
func (c *yend) SetKeepAliveConfig(net.KeepAliveConfig) error { c.enter(); return nil }
func (c *yend) SetReadBuffer(int) error                      { c.enter(); return nil }
func (c *yend) SetWriteBuffer(int) error                     { c.enter(); return nil }

var (
	_ net.Conn                        = (*yend)(nil)
	_ interface{ CloseWrite() error } = (*yend)(nil)
	_ interface{ CloseRead() error }  = (*yend)(nil)
	_ io.ReaderFrom                   = (*yend)(nil)
	_ io.WriterTo                     = (*yend)(nil)
	_ io.StringWriter                 = (*yend)(nil)
)

type ypacket struct {
	x      *yhost
	port   int
	owner  string
	queue  []ygram
	closed bool
	cond   *dst.Cond
}

type ygram struct {
	data []byte
	from *net.UDPAddr
}

func (p *ypacket) addr() *net.UDPAddr {
	return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p.port}
}

func (p *ypacket) ReadFrom(b []byte) (int, net.Addr, error) {
	p.x.enter()
	for {
		if p.closed {
			return 0, nil, &net.OpError{Op: "read", Net: "udp", Err: net.ErrClosed}
		}
		if len(p.queue) > 0 {
			g := p.queue[0]
			p.queue = p.queue[1:]
			return copy(b, g.data), g.from, nil
		}
		p.cond.WaitAs("read udp on " + p.addr().String())
	}
}

func (p *ypacket) WriteTo(b []byte, addr net.Addr) (int, error) {
	p.x.enter()
	if p.closed {
		return 0, &net.OpError{Op: "write", Net: "udp", Err: net.ErrClosed}
	}
	port, ok := yudpPort(addr)
	if !ok {
		return 0, fmt.Errorf("yieldnet: not a UDP address: %v", addr)
	}
	if target := p.x.packets[port]; target != nil && !target.closed {
		target.queue = append(target.queue, ygram{data: slices.Clone(b), from: p.addr()})
		target.cond.Broadcast()
	}
	return len(b), nil // a port nothing listens on drops, as it would for real
}

func yudpPort(addr net.Addr) (int, bool) {
	if ua, ok := addr.(*net.UDPAddr); ok {
		return ua.Port, true
	}
	_, ps, err := net.SplitHostPort(addr.String())
	if err != nil {
		return 0, false
	}
	port, err := strconv.Atoi(ps)
	return port, err == nil
}

func (p *ypacket) LocalAddr() net.Addr { p.x.enter(); return p.addr() }

func (p *ypacket) Close() error {
	p.x.enter()
	if p.closed {
		return &net.OpError{Op: "close", Net: "udp", Err: net.ErrClosed}
	}
	p.closed = true
	p.cond.Broadcast()
	return nil
}

func (p *ypacket) shutdown() {
	p.closed = true
	p.cond.Broadcast()
}

func (p *ypacket) SetReadBuffer(int) error  { p.x.enter(); return nil }
func (p *ypacket) SetWriteBuffer(int) error { p.x.enter(); return nil }

func (p *ypacket) SetDeadline(time.Time) error      { p.x.enter(); return nil }
func (p *ypacket) SetReadDeadline(time.Time) error  { p.x.enter(); return nil }
func (p *ypacket) SetWriteDeadline(time.Time) error { p.x.enter(); return nil }

var _ net.PacketConn = (*ypacket)(nil)

// diffRounds is the workload's length: each round sleeps 50ms, so an
// incarnation outlives the first two terminations of the fault phase
// (every 700ms) and the registry sees the churn of restarts.
const diffRounds = 24

// diffWork is the differential's workload: two goroutines that
// ping-pong through channels under a mutex, the first touching every
// method the tracking wrappers wrap on the user disk and network --
// files and their optionals, DirFS with fs.ReadFile and fs.WalkDir,
// temp files, listeners, conns with every optional interface, UDP, and
// the net.go and fscaps.go helpers -- each round, tolerating the
// device's errors (a termination takes the round's handles with it),
// and checking the registry mid-run for the handles a run with tracking
// on must hold open.
func diffWork(h *Harness, w *dst.World) {
	var mu dst.Mutex
	rounds := 0
	ping := dst.MakeChan[bool](w, 0)
	pong := dst.MakeChan[bool](w, 0)
	w.Go(func() {
		for range diffRounds {
			w.Sleep(50 * time.Millisecond) // sim time moves: the fault phase's clock
			diffDiskRound(h, w, &mu, &rounds)
			diffNetRound(h, w)
			ping.Send(true)
			pong.Recv()
		}
	})
	w.Go(func() {
		for range diffRounds {
			ping.Recv()
			mu.Lock()
			rounds++
			mu.Unlock()
			pong.Send(true)
		}
	})
}

// diffCheckOpen checks the registry -- when the run has one -- holds an
// open entry of the kind for the name the user asked for: a handle the
// run opens must be visible while it is open, however tracking gets it.
func diffCheckOpen(h *Harness, kind, name string) {
	r := h.sim.Resources()
	if r == nil {
		return // tracking off: nothing to check
	}
	for _, e := range r.OpenEntries() {
		if e.Kind == kind && e.Name == name {
			return
		}
	}
	h.Failf("the registry holds no open %s named %q", kind, name)
}

// ywrite writes a whole file in one go, tolerating nothing (the caller
// decides what a failure means).
func ywrite(fsys dst.FS, name string, data []byte) error {
	f, err := fsys.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func diffDiskRound(h *Harness, w *dst.World, mu *dst.Mutex, rounds *int) {
	fsys := w.FS()
	if err := fsys.MkdirAll("data", 0o755); err != nil {
		return // the disk is gone under us; a later round tries again
	}
	if err := ywrite(fsys, "data/b.log", []byte("beta")); err != nil {
		return
	}
	if err := ywrite(fsys, "data/hold.txt", []byte("held")); err != nil {
		return
	}

	// DirFS: the subtree's opens come back through the wrapper, so the
	// registry sees them while they are open. Dropping the wrapper's
	// DirFS fails this check mid-run, in the on run only.
	sub := dst.DirFS(fsys, "data")
	hf, err := sub.Open("hold.txt")
	if err != nil {
		h.Failf("dirfs open: %v", err)
		return
	}
	diffCheckOpen(h, resourcetrack.KindFile, "data/hold.txt")
	if err := hf.Close(); err != nil {
		h.Failf("dirfs close: %v", err)
	}
	if data, err := fs.ReadFile(sub, "b.log"); err != nil || string(data) != "beta" {
		h.Failf("dirfs ReadFile: %q, %v", data, err)
	}
	var walked int
	if err := fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			walked++
		}
		return nil
	}); err != nil {
		h.Failf("dirfs WalkDir: %v", err)
	} else if walked < 2 {
		h.Failf("dirfs WalkDir saw %d files, want b.log and hold.txt at least", walked)
	}

	// The temp makers: MkdirTemp registers nothing (a directory is not
	// a handle); CreateTemp registers under the user's arguments.
	if mk, ok := dst.As[dst.TempMaker](fsys); !ok {
		h.Failf("the disk is not a TempMaker")
	} else {
		if _, err := mk.MkdirTemp("", "tmp*"); err != nil {
			h.Failf("MkdirTemp: %v", err)
		}
		tf, err := mk.CreateTemp("data", "*.log")
		if err != nil {
			h.Failf("CreateTemp: %v", err)
		} else {
			diffCheckOpen(h, resourcetrack.KindFile, "data/*.log")
			if _, err := tf.Write([]byte("temp")); err != nil {
				h.Failf("temp write: %v", err)
			}
			if err := tf.Close(); err != nil {
				h.Failf("temp close: %v", err)
			}
		}
	}

	// The file's own methods and capabilities.
	f, err := fsys.OpenFile("data/hold.txt", os.O_RDWR, 0o644)
	if err != nil {
		h.Failf("open hold: %v", err)
		return
	}
	if err := dst.Fdatasync(f); err != nil {
		h.Failf("Fdatasync: %v", err)
	}
	if err := dst.Preallocate(f, 0, 64); err != nil {
		h.Failf("Preallocate: %v", err)
	}
	if data, unmap, err := dst.MmapRead(f); err != nil {
		h.Failf("MmapRead: %v", err)
	} else {
		if string(data) != "held" {
			h.Failf("MmapRead read %q, want held", data)
		}
		if err := unmap(); err != nil {
			h.Failf("unmap: %v", err)
		}
	}
	if _, err := f.WriteAt([]byte("B"), 5); err != nil {
		h.Failf("WriteAt: %v", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		h.Failf("Seek: %v", err)
	}
	if _, err := f.Read(make([]byte, 4)); err != nil {
		h.Failf("Read: %v", err)
	}
	if err := f.Truncate(4); err != nil {
		h.Failf("Truncate: %v", err)
	}
	if err := dst.FileChmod(f, 0o600); err != nil {
		h.Failf("FileChmod: %v", err)
	}
	if _, err := dst.Readdirnames(f, -1); err == nil {
		h.Failf("Readdirnames on a file succeeded")
	}
	if fi, err := f.Stat(); err != nil || fi.Size() != 4 {
		h.Failf("Stat: size %v, %v", fi, err)
	}
	if err := f.Sync(); err != nil {
		h.Failf("Sync: %v", err)
	}
	if err := f.Close(); err != nil {
		h.Failf("close hold: %v", err)
	}
	if err := dst.Chmod(fsys, "data/hold.txt", 0o600); err != nil {
		h.Failf("Chmod: %v", err)
	}

	// The directory's methods.
	ents, err := fsys.ReadDir("data")
	if err != nil {
		h.Failf("ReadDir: %v", err)
	} else {
		names := make([]string, 0, len(ents))
		for _, e := range ents {
			names = append(names, e.Name())
		}
		if !slices.Contains(names, "b.log") {
			h.Failf("ReadDir(data) = %v, want b.log among them", names)
		}
	}
	if err := fsys.Rename("data/b.log", "data/b2.log"); err != nil {
		h.Failf("Rename: %v", err)
	} else if err := fsys.Rename("data/b2.log", "data/b.log"); err != nil {
		h.Failf("Rename back: %v", err)
	}
	if err := ywrite(fsys, "data/junk", []byte("x")); err != nil {
		h.Failf("junk: %v", err)
	} else {
		if err := fsys.Remove("data/junk"); err != nil {
			h.Failf("Remove: %v", err)
		}
		if err := fsys.Remove("data/junk"); err == nil {
			h.Failf("Remove of a missing file succeeded")
		}
		if err := fsys.RemoveAll("data/nope"); err != nil {
			h.Failf("RemoveAll: %v", err)
		}
	}
	if fi, err := fsys.Stat("data/b.log"); err != nil || fi.Size() != 4 {
		h.Failf("Stat: size %v, %v", fi, err)
	}

	// The ledger the ping-pong's mutex guards: a critical section with
	// a body, so the interleaving is observable.
	mu.Lock()
	*rounds++
	mu.Unlock()
}

// ysink is a plain writer: io.Copy over it takes the source's WriteTo,
// the slow path a WriterTo-bearing destination would skip.
type ysink struct{}

func (ysink) Write(p []byte) (int, error) { return len(p), nil }

func diffNetRound(h *Harness, w *dst.World) {
	netw := w.Net()
	var closers []io.Closer
	defer func() {
		for _, c := range closers {
			c.Close()
		}
	}()

	// A listener, a dialer and an accepted conn: the entry names come
	// from the user's arguments and the accept's ordinal, never a
	// device call.
	ln, err := netw.Listen("tcp", "localhost:7777")
	if err != nil {
		return
	}
	closers = append(closers, ln)
	diffCheckOpen(h, resourcetrack.KindListener, "localhost:7777")
	if err := dst.SetAcceptDeadline(ln, w.Now().Add(time.Second)); err != nil {
		h.Failf("SetAcceptDeadline: %v", err)
	}
	conn, err := netw.Dial("tcp", "localhost:7777")
	if err != nil {
		h.Failf("dial: %v", err)
		return
	}
	closers = append(closers, conn)
	diffCheckOpen(h, resourcetrack.KindConn, "localhost:7777")
	acc, err := ln.Accept()
	if err != nil {
		h.Failf("accept: %v", err)
		return
	}
	closers = append(closers, acc)
	diffCheckOpen(h, resourcetrack.KindConn, "localhost:7777#1")

	// The socket options, through the net.go helpers.
	for _, err := range []error{
		dst.SetNoDelay(conn, true),
		dst.SetKeepAlive(conn, true),
		dst.SetKeepAlivePeriod(conn, time.Minute),
		dst.SetKeepAliveConfig(conn, net.KeepAliveConfig{Enable: true}),
		dst.SetLinger(conn, 5),
		dst.SetReadBuffer(conn, 4096),
		dst.SetWriteBuffer(conn, 4096),
	} {
		if err != nil {
			h.Failf("socket option: %v", err)
		}
	}

	// The exchange's first byte takes the conn's io.StringWriter when
	// it has one -- the wrapper forwards it while it has it. A variant
	// missing the method would take the plain path: the peer reads a
	// different byte, and the ledger write below is the schedule
	// difference that shows.
	if sw, ok := acc.(io.StringWriter); ok {
		if _, err := sw.WriteString("S"); err != nil {
			h.Failf("WriteString: %v", err)
		}
	} else if _, err := acc.Write([]byte("P")); err != nil {
		h.Failf("write: %v", err)
	}
	got := make([]byte, 1)
	if _, err := io.ReadFull(conn, got); err != nil {
		h.Failf("read first byte: %v", err)
		return
	}
	if got[0] == 'S' {
		if err := ywrite(w.FS(), "ledger.log", []byte("string path")); err != nil {
			h.Failf("ledger: %v", err)
		}
	}

	// io.Copy from a file into the conn, then the conn drained to EOF
	// after a raw CloseWrite.
	if err := ywrite(w.FS(), "copy1.txt", []byte("payload")); err != nil {
		h.Failf("copy1: %v", err)
		return
	}
	f1, err := w.FS().OpenFile("copy1.txt", os.O_RDWR, 0o644)
	if err != nil {
		h.Failf("open copy1: %v", err)
		return
	}
	closers = append(closers, f1)
	if _, err := f1.Seek(0, io.SeekStart); err != nil {
		h.Failf("Seek: %v", err)
	}
	if _, err := io.Copy(acc, f1); err != nil {
		h.Failf("io.Copy file->conn: %v", err)
	}
	if err := dst.CloseWrite(acc); err != nil {
		h.Failf("CloseWrite: %v", err)
	}
	data, err := io.ReadAll(conn)
	if err != nil {
		h.Failf("read after CloseWrite: %v", err)
	} else if string(data) != "payload" {
		h.Failf("conn read %q, want payload", data)
	}

	// io.Copy from the conn into a file, and the file's WriteTo into a
	// plain writer. The second exchange's payload takes io.WriteString,
	// which asserts the conn's StringWriter directly.
	if _, err := io.WriteString(conn, "wire"); err != nil {
		h.Failf("io.WriteString: %v", err)
	}
	if err := dst.CloseWrite(conn); err != nil {
		h.Failf("CloseWrite: %v", err)
	}
	f2, err := w.FS().OpenFile("copy2.txt", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		h.Failf("open copy2: %v", err)
		return
	}
	closers = append(closers, f2)
	if _, err := io.Copy(f2, acc); err != nil {
		h.Failf("io.Copy conn->file: %v", err)
	}
	if _, err := f2.Seek(0, io.SeekStart); err != nil {
		h.Failf("Seek: %v", err)
	}
	back := make([]byte, 4)
	if _, err := io.ReadFull(f2, back); err != nil || string(back) != "wire" {
		h.Failf("copy2 read %q, %v", back, err)
	}
	if _, err := f2.Seek(0, io.SeekStart); err != nil {
		h.Failf("Seek: %v", err)
	}
	if n, err := io.Copy(ysink{}, f2); err != nil || n != 4 {
		h.Failf("WriteTo through io.Copy: %d bytes, %v", n, err)
	}
	if err := dst.CloseRead(acc); err != nil {
		h.Failf("CloseRead: %v", err)
	}

	// UDP: the typed and AddrPort helpers, over a plain ReadFrom.
	pc1, err := netw.ListenPacket("udp", "localhost:5353")
	if err != nil {
		h.Failf("ListenPacket: %v", err)
		return
	}
	closers = append(closers, pc1)
	diffCheckOpen(h, resourcetrack.KindPacketConn, "localhost:5353")
	pc2, err := netw.ListenPacket("udp", "localhost:5354")
	if err != nil {
		h.Failf("ListenPacket: %v", err)
		return
	}
	closers = append(closers, pc2)
	if err := dst.SetReadBuffer(pc1, 8192); err != nil {
		h.Failf("SetReadBuffer: %v", err)
	}
	addr2, ok := pc2.LocalAddr().(*net.UDPAddr)
	if !ok {
		h.Failf("ListenPacket's address is %T, want *net.UDPAddr", pc2.LocalAddr())
		return
	}
	if _, err := dst.WriteToUDP(pc1, []byte("udp-ping"), addr2); err != nil {
		h.Failf("WriteToUDP: %v", err)
	}
	buf := make([]byte, 64)
	n, from, err := dst.ReadFromUDP(pc2, buf)
	if err != nil || string(buf[:n]) != "udp-ping" {
		h.Failf("ReadFromUDP: %q, %v", buf[:n], err)
	} else if _, err := dst.WriteToUDP(pc2, []byte("udp-pong"), from); err != nil {
		h.Failf("WriteToUDP back: %v", err)
	}
	if n2, _, err := dst.ReadFromUDP(pc1, buf); err != nil || string(buf[:n2]) != "udp-pong" {
		h.Failf("ReadFromUDP back: %q, %v", buf[:n2], err)
	}
	if _, err := dst.WriteToUDPAddrPort(pc1, []byte("ap"), addr2.AddrPort()); err != nil {
		h.Failf("WriteToUDPAddrPort: %v", err)
	}
	if n3, _, err := dst.ReadFromUDPAddrPort(pc2, buf); err != nil || string(buf[:n3]) != "ap" {
		h.Failf("ReadFromUDPAddrPort: %q, %v", buf[:n3], err)
	}
}

// Verifies: [leak-no-schedule-change]
// A user disk and a user network, every method yielding, and a
// workload that touches every wrapped method, with faults on: over
// twenty seeds, the run's error, fingerprint, steps and simulated time
// are identical with tracking off and on, and the on run's registry
// holds what the workload opened while it was open.
// Fails if: any seed's fingerprint, steps, simulated time or error
// differs between the two runs; the on run's registry is capped, ends
// with a handle open, or recorded fewer closes than rounds; the off run
// made a registry; or no seed ever saw a termination and a restart (the
// runs would not have exercised the churn the registry tracks).
func TestResourceDifferential(t *testing.T) {
	const grace, downtime = 300 * time.Millisecond, 200 * time.Millisecond
	mix := fault.Enable("process.terminate").Set("process.terminate", fault.OffShare(0),
		fault.Every(700*time.Millisecond, 700*time.Millisecond),
		fault.Size(grace, grace).PerEvent(fault.Fixed()), fault.Lasting(downtime, downtime).PerEvent(fault.Fixed()))
	boots := 0
	for seed := uint64(1); seed <= 20; seed++ {
		var yn *yieldNet
		opts := Options{
			Faults: mix, FaultPhase: 4 * time.Second, RecoveryPhase: 1010 * time.Millisecond, // no round starts as the run ends

			Clock:       ClockOptions{Synchronized: true},
			Network:     func(env sim.Env) device.Network { yn = newYieldNet(env); return yn },
			Leaks:       false,
			LeaksAtExit: false,
		}
		run := func(on bool) (*Harness, Result) {
			var h *Harness
			o := opts
			if on {
				o.Leaks, o.LeaksAtExit, o.UseAfterClose = true, true, true
			}
			res := runSeed(seed, o, func(hh *Harness) {
				h = hh
				hh.Host("app", func(w *dst.World) { diffWork(hh, w) },
					RootDisk(func(env sim.Env) device.Disk { return newYieldDisk(env) }))
			}, nil)
			return h, res
		}
		hOff, off := run(false)
		hOn, on := run(true)
		if off.Err != nil || on.Err != nil {
			t.Fatalf("seed %d: the workload failed: off %v, on %v", seed, off.Err, on.Err)
		}
		if on.Fingerprint != off.Fingerprint || on.Steps != off.Steps || on.SimTime != off.SimTime {
			t.Errorf("seed %d: the schedule changed: off (%016x, %d steps, %v), on (%016x, %d steps, %v)",
				seed, off.Fingerprint, off.Steps, off.SimTime, on.Fingerprint, on.Steps, on.SimTime)
		}
		if hOff.sim.Resources() != nil {
			t.Errorf("seed %d: tracking off: a registry was made", seed)
		}
		r := hOn.sim.Resources()
		if r == nil {
			t.Fatalf("seed %d: tracking on: no registry", seed)
		}
		if st := r.Stats(); st.Capped {
			t.Errorf("seed %d: the registry capped: the totals are floors", seed)
		} else if st.Open != 0 {
			t.Errorf("seed %d: the run ended with %d handles open; the workload closes every one it opens", seed, st.Open)
		}
		if st := r.Stats(); st.Closed < diffRounds {
			t.Errorf("seed %d: the registry recorded %d closes over %d rounds: the workload's closes went untracked", seed, st.Closed, diffRounds)
		}
		if yn != nil {
			boots += yn.attaches
		}
	}
	if boots <= 20 {
		t.Fatal("vacuous: no termination-and-restart across the 20 seeds")
	}
}
