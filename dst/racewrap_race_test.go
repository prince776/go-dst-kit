//go:build race

package dst_test

// Race detection's World-layer path (dst's trackrace.go): small programs
// that hand a buffer to a device or order two goroutines through I/O,
// racy and safe twins, each run in a child process with race detection
// on, over the built-in devices and a user's (internal/racecorpus's
// blobfs and hubnet), with resource tracking off and on. As in
// raceedges_race_test.go, one child per case, device, tracking and seed,
// with its own race log. A report with an access in this file is the
// case's; any other is the devices' or the kit's (the filter's business).

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/blobfs"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/hubnet"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

type wrapCase struct {
	name    string
	racy    bool
	udp     bool // needs datagrams (the built-in network only: hubnet has none)
	discard bool // the disk wrapped in discardDisk
	prog    func(w *dst.World)
}

// discardDisk is a user's disk wrapping another whose files' WriteAt
// (and ReadAt, below) discards the bytes, touching neither them nor any state (a sink, as
// /dev/null): what a write reads of the program's buffer is then only
// what the World layer records, as pwrite records it.
type discardDisk struct{ device.Disk }

type discardFile struct{ dst.File }

func (d discardDisk) OpenFile(name string, flag int, perm os.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return discardFile{f}, nil
}

func (discardFile) WriteAt(p []byte, off int64) (int, error) { return len(p), nil }

// ReadAt reports p read without touching it (the bytes it "holds" are
// whatever p holds): what a read writes of the program's buffer is then
// only what the World layer records, as pread records it.
func (discardFile) ReadAt(p []byte, off int64) (int, error) { return len(p), nil }

// rwFile is a file of w's opened read-write, holding "abcd".
func rwFile(w *dst.World, name string) dst.File {
	f, err := w.FS().OpenFile(name, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		panic(err)
	}
	if _, err := f.WriteAt([]byte("abcd"), 0); err != nil {
		panic(err)
	}
	return f
}

// rwConns is a connected pair of w's: the dialer's end and the
// acceptor's.
func rwConns(w *dst.World) (net.Conn, net.Conn) {
	ln, err := w.Net().Listen("tcp", "localhost:7000")
	if err != nil {
		panic(err)
	}
	acc := dst.MakeChan[net.Conn](w, 1)
	w.Go(func() {
		c, err := ln.Accept()
		if err != nil {
			panic(err)
		}
		acc.Send(c)
	})
	c, err := w.Net().Dial("tcp", "localhost:7000")
	if err != nil {
		panic(err)
	}
	s, _ := acc.Recv()
	return c, s
}

var wrapCases = []wrapCase{
	// ---- the buffer a Write reads and a Read writes (2a) ----
	{name: "racy/file-write-buffer", racy: true, prog: func(w *dst.World) {
		f := rwFile(w, "x")
		buf := []byte("wxyz")
		wait2(w, func() { f.WriteAt(buf, 0) }, func() { buf[0] = 'q' })
	}},
	{name: "safe/file-write-buffer", prog: func(w *dst.World) {
		f := rwFile(w, "x")
		buf := []byte("wxyz")
		done := dst.MakeChan[int](w, 0)
		wait2(w, func() { f.WriteAt(buf, 0); done.Send(1) }, func() { done.Recv(); buf[0] = 'q' })
	}},
	{name: "racy/file-read-buffer", racy: true, prog: func(w *dst.World) {
		f := rwFile(w, "x")
		buf := make([]byte, 4)
		wait2(w, func() { f.ReadAt(buf, 0) }, func() { _ = buf[0] })
	}},
	{name: "safe/file-read-buffer", prog: func(w *dst.World) {
		f := rwFile(w, "x")
		buf := make([]byte, 4)
		done := dst.MakeChan[int](w, 0)
		wait2(w, func() { f.ReadAt(buf, 0); done.Send(1) }, func() { done.Recv(); _ = buf[0] })
	}},
	{name: "racy/conn-write-buffer", racy: true, prog: func(w *dst.World) {
		c, s := rwConns(w)
		buf := []byte("wxyz")
		wait2(w, func() { c.Write(buf) }, func() { buf[0] = 'q' })
		io.ReadFull(s, make([]byte, 4))
	}},
	{name: "racy/conn-read-buffer", racy: true, prog: func(w *dst.World) {
		c, s := rwConns(w)
		c.Write([]byte("wxyz"))
		buf := make([]byte, 4)
		wait2(w, func() { io.ReadFull(s, buf) }, func() { _ = buf[0] })
	}},

	{name: "racy/discard-write-buffer", racy: true, discard: true, prog: func(w *dst.World) {
		f, err := w.FS().OpenFile("x", os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			panic(err)
		}
		buf := []byte("wxyz")
		wait2(w, func() { f.WriteAt(buf, 0) }, func() { buf[0] = 'q' })
	}},
	{name: "racy/discard-read-buffer", racy: true, discard: true, prog: func(w *dst.World) {
		f, err := w.FS().OpenFile("x", os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			panic(err)
		}
		buf := make([]byte, 4)
		wait2(w, func() { f.ReadAt(buf, 0) }, func() { _ = buf[0] })
	}},
	{name: "safe/discard-write-buffer", discard: true, prog: func(w *dst.World) {
		f, err := w.FS().OpenFile("x", os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			panic(err)
		}
		buf := []byte("wxyz")
		done := dst.MakeChan[int](w, 0)
		wait2(w, func() { f.WriteAt(buf, 0); done.Send(1) }, func() { done.Recv(); buf[0] = 'q' })
	}},

	// ---- ioSync: a write before a successful read orders them, as Go's
	// syscall.Write and Read do (2 tasks, ordered only by the I/O) ----
	{name: "safe/file-iosync", prog: func(w *dst.World) {
		f := rwFile(w, "x")
		b := &box{}
		wait2(w, func() { b.x = 1; f.WriteAt([]byte("wxyz"), 0) }, func() {
			w.Sleep(time.Millisecond) // after the write, by time alone: no edge
			if _, err := f.ReadAt(make([]byte, 4), 0); err != nil {
				panic(err)
			}
			_ = b.x
		})
	}},
	{name: "racy/file-iosync-write-after", racy: true, prog: func(w *dst.World) {
		f := rwFile(w, "x")
		b := &box{}
		wait2(w, func() { f.WriteAt([]byte("wxyz"), 0); b.x = 1 }, func() {
			w.Sleep(time.Millisecond)
			if _, err := f.ReadAt(make([]byte, 4), 0); err != nil {
				panic(err)
			}
			_ = b.x
		})
	}},
	{name: "safe/conn-iosync", prog: func(w *dst.World) {
		c, s := rwConns(w)
		b := &box{}
		wait2(w, func() { b.x = 1; c.Write([]byte("wxyz")) }, func() {
			if _, err := io.ReadFull(s, make([]byte, 4)); err != nil {
				panic(err)
			}
			_ = b.x
		})
	}},
	{name: "racy/conn-iosync-write-after", racy: true, prog: func(w *dst.World) {
		c, s := rwConns(w)
		b := &box{}
		wait2(w, func() { c.Write([]byte("wxyz")); b.x = 1 }, func() {
			if _, err := io.ReadFull(s, make([]byte, 4)); err != nil {
				panic(err)
			}
			_ = b.x
		})
	}},
	// Opening, closing and stat'ing a file have no edge in Go (open,
	// close and stat record none): the kit's own layers (tracking's
	// registry, the working directory) must add none either.
	{name: "racy/close-then-open", racy: true, prog: func(w *dst.World) {
		f := rwFile(w, "x")
		b := &box{}
		wait2(w, func() { b.x = 1; f.Close() }, func() {
			w.Sleep(time.Millisecond)
			g := rwFile(w, "y")
			_ = b.x
			g.Close()
		})
	}},
	{name: "racy/stat-then-stat", racy: true, prog: func(w *dst.World) {
		rwFile(w, "x").Close()
		b := &box{}
		wait2(w, func() { b.x = 1; w.FS().Stat("x") }, func() {
			w.Sleep(time.Millisecond)
			w.FS().Stat("x")
			_ = b.x
		})
	}},
	// A datagram has no ioSync edge in Go (Sendto, Recvfrom): the program
	// ordering two goroutines by one races.
	{name: "racy/udp-no-iosync", racy: true, udp: true, prog: func(w *dst.World) {
		a, err := w.Net().ListenPacket("udp", "localhost:7001")
		if err != nil {
			panic(err)
		}
		bpc, err := w.Net().ListenPacket("udp", "localhost:7002")
		if err != nil {
			panic(err)
		}
		b := &box{}
		wait2(w, func() { b.x = 1; a.WriteTo([]byte("wxyz"), bpc.LocalAddr()) }, func() {
			if _, _, err := bpc.ReadFrom(make([]byte, 4)); err != nil {
				panic(err)
			}
			_ = b.x
		})
	}},
}

type wrapRun struct {
	dev     string // "builtin" or "user"
	tracked bool
}

func wrapRuns() []wrapRun {
	return []wrapRun{{"builtin", false}, {"builtin", true}, {"user", false}, {"user", true}}
}

const wrapCaseEnv = "DST_RACEWRAPCASE"

// Verifies: [race-wrapper-io]
// Fails if: a racy case's program race goes unreported in any run, or a
// safe case reports one, over the built-in devices and a user's, with
// resource tracking off and on: a buffer a device reads or writes not
// recorded on the caller (a race on it missed), ioSync's edge missing
// (a safe I/O-ordered pair reported) or added where Go has none (a
// datagram, or a write after the I/O, missed), or tracking's bookkeeping
// ordering two goroutines' calls. (Hand-broken, each failing on both
// device sets: without ioSync's acquire, safe/file-iosync and
// safe/conn-iosync report; with ioSync on datagrams,
// racy/udp-no-iosync is missed; without the ranges, the discard cases
// are missed (the other devices copy the buffer on the caller, so their
// copy is the access); with tracking's bookkeeping sync seen,
// racy/close-then-open is missed with tracking on only; with cwdFS's
// seen, racy/stat-then-stat is missed in every run.)
func TestRaceWrapperIO(t *testing.T) {
	if spec := os.Getenv(wrapCaseEnv); spec != "" {
		runWrapCase(spec)
		return
	}
	dir := t.TempDir()
	for _, c := range wrapCases {
		for _, r := range wrapRuns() {
			if c.udp && r.dev == "user" {
				continue
			}
			for _, seed := range raceSeeds() {
				label := fmt.Sprintf("%s %s tracked=%v seed %d", c.name, r.dev, r.tracked, seed)
				logBase := filepath.Join(dir, strings.NewReplacer("/", "_", " ", "_", "=", "_").Replace(label))
				cmd := exec.Command(os.Args[0], "-test.run=^TestRaceWrapperIO$", "-test.count=1", "-test.timeout=5m")
				cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%s@%s@%v@%d", wrapCaseEnv, c.name, r.dev, r.tracked, seed),
					sched.RaceEnv+"=1", "GORACE=log_path="+logBase+" halt_on_error=0 history_size=7")
				out, _ := cmd.CombinedOutput()
				if strings.Contains(string(out), "WRAPCASE-ERR") {
					t.Errorf("%s: %s", label, out)
					continue
				}
				mine := 0
				for _, side := range wrapReportSides(t, logBase) {
					if strings.Contains(side[0], "racewrap_race_test.go") || strings.Contains(side[1], "racewrap_race_test.go") {
						mine++
						if testing.Verbose() {
							t.Logf("%s: %s  vs  %s", label, side[0], side[1])
						}
					}
				}
				if c.racy && mine == 0 {
					t.Errorf("%s: the program's race went unreported", label)
				}
				if !c.racy && mine > 0 {
					t.Errorf("%s: %d reports with the program's access in a safe program", label, mine)
				}
			}
		}
	}
}

// wrapReportSides is each report's two access sides (accessSides) in a
// child's race logs.
func wrapReportSides(t *testing.T, base string) [][2]string {
	files, _ := filepath.Glob(base + ".*")
	var out [][2]string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		os.Remove(f)
		for _, block := range strings.Split(string(b), "==================") {
			if !strings.Contains(block, "WARNING: DATA RACE") {
				continue
			}
			if sides := accessSides(block); len(sides) == 2 {
				out = append(out, [2]string{sides[0], sides[1]})
			} else {
				t.Logf("unparsed report:\n%s", block)
			}
		}
	}
	return out
}

func runWrapCase(spec string) {
	parts := strings.Split(spec, "@")
	if len(parts) != 4 {
		fmt.Printf("WRAPCASE-ERR bad spec %q\n", spec)
		return
	}
	var seed uint64
	fmt.Sscan(parts[3], &seed)
	for _, c := range wrapCases {
		if c.name != parts[0] {
			continue
		}
		opts := simworld.Options{Seed: seed, Leaks: parts[2] == "true"}
		var mo simworld.MachineOptions
		if parts[1] == "user" {
			opts.NewNet = func(env *devenv.Env) device.Network { return hubnet.New(env, hubnet.Bugs{}) }
			mo.NewDisk = func(env *devenv.Env, mount string) device.Disk { return blobfs.New(env, blobfs.Bugs{}) }
		}
		if c.discard {
			inner := mo.NewDisk
			mo.NewDisk = func(env *devenv.Env, mount string) device.Disk {
				if inner != nil {
					return discardDisk{inner(env, mount)}
				}
				return discardDisk{simdisk.New(env, env.Defaults.(simdisk.Options))}
			}
		}
		s := simworld.New(opts)
		s.AddMachine("main", mo)
		r := s.Run(c.prog)
		if r.Err != nil {
			fmt.Printf("WRAPCASE-ERR %v\n", r.Err)
		}
		if opts.Leaks && s.Resources() == nil {
			fmt.Printf("WRAPCASE-ERR tracking on, but no registry\n")
		}
		s.Release()
		return
	}
	fmt.Printf("WRAPCASE-ERR no case %q\n", parts[0])
}
