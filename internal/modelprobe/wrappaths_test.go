package modelprobe

import (
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/sim"
)

// The wrapper-paths probe: every path by which the program reaches a
// device through the World (its FS and Net, the files, listeners, conns
// and packet conns they hand out, and the dst helpers that find a
// device's capability), in a user-written disk and network wrapping the
// built-in ones, records the stack the device is shown the first time
// (dpCapture), with resource tracking off and on. With race detection
// on, the World layer's wrappers (shared with tracking) are there in
// both modes: the probe's child sets aside their frames and the marker
// frames and counts them (wpChain).

// wpDisk is a user's disk wrapping the built-in one: each FS method and
// capability records its stack, and its files are wpFiles.
type wpDisk struct{ device.Disk }

func (d *wpDisk) Unwrap() any { return d.Disk }

func (d *wpDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	dpCapture("disk OpenFile " + name)
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &wpFile{File: f}, nil
}

func (d *wpDisk) Mkdir(name string, perm fs.FileMode) error {
	dpCapture("disk Mkdir")
	return d.Disk.Mkdir(name, perm)
}

func (d *wpDisk) Stat(name string) (fs.FileInfo, error) {
	dpCapture("disk Stat " + name)
	return d.Disk.Stat(name)
}

func (d *wpDisk) ReadDir(name string) ([]fs.DirEntry, error) {
	dpCapture("disk ReadDir " + name)
	return d.Disk.ReadDir(name)
}

func (d *wpDisk) Rename(a, b string) error { dpCapture("disk Rename"); return d.Disk.Rename(a, b) }
func (d *wpDisk) Remove(name string) error { dpCapture("disk Remove"); return d.Disk.Remove(name) }

func (d *wpDisk) Chmod(name string, mode fs.FileMode) error {
	dpCapture("disk Chmod")
	return dst.Chmod(d.Disk, name, mode)
}

func (d *wpDisk) Link(a, b string) error { dpCapture("disk Link"); return dst.Link(d.Disk, a, b) }

func (d *wpDisk) LockFile(name string) (func() error, error) {
	dpCapture("disk LockFile")
	unlock, err := dst.LockFile(d.Disk, name)
	if err != nil {
		return nil, err
	}
	return func() error { dpCapture("disk unlock"); return unlock() }, nil
}

func (d *wpDisk) MkdirTemp(dir, pattern string) (string, error) {
	dpCapture("disk MkdirTemp")
	return dst.MkdirTemp(d.Disk, dir, pattern)
}

func (d *wpDisk) CreateTemp(dir, pattern string) (dst.File, error) {
	dpCapture("disk CreateTemp")
	f, err := dst.CreateTemp(d.Disk, dir, pattern)
	if err != nil {
		return nil, err
	}
	return &wpFile{File: f}, nil
}

// wpFile is the user disk's file: each method records its stack. Its
// ReadFrom and WriteTo call the program's reader and writer.
type wpFile struct{ dst.File }

func (f *wpFile) Unwrap() any { return f.File }

func (f *wpFile) Read(p []byte) (int, error)  { dpCapture("file Read"); return f.File.Read(p) }
func (f *wpFile) Write(p []byte) (int, error) { dpCapture("file Write"); return f.File.Write(p) }
func (f *wpFile) ReadAt(p []byte, off int64) (int, error) {
	dpCapture("file ReadAt")
	return f.File.ReadAt(p, off)
}
func (f *wpFile) WriteAt(p []byte, off int64) (int, error) {
	dpCapture("file WriteAt")
	return f.File.WriteAt(p, off)
}
func (f *wpFile) Seek(off int64, whence int) (int64, error) {
	dpCapture("file Seek")
	return f.File.Seek(off, whence)
}
func (f *wpFile) Stat() (fs.FileInfo, error) { dpCapture("file Stat"); return f.File.Stat() }
func (f *wpFile) Sync() error                { dpCapture("file Sync"); return f.File.Sync() }
func (f *wpFile) Truncate(n int64) error     { dpCapture("file Truncate"); return f.File.Truncate(n) }
func (f *wpFile) Name() string               { dpCapture("file Name"); return f.File.Name() }
func (f *wpFile) Close() error               { dpCapture("file Close"); return f.File.Close() }
func (f *wpFile) ReadDir(n int) ([]fs.DirEntry, error) {
	dpCapture("file ReadDir")
	return f.File.ReadDir(n)
}
func (f *wpFile) Fdatasync() error { dpCapture("file Fdatasync"); return dst.Fdatasync(f.File) }

func (f *wpFile) ReadFrom(r io.Reader) (int64, error) {
	dpCapture("file ReadFrom")
	buf := make([]byte, 8)
	var n int64
	for {
		m, err := r.Read(buf)
		if m > 0 {
			f.File.Write(buf[:m])
			n += int64(m)
		}
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

func (f *wpFile) WriteTo(w io.Writer) (int64, error) {
	dpCapture("file WriteTo")
	buf := make([]byte, 4)
	m, _ := f.File.ReadAt(buf, 0)
	k, err := w.Write(buf[:m])
	return int64(k), err
}

// wpReader and wpWriter are the program's: a device's ReadFrom and
// WriteTo call them.
type wpReader struct{ done bool }

func (r *wpReader) Read(p []byte) (int, error) {
	dpCapture("program reader in ReadFrom")
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	return copy(p, "hi"), nil
}

type wpWriter struct{}

func (wpWriter) Write(p []byte) (int, error) {
	dpCapture("program writer in WriteTo")
	return len(p), nil
}

// wpNet is a user's network wrapping the built-in one: each host's
// attachment, and the listeners, conns and packet conns it makes, record
// their stacks.
type wpNet struct{ device.Network }

func (n *wpNet) Unwrap() any { return n.Network }

func (n *wpNet) Attach(h sim.Host) device.HostNet { return &wpHostNet{HostNet: n.Network.Attach(h)} }

type wpHostNet struct{ device.HostNet }

func (h *wpHostNet) Unwrap() any { return h.HostNet }

func (h *wpHostNet) Listen(network, address string) (net.Listener, error) {
	dpCapture("net Listen")
	ln, err := h.HostNet.Listen(network, address)
	if err != nil {
		return nil, err
	}
	return &wpListener{Listener: ln}, nil
}

func (h *wpHostNet) Dial(network, address string) (net.Conn, error) {
	dpCapture("net Dial")
	c, err := h.HostNet.Dial(network, address)
	if err != nil {
		return nil, err
	}
	return &wpConn{Conn: c}, nil
}

func (h *wpHostNet) ListenPacket(network, address string) (net.PacketConn, error) {
	dpCapture("net ListenPacket")
	pc, err := h.HostNet.ListenPacket(network, address)
	if err != nil {
		return nil, err
	}
	return &wpPC{PacketConn: pc}, nil
}

type wpListener struct{ net.Listener }

func (l *wpListener) Unwrap() any { return l.Listener }

func (l *wpListener) Accept() (net.Conn, error) {
	dpCapture("listener Accept")
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &wpConn{Conn: c}, nil
}

func (l *wpListener) Close() error { dpCapture("listener Close"); return l.Listener.Close() }

type wpConn struct{ net.Conn }

func (c *wpConn) Unwrap() any                 { return c.Conn }
func (c *wpConn) Read(p []byte) (int, error)  { dpCapture("conn Read"); return c.Conn.Read(p) }
func (c *wpConn) Write(p []byte) (int, error) { dpCapture("conn Write"); return c.Conn.Write(p) }
func (c *wpConn) Close() error                { dpCapture("conn Close"); return c.Conn.Close() }
func (c *wpConn) LocalAddr() net.Addr         { dpCapture("conn LocalAddr"); return c.Conn.LocalAddr() }
func (c *wpConn) SetDeadline(t time.Time) error {
	dpCapture("conn SetDeadline")
	return c.Conn.SetDeadline(t)
}
func (c *wpConn) SetNoDelay(b bool) error {
	dpCapture("conn SetNoDelay")
	return dst.SetNoDelay(c.Conn, b)
}
func (c *wpConn) CloseWrite() error { dpCapture("conn CloseWrite"); return dst.CloseWrite(c.Conn) }

type wpPC struct{ net.PacketConn }

func (c *wpPC) Unwrap() any  { return c.PacketConn }
func (c *wpPC) Close() error { dpCapture("pc Close"); return c.PacketConn.Close() }
func (c *wpPC) ReadFrom(p []byte) (int, net.Addr, error) {
	dpCapture("pc ReadFrom")
	return c.PacketConn.ReadFrom(p)
}
func (c *wpPC) WriteTo(p []byte, a net.Addr) (int, error) {
	dpCapture("pc WriteTo")
	return c.PacketConn.WriteTo(p, a)
}
func (c *wpPC) ReadFromUDP(p []byte) (int, *net.UDPAddr, error) {
	dpCapture("pc ReadFromUDP")
	n, a, err := c.PacketConn.ReadFrom(p)
	u, _ := a.(*net.UDPAddr)
	return n, u, err
}

// wpProg is the program: every call the World layer forwards to a
// device, once at least.
func wpProg(w *dst.World) {
	fsys := w.FS()
	b := make([]byte, 5)
	if f, err := fsys.OpenFile("a", os.O_RDWR|os.O_CREATE, 0o644); err == nil {
		f.Write([]byte("hello"))
		f.WriteAt([]byte("j"), 0)
		f.Seek(0, io.SeekStart)
		f.Read(b)
		f.ReadAt(b, 0)
		f.Stat()
		f.Sync()
		f.Truncate(5)
		f.Name()
		dst.Fdatasync(f)
		f.Close()
	}
	fsys.Mkdir("d", 0o755)
	fsys.Stat("a")
	fsys.ReadDir("d")
	fsys.Rename("a", "b")
	dst.Chmod(fsys, "b", 0o600)
	dst.Link(fsys, "b", "c")
	fsys.Remove("c")
	if unlock, err := dst.LockFile(fsys, "lk"); err == nil {
		unlock()
	}
	if tf, err := dst.CreateTemp(fsys, "", "t*"); err == nil {
		tf.Close()
	}
	dst.MkdirTemp(fsys, "", "td*")
	dst.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		dpCapture("program WalkDir callback")
		return nil
	})
	fs.ReadFile(dst.DirFS(fsys, "."), "b")
	if g, err := fsys.OpenFile("g", os.O_RDWR|os.O_CREATE, 0o644); err == nil {
		io.Copy(g, &wpReader{}) // g's ReadFrom
		io.Copy(wpWriter{}, g)  // g's WriteTo
		g.Close()
	}
	if dir, err := fsys.OpenFile(".", os.O_RDONLY, 0); err == nil {
		dir.ReadDir(-1)
		dir.Close()
	}

	ln, err := w.Net().Listen("tcp", "localhost:7000")
	if err != nil {
		panic(err)
	}
	acc := dst.MakeChan[net.Conn](w, 1)
	w.Go(func() {
		s, err := ln.Accept()
		if err == nil {
			acc.Send(s)
		}
	})
	if c, err := w.Net().Dial("tcp", "localhost:7000"); err == nil {
		s, _ := acc.Recv()
		c.Write([]byte("x"))
		s.Read(make([]byte, 1))
		c.SetDeadline(time.Time{})
		dst.SetNoDelay(c, true)
		dst.CloseWrite(c)
		c.LocalAddr()
		c.Close()
		s.Close()
	}
	ln.Close()
	pc1, err1 := w.Net().ListenPacket("udp", "localhost:7001")
	pc2, err2 := w.Net().ListenPacket("udp", "localhost:7002")
	if err1 == nil && err2 == nil {
		pc1.WriteTo([]byte("u"), pc2.LocalAddr())
		pc2.ReadFrom(make([]byte, 4))
		pc1.WriteTo([]byte("v"), pc2.LocalAddr())
		dst.ReadFromUDP(pc2, make([]byte, 4))
		pc1.Close()
		pc2.Close()
	}
}

// wpWant is a path's expected frames set aside with race detection on:
// marker frames (devmark.Call per device call it is inside, Prog for the
// program called back from one), and the World layer's frames with
// tracking off (off) and on (on).
type wpWant struct{ marks, off, on int }

// wpExpect is wpWant by path: a call through a wrapper method has its
// frame (main's too with tracking on, but trackRaceFS's, which only race
// detection makes); a dst helper reaching a capability past a wrapper has
// none (asDev); a program reader, writer or walk callback has its shim's.
func wpExpect(key string) wpWant {
	switch {
	case key == "disk Stat a", key == "disk ReadDir d", key == "disk Mkdir", key == "disk Rename", key == "disk Remove":
		return wpWant{1, 1, 1} // the program's, through trackRaceFS
	case strings.HasPrefix(key, "disk Stat "), strings.HasPrefix(key, "disk ReadDir "):
		return wpWant{1, 0, 0} // the walk's, inside WalkDir's device call
	case key == "disk Chmod", key == "disk Link", key == "file Fdatasync", key == "conn SetNoDelay", key == "pc ReadFromUDP":
		return wpWant{1, 0, 0} // asDev
	case key == "program reader in ReadFrom", key == "program writer in WriteTo":
		return wpWant{2, 3, 2} // the variant, the shim's method and its closure; Call and Prog
	case key == "program WalkDir callback":
		return wpWant{2, 2, 2} // progWalkDir's closure and the one it runs in Prog; Call and Prog
	case key == "disk OpenFile ./b":
		return wpWant{1, 2, 0} // trackedDirFS's method and the io/fs call into it (main's with tracking on)
	}
	return wpWant{1, 1, 0}
}

var (
	// wpRaceOnly are the frames only race detection makes.
	wpRaceOnly = regexp.MustCompile(`^github\.com/prince776/go-dst-kit/dst\.(\(\*trackRaceFS\)\.|\(\*progReader\)\.|\(\*progWriter\)\.|progWalkDir\.func|progWalk\.func|devFunc\.func)`)
	// wpLayer are the World layer's frames that tracking makes too.
	wpLayer = regexp.MustCompile(`^github\.com/prince776/go-dst-kit/dst\.(\(\*trackFS\)\.|\(\*trackNet\)\.|\(\*track(Conn|File|PacketConn|Listener)V\d+\)\.|trackedDirFS\.|\(\*lockHandle\)\.)`)
)

// wpChain is chain, and in the probe's child (race detection on) it sets
// aside internal/devmark's frames, counting the markers among them, and
// the frames only race detection makes, and, with tracking off, the World
// layer's (tracking on, main has those), counting them.
func wpChain(s string, tracked bool) (string, int, int) {
	child := raceOnHere()
	var out []string
	marks, wraps, skipFile, dirFS := 0, 0, false, false
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		if strings.HasPrefix(l, "\t") && strings.Contains(t, ".go:") {
			if skipFile {
				skipFile = false
				continue
			}
			f := offRE.ReplaceAllString(t, "")
			out = append(out, "  @"+f[strings.LastIndex(f, "/")+1:])
			continue
		}
		if strings.Contains(t, "(") || strings.HasPrefix(t, "created by") {
			fn := argsRE.ReplaceAllString(t, "")
			if child && strings.HasPrefix(fn, devmarkPkg) {
				switch strings.TrimPrefix(fn, devmarkPkg) {
				case "Call", "Go", "Prog":
					marks++
				}
				skipFile = true
				continue
			}
			if child && (wpRaceOnly.MatchString(fn) || !tracked && wpLayer.MatchString(fn)) {
				wraps++
				skipFile = true
				// The io/fs call into a trackedDirFS method (fs.ReadFile
				// calling a ReadFileFS's ReadFile) is the layer's too: the
				// method calls the same io/fs function on the fs.FS below,
				// main's frame.
				dirFS = strings.Contains(fn, "trackedDirFS.")
				continue
			}
			if dirFS && strings.HasPrefix(fn, "io/fs.") {
				dirFS = false
				wraps++
				skipFile = true
				continue
			}
			dirFS = false
			out = append(out, gidRE.ReplaceAllString(normFrame(fn), "goroutine N"))
		}
	}
	return strings.Join(out, "\n"), marks, wraps
}

// Verifies: [race-wrapper-paths-same]
// Fails if: the stack a device is shown on any path by which the program
// reaches it through the World (the FS's methods, a file's, a listener's,
// a conn's and a packet conn's, a file's ReadFrom and WriteTo with the
// program's reader and writer they call, the dst helpers that find a
// capability: Chmod, Link, LockFile and its unlock, CreateTemp,
// MkdirTemp, Fdatasync, WalkDir and its callback, DirFS, SetNoDelay,
// CloseWrite, ReadFromUDP), with resource tracking off or on, differs from
// main's by function (a closure by its enclosing one, normFunc) or file; with race detection off,
// or on once its frames are set aside; or, with it on, a path has more or
// fewer marker frames or World-layer frames than wpExpect says, so a
// missing marker, a marker on the program's code, a missing shim or a
// wrapper frame with race detection off fails it.
func TestWrapperPathsProbe(t *testing.T) {
	check(t, "wrappaths", func(t *testing.T) string {
		var out strings.Builder
		for _, tracked := range []bool{false, true} {
			dpStacks = map[string]string{}
			opts := dsttest.Options{FaultPhase: 50 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond,
				Leaks: tracked,
				Network: func(env sim.Env) device.Network {
					return &wpNet{Network: dsttest.DefaultNetwork(env)}
				}}
			r := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) {
				h.Host("app", wpProg, dsttest.RootDisk(func(env sim.Env) device.Disk {
					return &wpDisk{Disk: dsttest.DefaultDisk(env)}
				}))
			}, nil)
			fmt.Fprintf(&out, "TRACKING %v: err=%v\n", tracked, r.Err)
			for _, k := range slices.Sorted(func(yield func(string) bool) {
				for k := range dpStacks {
					if !yield(k) {
						return
					}
				}
			}) {
				c, marks, wraps := wpChain(dpStacks[k], tracked)
				fmt.Fprintf(&out, "PATH %s\n%s\n", k, c)
				if raceOnHere() {
					want := wpExpect(k)
					ww := want.off
					if tracked {
						ww = want.on
					}
					if marks != want.marks || wraps != ww {
						fmt.Fprintf(&out, "MARKERS %s: %d marker and %d World-layer frames with race detection on, want %d and %d\n", k, marks, wraps, want.marks, ww)
					}
				}
			}
		}
		return out.String()
	})
}
