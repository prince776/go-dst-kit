package devicetest_test

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/devicetest"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/device/simnet"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/realworld"
	"github.com/prince776/go-dst-kit/sim"
)

// recorder is a testing.TB that keeps the suite's errors instead of
// failing the test.
type recorder struct {
	testing.TB
	errs []string
	logs []string
}

func (r *recorder) Logf(format string, args ...any) {
	r.logs = append(r.logs, fmt.Sprintf(format, args...))
}

// skipped names the checks the suite logged as skipped, in order (a
// check logged twice is listed twice).
func (r *recorder) skipped() []string {
	var out []string
	for _, l := range r.logs {
		if name, _, ok := strings.Cut(l, ": skipped, "); ok {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func (r *recorder) Helper() {}
func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

// checks names the checks that failed, once each, sorted.
func (r *recorder) checks() []string {
	var out []string
	for _, e := range r.errs {
		name, _, _ := strings.Cut(e, " ")
		name = strings.TrimSuffix(name, ":")
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// renameNoReplace is a filesystem whose Rename refuses an existing
// target (EEXIST), as Windows' MoveFile does: not os semantics, where a
// rename replaces its target atomically.
func renameNoReplace(fsys dst.FS, oldpath, newpath string) error {
	if _, err := fsys.Stat(newpath); err == nil {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.EEXIST}
	}
	return fsys.Rename(oldpath, newpath)
}

// wrongDisk is simdisk with renameNoReplace.
type wrongDisk struct{ *simdisk.Disk }

func (d wrongDisk) Rename(oldpath, newpath string) error {
	return renameNoReplace(d.Disk, oldpath, newpath)
}

// wrongFS is a real filesystem with renameNoReplace; it forwards the
// optional methods, so that only Rename is wrong.
type wrongFS struct{ dst.FS }

func (f wrongFS) Rename(oldpath, newpath string) error {
	return renameNoReplace(f.FS, oldpath, newpath)
}
func (f wrongFS) Link(o, n string) error { return dst.Link(f.FS, o, n) }
func (f wrongFS) LockFile(name string) (func() error, error) {
	return dst.LockFile(f.FS, name)
}
func (f wrongFS) Chmod(name string, mode fs.FileMode) error { return dst.Chmod(f.FS, name, mode) }
func (f wrongFS) Chtimes(name string, a, m time.Time) error {
	return dst.Chtimes(f.FS, name, a, m)
}
func (f wrongFS) Truncate(name string, size int64) error { return dst.Truncate(f.FS, name, size) }
func (f wrongFS) MkdirTemp(dir, pattern string) (string, error) {
	return dst.MkdirTemp(f.FS, dir, pattern)
}
func (f wrongFS) CreateTemp(dir, pattern string) (dst.File, error) {
	return dst.CreateTemp(f.FS, dir, pattern)
}

// noUDP is a network without datagrams, which says so as the suite asks:
// errors.ErrUnsupported. plainUDP's datagrams just fail.
type noUDP struct {
	dst.Net
	err error
}

func (n noUDP) ListenPacket(network, address string) (net.PacketConn, error) {
	return nil, &net.OpError{Op: "listen", Net: network, Err: n.err}
}

// noUDPNet is simnet whose hosts are noUDP.
type noUDPNet struct {
	*simnet.Network
	err error
}

func (n noUDPNet) Attach(m sim.Host) device.HostNet {
	a := n.Network.Attach(m)
	return attachment{noUDP{a, n.err}, a}
}

// attachment is a host's attachment whose dst.Net is another (a broken
// one), with the lifecycle of the one it replaces.
type attachment struct {
	dst.Net
	life device.HostNet
}

// Unwrap gives the runner the optional lifecycle of what is wrapped (its
// Pause and Resume, a Restart): a wrapper that neither unwraps nor
// forwards them cuts the inner attachment off from those events.
func (a attachment) Unwrap() any          { return a.life }
func (a attachment) Crash()               { a.life.Crash() }
func (a attachment) ProcessGone(p string) { a.life.ProcessGone(p) }

// udpChecks are the suite's datagram checks.
var udpChecks = []string{"udp/boundaries", "udp/close-unblocks", "udp/connected", "udp/echo", "udp/past-deadline-wins", "udp/read-deadline", "udp/typed"}

// Verifies: [no-datagrams-skips]
// Fails if: for a simulated network or a real one whose ListenPacket says
// errors.ErrUnsupported, the suite fails any check, or doesn't log each
// of the seven datagram checks as skipped, once, or logs another; for one
// whose ListenPacket fails with another error, it fails anything but the
// six, or skips one; or the built-in network or the OS's has a check
// skipped (a ListenPacket of theirs that said ErrUnsupported by mistake
// would otherwise quiet six checks).
func TestNoDatagramsSkips(t *testing.T) {
	osNet := realworld.New(realworld.Options{}).Net()
	sim := func(err error) func(r *recorder) {
		return func(r *recorder) {
			devicetest.Net(r, func(env sim.Env) device.Network {
				return noUDPNet{dsttest.DefaultNetwork(env).(*simnet.Network), err}
			})
		}
	}
	unsupported, broken := fmt.Errorf("no datagrams here: %w", errors.ErrUnsupported), errors.New("datagrams are broken")
	for _, tc := range []struct {
		name          string
		run           func(r *recorder)
		failed, skips []string
	}{
		{"simnet", func(r *recorder) { devicetest.Net(r, dsttest.DefaultNetwork) }, nil, nil},
		{"os network", func(r *recorder) { devicetest.RealNet(r, nil) }, nil, nil},
		{"simnet without datagrams", sim(unsupported), nil, udpChecks},
		{"os network without datagrams", func(r *recorder) { devicetest.RealNet(r, noUDP{osNet, unsupported}) }, nil, udpChecks},
		{"simnet, datagrams broken", sim(broken), append([]string{"net/options"}, udpChecks...), nil},
		{"os network, datagrams broken", func(r *recorder) { devicetest.RealNet(r, noUDP{osNet, broken}) }, append([]string{"net/options"}, udpChecks...), nil},
	} {
		r := &recorder{TB: t}
		tc.run(r)
		if got := r.checks(); !slices.Equal(got, tc.failed) {
			t.Errorf("%s: failed checks %v, want %v; errors:\n%s", tc.name, got, tc.failed, strings.Join(r.errs, "\n"))
		}
		if got := r.skipped(); !slices.Equal(got, tc.skips) {
			t.Errorf("%s: skipped checks %v, want %v", tc.name, got, tc.skips)
		}
	}
}

// keepOpen is a network whose listeners never close: a later dial
// connects, and Accept never fails.
type keepOpen struct{ dst.Net }

func (n keepOpen) Listen(network, address string) (net.Listener, error) {
	l, err := n.Net.Listen(network, address)
	if err != nil {
		return nil, err
	}
	return openListener{l}, nil
}

type openListener struct{ net.Listener }

func (openListener) Close() error { return nil }

// wrongNet is simnet whose hosts are keepOpen.
type wrongNet struct{ *simnet.Network }

func (n wrongNet) Attach(m sim.Host) device.HostNet {
	a := n.Network.Attach(m)
	return attachment{keepOpen{a}, a}
}

// osFS hands out the OS's filesystem, each on a fresh empty directory:
// one t.TempDir for the test, a subdirectory of it per filesystem, so a
// killed run leaves one directory in $TMPDIR, not one per check (a full
// disk once came of the thousands a run makes).
func osFS(t *testing.T) func() dst.FS {
	root := t.TempDir()
	n := 0
	return func() dst.FS {
		n++
		dir := filepath.Join(root, strconv.Itoa(n))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return realworld.New(realworld.Options{Dir: dir}).FS()
	}
}

// liveStatFS is a real filesystem whose Stat's FileInfo reads through to
// the file at each call instead of a snapshot: not os semantics, where a
// FileInfo says what the Stat saw.
type liveStatFS struct{ dst.FS }

// Unwrap lets the dst helpers reach the wrapped FS's optional methods.
func (f liveStatFS) Unwrap() any { return f.FS }

func (f liveStatFS) Stat(name string) (fs.FileInfo, error) {
	fi, err := f.FS.Stat(name)
	if err != nil {
		return nil, err
	}
	return liveInfo{FileInfo: fi, fsys: f.FS, name: name}, nil
}

type liveInfo struct {
	fs.FileInfo
	fsys dst.FS
	name string
}

func (i liveInfo) Size() int64 {
	fi, err := i.fsys.Stat(i.name)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// retainDisk's files keep the slice a Write was given (retain: the bug)
// or a copy, and write it again at Sync: a write-behind flush.
type retainDisk struct {
	device.Disk
	retain bool
}

func (d retainDisk) Unwrap() any { return d.Disk }

func (d retainDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &retainFile{File: f, retain: d.retain}, nil
}

type retainFile struct {
	dst.File
	retain bool
	last   []byte
	off    int64
}

func (f *retainFile) Unwrap() any { return f.File }

func (f *retainFile) Write(p []byte) (int, error) {
	off, err := f.File.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if f.retain {
		f.last = p
	} else {
		f.last = append(f.last[:0], p...)
	}
	f.off = off
	return f.File.Write(p)
}

func (f *retainFile) Sync() error {
	if len(f.last) > 0 {
		if _, err := f.File.WriteAt(f.last, f.off); err != nil {
			return err
		}
	}
	return f.File.Sync()
}

// Verifies: [suite-catches], [stat-is-snapshot]
// Fails if: the suites report a failure for the built-in devices or the
// OS's, or (negative) miss a rename that won't replace its target, a
// listener that won't close or a Stat whose FileInfo reads through to the
// file, or a disk that keeps a Write's buffer (fs/no-aliasing, the race
// POC), or blame another check for them.
func TestSuiteCatches(t *testing.T) {
	expect := func(name string, run func(r *recorder), want []string) {
		t.Helper()
		r := &recorder{TB: t}
		run(r)
		if got := r.checks(); !slices.Equal(got, want) {
			t.Errorf("%s: failed checks %v, want %v; errors:\n%s", name, got, want, strings.Join(r.errs, "\n"))
		}
	}
	expect("os filesystem", func(r *recorder) { devicetest.RealFS(r, osFS(t)) }, nil)
	expect("simdisk", func(r *recorder) { devicetest.FS(r, dsttest.DefaultDisk) }, nil)
	expect("os network", func(r *recorder) { devicetest.RealNet(r, nil) }, nil)
	expect("simnet", func(r *recorder) { devicetest.Net(r, dsttest.DefaultNetwork) }, nil)

	wrongFSOf := osFS(t)
	wrongReal := func() dst.FS { return wrongFS{wrongFSOf()} }
	expect("os filesystem, rename won't replace", func(r *recorder) { devicetest.RealFS(r, wrongReal) }, []string{"fs/rename"})
	liveFSOf := osFS(t)
	liveReal := func() dst.FS { return liveStatFS{liveFSOf()} }
	expect("os filesystem, Stat not a snapshot", func(r *recorder) { devicetest.RealFS(r, liveReal) }, []string{"fs/stat-snapshot"})
	expect("simdisk, rename won't replace", func(r *recorder) {
		devicetest.FS(r, func(env sim.Env) device.Disk {
			return wrongDisk{dsttest.DefaultDisk(env).(*simdisk.Disk)}
		})
	}, []string{"fs/rename"})
	expect("simdisk, Write keeps the program's buffer", func(r *recorder) {
		devicetest.FS(r, func(env sim.Env) device.Disk { return retainDisk{dsttest.DefaultDisk(env), true} })
	}, []string{"fs/no-aliasing"})
	expect("simdisk, Write copies (the twin)", func(r *recorder) {
		devicetest.FS(r, func(env sim.Env) device.Disk { return retainDisk{dsttest.DefaultDisk(env), false} })
	}, nil)
	osNet := realworld.New(realworld.Options{}).Net()
	expect("os network, listeners stay open", func(r *recorder) { devicetest.RealNet(r, keepOpen{osNet}) }, []string{"net/dial-timeout", "net/refused"})
	expect("simnet, listeners stay open", func(r *recorder) {
		devicetest.Net(r, func(env sim.Env) device.Network {
			return wrongNet{dsttest.DefaultNetwork(env).(*simnet.Network)}
		})
	}, []string{"net/dial-timeout", "net/refused"})
}

// healsNothing is simnet whose Heal lifts no partition.
type healsNothing struct{ *simnet.Network }

func (healsNothing) Heal() {}

// keepsSockets is simnet whose attachments ignore their host's power
// loss; keepsDead's ignore a process's death.
type keepsSockets struct{ *simnet.Network }

func (n keepsSockets) Attach(m sim.Host) device.HostNet { return deaf{n.Network.Attach(m), true} }

type keepsDead struct{ *simnet.Network }

func (n keepsDead) Attach(m sim.Host) device.HostNet { return deaf{n.Network.Attach(m), false} }

// blindNet is simnet that never sees a host frozen (sim.Host's Paused).
type blindNet struct{ *simnet.Network }

func (n blindNet) Attach(m sim.Host) device.HostNet { return n.Network.Attach(neverPaused{m}) }

type neverPaused struct{ sim.Host }

func (neverPaused) Paused() bool { return false }

// deaf is an attachment that doesn't hear one lifecycle event: a power
// loss, or else a process's death.
type deaf struct {
	device.HostNet
	crash bool
}

func (d deaf) Unwrap() any { return d.HostNet }

func (d deaf) Crash() {
	if !d.crash {
		d.HostNet.Crash()
	}
}

func (d deaf) ProcessGone(p string) {
	if d.crash {
		d.HostNet.ProcessGone(p)
	}
}

// Verifies: [lifecycle-catches]
// Fails if: NetLifecycle reports a failure for simnet, or (negative)
// misses a network whose Heal lifts nothing, whose attachments' Crash
// keeps a host's sockets or whose ProcessGone keeps a dead process's, or
// blames checks that these breaks don't touch.
func TestLifecycleCatches(t *testing.T) {
	expect := func(name string, run func(r *recorder), want []string) {
		t.Helper()
		r := &recorder{TB: t}
		run(r)
		if got := r.checks(); !slices.Equal(got, want) {
			t.Errorf("%s: failed checks %v, want %v; errors:\n%s", name, got, want, strings.Join(r.errs, "\n"))
		}
	}
	expect("simnet", func(r *recorder) { devicetest.NetLifecycle(r, dsttest.DefaultNetwork) }, nil)
	expect("simnet, Heal lifts nothing", func(r *recorder) {
		devicetest.NetLifecycle(r, func(env sim.Env) device.Network {
			return healsNothing{dsttest.DefaultNetwork(env).(*simnet.Network)}
		})
	}, []string{"lifecycle/nothing-crosses-boots", "lifecycle/partition-holds"})
	expect("simnet, Crash keeps sockets", func(r *recorder) {
		devicetest.NetLifecycle(r, func(env sim.Env) device.Network {
			return keepsSockets{dsttest.DefaultNetwork(env).(*simnet.Network)}
		})
	}, []string{"lifecycle/nothing-crosses-boots", "lifecycle/power-loss-is-silent", "lifecycle/senders-power-loss-drops-held"})
	expect("simnet, blind to a freeze", func(r *recorder) {
		devicetest.NetLifecycle(r, func(env sim.Env) device.Network {
			return blindNet{dsttest.DefaultNetwork(env).(*simnet.Network)}
		})
	}, []string{"lifecycle/frozen-host-answers-nothing"})
	expect("simnet, a process's death keeps its sockets", func(r *recorder) {
		devicetest.NetLifecycle(r, func(env sim.Env) device.Network {
			return keepsDead{dsttest.DefaultNetwork(env).(*simnet.Network)}
		})
	}, []string{"lifecycle/kill-sends-fin"})
}
