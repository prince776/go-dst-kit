package modelprobe

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// oddDisk is a user's disk wrapping the built-in one whose files panic,
// block outside the World or misuse the World in Write, by mode.
type oddDisk struct {
	device.Disk
	env  *devenv.Env
	mode string
}

type oddFile struct {
	dst.File
	d *oddDisk
}

func (d *oddDisk) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	f, err := d.Disk.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &oddFile{File: f, d: d}, nil
}

func (f *oddFile) Unwrap() any { return f.File }

func (f *oddFile) Write(p []byte) (int, error) {
	switch f.d.mode {
	case "panic":
		panic("device bug in Write")
	case "sleep":
		time.Sleep(600 * time.Millisecond) // blocks outside the World
	case "misuse":
		f.d.env.Misuse("used wrongly")
	}
	return f.File.Write(p)
}

func behaveRun(mode string, opts simworld.Options, prog func(w *dst.World)) (simworld.Result, *simworld.Sim) {
	s := simworld.New(opts)
	s.AddMachine("main", simworld.MachineOptions{NewDisk: func(env *devenv.Env, mount string) device.Disk {
		return &oddDisk{Disk: simdisk.New(env, env.Defaults.(simdisk.Options)), env: env, mode: mode}
	}})
	return s.Run(prog), s
}

// behaveProg prints what a program observes of the World's handles: the
// types, what type assertions and the dst helpers find, io.Copy through a
// connection, a file's FileInfo and a missing file's error, a lock.
func behaveProg(out *strings.Builder) func(w *dst.World) {
	return func(w *dst.World) {
		f, err := w.FS().OpenFile("x", os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			panic(err)
		}
		_, isOdd := worldHandle(f).(*oddFile)
		odd, asOK := dst.As[*oddFile](f)
		fmt.Fprintf(out, "type-assert file: direct=%v As=%v(%T)\n", isOdd, asOK && odd != nil, worldHandle(f))
		c, err := w.Net().Listen("tcp", "localhost:0")
		if err == nil {
			fmt.Fprintf(out, "listener type %T\n", worldHandle(c))
			acc := dst.MakeChan[net.Conn](w, 1)
			w.Go(func() { s, _ := c.Accept(); acc.Send(s) })
			cc, err := w.Net().Dial("tcp", c.Addr().String())
			if err == nil {
				_, cw := cc.(interface{ CloseWrite() error })
				// Kit-only socket methods are behind dst.As on the World
				// layer's wrapper (genvariants' boundary, as with tracking
				// on): the raw assertion is made on the handle under it.
				_, nd := worldHandle(cc).(interface{ SetNoDelay(bool) error })
				_, wt := cc.(io.WriterTo)
				_, sd := worldHandle(c).(interface{ SetDeadline(time.Time) error })
				fmt.Fprintf(out, "conn %T raw: CloseWrite=%v SetNoDelay=%v WriterTo=%v listener-SetDeadline=%v; helpers: SetNoDelay=%v SetAcceptDeadline=%v\n", worldHandle(cc), cw, nd, wt, sd, dst.SetNoDelay(cc, true), dst.SetAcceptDeadline(c, time.Time{}))
				sv, _ := acc.Recv()
				w.Go(func() { cc.Write([]byte("hello")); dst.CloseWrite(cc) })
				var b bytes.Buffer
				n, err := io.Copy(&b, sv)
				fmt.Fprintf(out, "io.Copy conn: n=%d err=%v %q\n", n, err, b.String())
				cc.Close()
				sv.Close()
			}
			c.Close()
		}
		fi, _ := f.Stat()
		_, err = w.FS().OpenFile("missing", os.O_RDONLY, 0)
		fmt.Fprintf(out, "results: FileInfo %T err %T unlockable=%v\n", fi, err, func() bool {
			u, e := dst.LockFile(w.FS(), "lk")
			if e == nil {
				u()
			}
			return e == nil
		}())
		f.Write([]byte("hi"))
		f.Close()
	}
}

var (
	pathRE = regexp.MustCompile(`\([^()]*\.go:\d+\)`)
	msRE   = regexp.MustCompile(`\d+(\.\d+)?(ms|s|µs)`)
)

// Verifies: [race-behaviour-same]
// Fails if: a type the World hands out, a type assertion's or a dst
// helper's answer, io.Copy's result, a device's panic or misuse stack, the
// stall warning, where -dst.breakat stops, or the goroutines a run leaves
// parked differ from main's; with race detection off or on.
// (Hand-broken: World.Go wrapping its function in a closure under race
// detection only failed the switch-on comparison, the parked stack.)
func TestBehaviourProbe(t *testing.T) {
	check(t, "behaviour", func(t *testing.T) string {
		var out strings.Builder
		var prog strings.Builder
		r, s := behaveRun("", simworld.Options{Seed: 1}, behaveProg(&prog))
		out.WriteString(prog.String())
		fmt.Fprintf(&out, "plain: err=%v\n", r.Err)
		s.Release()

		prog.Reset()
		r, s = behaveRun("panic", simworld.Options{Seed: 1}, behaveProg(&prog))
		var pe *sched.PanicError
		if errors.As(r.Err, &pe) {
			fmt.Fprintf(&out, "panic: task=%s value=%v\npanic-funcs: %s\n", pe.Task, pe.Value, funcsLayer(&out, "panic", pe.Stack))
		} else {
			fmt.Fprintf(&out, "panic: err=%v\n", r.Err)
		}
		s.Release()

		r, s = behaveRun("misuse", simworld.Options{Seed: 1}, behaveProg(&prog))
		msg := fmt.Sprint(r.Err)
		first, _, _ := strings.Cut(msg, "\n")
		fmt.Fprintf(&out, "misuse: %s\nmisuse-funcs: %s\n", first, funcsLayer(&out, "misuse", msg))
		s.Release()

		r, s = behaveRun("sleep", simworld.Options{Seed: 1, StallWarn: 200 * time.Millisecond}, behaveProg(&prog))
		for _, wn := range r.Warnings {
			line, _, _ := strings.Cut(wn.String(), "\n")
			fmt.Fprintf(&out, "stall warning: %s\n", msRE.ReplaceAllString(pathRE.ReplaceAllString(line, "(FILE)"), "D"))
		}
		fmt.Fprintf(&out, "stall: %d warnings err=%v\n", len(r.Warnings), r.Err != nil)
		s.Release()

		var where []string
		for _, at := range []uint64{3, 4, 5, 6, 7, 8} {
			bs := simworld.Options{Seed: 1, BreakAt: at}
			bs.OnBreak = func(ended bool) {
				if ended {
					return
				}
				buf := make([]byte, 1<<14)
				n := runtime.Stack(buf, false)
				st := string(buf[:n])
				where = append(where, fmt.Sprintf("step%d:devframe=%v,task=%v,top=%s", at,
					strings.Contains(st, "go-dst-kit/device/") || strings.Contains(st, "oddFile"),
					strings.Contains(st, "(*Task).main"), firstUserFrame(st)))
			}
			_, s := behaveRun("", bs, behaveProg(&prog))
			s.Release()
		}
		fmt.Fprintf(&out, "breakat: %s\n", strings.Join(where, " "))
		out.WriteString(parkedProbe())
		if raceOnHere() && (handles.wrapped != handles.seen || handles.seen == 0) {
			fmt.Fprintf(&out, "HANDLES %d of %d the World handed out wrapped with race detection on, want all\n", handles.wrapped, handles.seen)
		}
		return out.String()
	})
}

// parkedProbe runs a program that leaves a goroutine blocked in a device
// call for good, and prints that goroutine's stack and what Release frees.
func parkedProbe() string {
	var out strings.Builder
	g0, _ := sched.Parked()
	s := simworld.New(simworld.Options{Seed: 1})
	s.AddMachine("main", simworld.MachineOptions{})
	var ids []string
	r := s.Run(func(w *dst.World) { parkedProg(w, &ids) })
	g, _ := sched.Parked()
	for _, gs := range goroutinesNamed(ids) {
		fmt.Fprintf(&out, "parked-stack: %s\n", funcsLayer(&out, "parked", gs))
	}
	during := len(goroutinesNamed(ids))
	s.Release()
	after := len(goroutinesNamed(ids)) // parked for good: nothing but the process's end reclaims it
	fmt.Fprintf(&out, "parked: err=%v parked=%d its goroutines: before Release %d, after %d\n", r.Err != nil, g-g0, during, after)
	return out.String()
}

func parkedProg(w *dst.World, ids *[]string) {
	ln, _ := w.Net().Listen("tcp", "localhost:0")
	w.Go(func() { // blocked in a device call for good
		*ids = append(*ids, goroutineID())
		c, _ := ln.Accept()
		b := make([]byte, 1)
		c.Read(b)
	})
	c, _ := w.Net().Dial("tcp", ln.Addr().String())
	_ = c
	w.Sleep(time.Millisecond)
}

// firstUserFrame is a stack's first function outside the runtime and the
// kit's scheduler: where a step stopped.
func firstUserFrame(st string) string {
	for _, l := range strings.Split(st, "\n") {
		if l == "" || strings.HasPrefix(l, "\t") || strings.HasPrefix(l, "goroutine ") {
			continue
		}
		if strings.HasPrefix(l, "runtime") || strings.Contains(l, "internal/sched.") {
			continue
		}
		if i := strings.LastIndex(l, "("); i > 0 && strings.HasSuffix(l, ")") {
			l = l[:i]
		}
		return l
	}
	return ""
}

// handles counts, in the probe's child, the handles worldHandle saw and
// how many of them were the World layer's wrappers.
var handles struct{ seen, wrapped int }

// worldHandle is the handle the World handed out as the probe inspects
// its type: v itself, and in the probe's child (race detection on) the
// handle under the World layer's wrapper (dst's trackrace.go), the one
// thing a program can tell race detection by (DESIGN-RACE §9, limit 6),
// counted. Interface assertions and the dst helpers are made on v
// itself: what they find is the same with race detection on.
func worldHandle(v any) any {
	if !raceOnHere() {
		return v
	}
	handles.seen++
	if u, ok := v.(interface{ Unwrap() any }); ok && strings.HasPrefix(fmt.Sprintf("%T", v), "*dst.track") {
		handles.wrapped++
		return u.Unwrap()
	}
	return v
}

// funcsLayer is funcs, and in the probe's child it sets aside the marker
// frames and the World layer's (as wpChain does) and writes a line if
// there aren't one of each: a device call through the World made inside
// its device-call marker.
func funcsLayer(out *strings.Builder, what, st string) string {
	if !raceOnHere() {
		return normFuncs(funcs(st))
	}
	var kept []string
	marks, wraps := 0, 0
	for _, fn := range strings.Split(funcs(st), " < ") {
		switch {
		case strings.HasPrefix(fn, devmarkPkg):
			if n := strings.TrimPrefix(fn, devmarkPkg); n == "Call" || n == "Go" || n == "Prog" {
				marks++
			}
		case wpRaceOnly.MatchString(fn) || wpLayer.MatchString(fn):
			wraps++
		default:
			kept = append(kept, normFrame(fn))
		}
	}
	if marks != 1 || wraps != 1 {
		fmt.Fprintf(out, "MARKERS %s: %d marker and %d World-layer frames with race detection on, want 1 and 1\n", what, marks, wraps)
	}
	return strings.Join(kept, " < ")
}

// funcs is a stack's function names, in order, without arguments or files.
func funcs(st string) string {
	var out []string
	for _, l := range strings.Split(st, "\n") {
		if l == "" || strings.HasPrefix(l, "\t") || strings.HasPrefix(l, " ") || strings.HasPrefix(l, "goroutine ") {
			continue
		}
		if i := strings.LastIndex(l, "("); i > 0 && strings.HasSuffix(l, ")") {
			l = l[:i]
		}
		if i := strings.Index(l, " in goroutine "); i > 0 {
			l = l[:i]
		}
		out = append(out, l)
	}
	return strings.Join(out, " < ")
}

// normFuncs is funcs's output with each name as normFrame writes it.
func normFuncs(fs string) string {
	parts := strings.Split(fs, " < ")
	for i, p := range parts {
		parts[i] = normFrame(p)
	}
	return strings.Join(parts, " < ")
}
