package zzprobe

// Race POC AW (not committed): observable behaviour, wrapper off vs on.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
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

func run(t *testing.T, mode string, opts simworld.Options, prog func(w *dst.World)) (simworld.Result, *simworld.Sim) {
	s := simworld.New(opts)
	s.AddMachine("main", simworld.MachineOptions{NewDisk: func(env *devenv.Env, mount string) device.Disk {
		return &oddDisk{Disk: simdisk.New(env, env.Defaults.(simdisk.Options)), env: env, mode: mode}
	}})
	return s.Run(prog), s
}

func firstLines(s string, n int) string {
	ls := strings.Split(s, "\n")
	if len(ls) > n {
		ls = ls[:n]
	}
	return strings.Join(ls, " | ")
}

func TestZZBehaviour(t *testing.T) {
	write := func(w *dst.World) {
		f, err := w.FS().OpenFile("x", os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			panic(err)
		}
		_, isOdd := f.(*oddFile)
		odd, asOK := dst.As[*oddFile](f)
		fmt.Printf("BEHAVE type-assert file: direct=%v As=%v(%T)\n", isOdd, asOK && odd != nil, f)
		c, err := w.Net().Listen("tcp", "localhost:0")
		if err == nil {
			fmt.Printf("BEHAVE listener type %T\n", c)
			acc := dst.MakeChan[net.Conn](w, 1)
			w.Go(func() { s, _ := c.Accept(); acc.Send(s) })
			cc, err := w.Net().Dial("tcp", c.Addr().String())
			if err == nil {
				_, cw := cc.(interface{ CloseWrite() error })
				_, nd := cc.(interface{ SetNoDelay(bool) error })
				_, wt := cc.(io.WriterTo)
				_, sd := c.(interface{ SetDeadline(time.Time) error })
				fmt.Printf("BEHAVE conn %T raw: CloseWrite=%v SetNoDelay=%v WriterTo=%v listener-SetDeadline=%v; helpers: SetNoDelay=%v SetAcceptDeadline=%v\n", cc, cw, nd, wt, sd, dst.SetNoDelay(cc, true), dst.SetAcceptDeadline(c, time.Time{}))
				sv, _ := acc.Recv()
				w.Go(func() { cc.Write([]byte("hello")); dst.CloseWrite(cc) })
				var b bytes.Buffer
				n, err := io.Copy(&b, sv)
				fmt.Printf("BEHAVE io.Copy conn: n=%d err=%v %q\n", n, err, b.String())
				cc.Close()
				sv.Close()
			}
			c.Close()
		}
		fi, _ := f.Stat()
		_, err = w.FS().OpenFile("missing", os.O_RDONLY, 0)
		fmt.Printf("BEHAVE results: FileInfo %T err %T unlockable=%v\n", fi, err, func() bool {
			u, e := dst.LockFile(w.FS(), "lk")
			if e == nil {
				u()
			}
			return e == nil
		}())
		f.Write([]byte("hi"))
		f.Close()
	}
	before := runtime.NumGoroutine()
	r, s := run(t, "", simworld.Options{Seed: 1}, write)
	g1, _ := sched.Parked()
	s.Release()
	time.Sleep(50 * time.Millisecond)
	fmt.Printf("BEHAVE plain: err=%v goroutines before=%d after=%d unparked-delta=%d parked=%d\n", r.Err, before, runtime.NumGoroutine(), sched.Unparked()-before, g1)

	r, _ = run(t, "panic", simworld.Options{Seed: 1}, write)
	var pe *sched.PanicError
	if errors.As(r.Err, &pe) {
		fmt.Printf("BEHAVE panic: task=%s value=%v stack-has-device=%v stack-has-program=%v\n", pe.Task, pe.Value, strings.Contains(pe.Stack, "oddFile).Write"), strings.Contains(pe.Stack, "TestZZBehaviour"))
	} else {
		fmt.Printf("BEHAVE panic: err=%v\n", firstLines(fmt.Sprint(r.Err), 2))
	}

	if pe != nil {
		fmt.Printf("BEHAVE panic-funcs: %s\n", funcs(pe.Stack))
	}
	r, _ = run(t, "misuse", simworld.Options{Seed: 1}, write)
	msg := fmt.Sprint(r.Err)
	fmt.Printf("BEHAVE misuse: first=%q has-device-frame=%v has-program-frame=%v\n", firstLines(msg, 1), strings.Contains(msg, "oddFile).Write"), strings.Contains(msg, "TestZZBehaviour"))

	fmt.Printf("BEHAVE misuse-funcs: %s\n", funcs(msg))
	r, _ = run(t, "sleep", simworld.Options{Seed: 1, StallWarn: 200 * time.Millisecond}, write)
	for _, wn := range r.Warnings {
		fmt.Printf("BEHAVE stall warning: %s\n", firstLines(wn.String(), 1))
	}
	fmt.Printf("BEHAVE stall: %d warnings err=%v\n", len(r.Warnings), r.Err != nil)

	var where []string
	var bs simworld.Options
	bs.Seed = 1
	for _, at := range []uint64{3, 4, 5, 6, 7, 8} {
		bs.BreakAt = at
		bs.OnBreak = func() {
			buf := make([]byte, 1<<14)
			n := runtime.Stack(buf, false)
			st := string(buf[:n])
			where = append(where, fmt.Sprintf("step%d:devframe=%v,task=%v,g=%v", at, strings.Contains(st, "go-dst-kit/device/") || strings.Contains(st, "oddFile"), strings.Contains(st, "(*Task).main"), strings.SplitN(st, "\n", 2)[0]))
			if os.Getenv("BEHAVE_MARK") != "" {
				fmt.Printf("BEHAVE-MARK step%d marker=%v\n", at, strings.Contains(st, "devmark.Call"))
			}
		}
		run(t, "", bs, write)
	}
	fmt.Printf("BEHAVE breakat: %s\n", strings.Join(where, " "))
}

func TestZZParked(t *testing.T) {
	before := runtime.NumGoroutine()
	s := simworld.New(simworld.Options{Seed: 1})
	s.AddMachine("main", simworld.MachineOptions{})
	r := s.Run(func(w *dst.World) {
		ln, _ := w.Net().Listen("tcp", "localhost:0")
		w.Go(func() { c, _ := ln.Accept(); b := make([]byte, 1); c.Read(b) }) // blocked in a device call for good
		c, _ := w.Net().Dial("tcp", ln.Addr().String())
		_ = c
		w.Sleep(time.Millisecond)
	})
	g, _ := sched.Parked()
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	for _, gs := range strings.Split(string(buf[:n]), "\n\n") {
		if strings.Contains(gs, "(*Task).main") {
			fmt.Printf("BEHAVE parked-stack: %s\n", funcs(gs))
		}
	}
	s.Release()
	time.Sleep(50 * time.Millisecond)
	fmt.Printf("BEHAVE parked: err=%v parked=%d numgoroutine-delta=%d unparked-delta=%d\n", r.Err != nil, g, runtime.NumGoroutine()-before, sched.Unparked()-before)
}

// funcs: a stack's function names, in order, without arguments or files.
func funcs(st string) string {
	var out []string
	for _, l := range strings.Split(st, "\n") {
		if l == "" || strings.HasPrefix(l, "\t") || strings.HasPrefix(l, " ") || strings.HasPrefix(l, "goroutine ") {
			continue
		}
		if i := strings.LastIndex(l, "("); i > 0 && strings.HasSuffix(l, ")") {
			l = l[:i]
		}
		out = append(out, l)
	}
	return strings.Join(out, " < ")
}
