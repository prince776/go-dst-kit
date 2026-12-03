package devicetest_test

import (
	"fmt"
	"io/fs"
	"net"
	"os"
	"slices"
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

func (n wrongNet) Attach(m sim.Host) dst.Net { return keepOpen{n.Network.Attach(m)} }

func osFS(t *testing.T) func() dst.FS {
	return func() dst.FS { return realworld.New(realworld.Options{Dir: t.TempDir()}).FS() }
}

// Verifies: [suite-catches]
// Fails if: the suites report a failure for the built-in devices or the
// OS's, or (negative) miss a rename that won't replace its target or a
// listener that won't close, or blame another check for them.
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

	wrongReal := func() dst.FS { return wrongFS{osFS(t)()} }
	expect("os filesystem, rename won't replace", func(r *recorder) { devicetest.RealFS(r, wrongReal) }, []string{"fs/rename"})
	expect("simdisk, rename won't replace", func(r *recorder) {
		devicetest.FS(r, func(env sim.Env) device.Disk {
			return wrongDisk{dsttest.DefaultDisk(env).(*simdisk.Disk)}
		})
	}, []string{"fs/rename"})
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

// keepsSockets is simnet that ignores a host's power loss.
type keepsSockets struct{ *simnet.Network }

func (keepsSockets) HostDown(string) {}

// Verifies: [lifecycle-catches]
// Fails if: NetLifecycle reports a failure for simnet, or (negative)
// misses a network whose Heal lifts nothing or whose HostDown keeps a
// host's sockets, or blames checks that these breaks don't touch.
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
	expect("simnet, HostDown keeps sockets", func(r *recorder) {
		devicetest.NetLifecycle(r, func(env sim.Env) device.Network {
			return keepsSockets{dsttest.DefaultNetwork(env).(*simnet.Network)}
		})
	}, []string{"lifecycle/nothing-crosses-boots", "lifecycle/power-loss-is-silent", "lifecycle/senders-power-loss-drops-held"})
}
