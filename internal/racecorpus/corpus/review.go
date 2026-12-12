package corpus

// Review cases (REVIEW-AW2.md), outside the 94; permanent since race POC
// AW3, which added the safe and user-device twins the review left out.

import (
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/racereport"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

func isRev(f racereport.Frame) bool {
	return strings.HasSuffix(f.File, "/internal/racecorpus/corpus/review.go")
}
func revBoth(a, b racereport.Frame) bool { return isRev(a) && isRev(b) }
func revDevProg(a, b racereport.Frame) bool {
	return isDev(a) && isRev(b) || isDev(b) && isRev(a)
}

// revCounter is a program's io.Writer that counts bytes (a progress
// meter), shared by two copies.
type revCounter struct {
	mu   *dst.Mutex
	n    int
	sink []byte
}

func (c *revCounter) Write(p []byte) (int, error) {
	if c.mu != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
	}
	c.n += len(p)
	return len(p), nil
}

func revFileNamed(w *dst.World, name, content string) dst.File {
	f, err := w.FS().OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		panic(err)
	}
	if _, err := f.Write([]byte(content)); err != nil {
		panic(err)
	}
	return f
}

func reviewCases() []corpusCase {
	walkOn := func(base baseDisk) func(m *simworld.MachineOptions) {
		return func(m *simworld.MachineOptions) {
			m.NewDisk = func(env *devenv.Env, mount string) device.Disk { return &racedev.WalkDisk{Disk: base(env)} }
		}
	}
	copyOn := func(base baseDisk) func(m *simworld.MachineOptions) {
		return func(m *simworld.MachineOptions) {
			m.NewDisk = func(env *devenv.Env, mount string) device.Disk { return &racedev.CopyDisk{Disk: base(env)} }
		}
	}
	scrubOn := func(base baseDisk, leak bool) func(m *simworld.MachineOptions) {
		return func(m *simworld.MachineOptions) {
			m.NewDisk = func(env *devenv.Env, mount string) device.Disk {
				return &racedev.ScrubDisk{Disk: base(env), Env: env, Leak: leak}
			}
		}
	}
	// R1: the program's WalkDir callback starts a worker per file (a
	// parallel walk); the workers bump a shared count, unlocked (racy)
	// or under a dst.Mutex (safe).
	walk := func(locked bool) func(w *dst.World) {
		return func(w *dst.World) {
			revFileNamed(w, "a.txt", "a").Close()
			revFileNamed(w, "b.txt", "b").Close()
			b := &box{}
			var mu dst.Mutex
			var wg dst.WaitGroup
			dst.WalkDir(w.FS(), ".", func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() && strings.HasSuffix(p, ".txt") {
					wg.Go(w, func() {
						if locked {
							mu.Lock()
							defer mu.Unlock()
						}
						b.x++
					})
				}
				return nil
			})
			wg.Wait()
		}
	}
	// R2: two tasks io.Copy two files into one progress counter; the
	// files' WriterTo calls the counter's Write from inside the device.
	fanin := func(locked bool) func(w *dst.World) {
		return func(w *dst.World) {
			revFileNamed(w, "a.txt", "aaaaaaaa").Close()
			revFileNamed(w, "b.txt", "bbbbbbbb").Close()
			c := &revCounter{}
			if locked {
				c.mu = &dst.Mutex{}
			}
			cp := func(name string) func() {
				return func() {
					f, err := w.FS().OpenFile(name, os.O_RDONLY, 0)
					if err != nil {
						panic(err)
					}
					io.Copy(c, f)
					f.Close()
				}
			}
			wait2(w, cp("a.txt"), cp("b.txt"))
		}
	}
	// R3: the device's timer writes memory it leaked (MmapRead); the
	// program reads it after sleeping past the timer (racy: a sleep is no
	// synchronisation), or before the timer fires.
	scrubAfter := func(w *dst.World) {
		f := corpusFile(w, "hello")
		data, _, _ := dst.MmapRead(f)
		w.Sleep(5 * time.Millisecond)
		use(data[0])
		f.Close()
	}
	scrubBefore := func(w *dst.World) {
		f := corpusFile(w, "hello")
		data, _, _ := dst.MmapRead(f)
		use(data[0])
		w.Sleep(5 * time.Millisecond)
		f.Close()
	}
	scrubPlain := func(leak, before bool) func() {
		return func() {
			f := racedev.NewScrubFile(&racedev.MemFile{B: []byte("hello")}, leak)
			data, _, _ := f.(interface {
				MmapRead() ([]byte, func() error, error)
			}).MmapRead()
			if before {
				use(data[0])
				time.Sleep(5 * time.Millisecond)
			} else {
				time.Sleep(5 * time.Millisecond)
				use(data[0])
			}
		}
	}
	// R4: a Write parked on a full window is woken by the peer's Read
	// (in simnet a dst.Cond Broadcast from the reader's device call). In
	// Go nothing orders the reader's earlier write before the writer's
	// later read.
	window := func(safe bool) func(w *dst.World) {
		return func(w *dst.World) {
			c, s := corpusConn(w)
			b := &box{}
			done := dst.MakeChan[int](w, 1)
			const n = 8 << 20
			wait2(w, func() {
				b.x = 1
				if safe {
					done.Send(1)
				}
				io.ReadFull(s, make([]byte, n))
			}, func() {
				c.Write(make([]byte, n))
				if safe {
					done.Recv()
				}
				use(b.x)
			})
			c.Close()
			s.Close()
		}
	}
	return []corpusCase{
		{name: "rev/walkdir-spawn-racy", kind: "1", racy: true, real: true, prog: walk(false), mo: walkOn(builtinDisk), planted: revBoth},
		{name: "rev/walkdir-spawn-safe", kind: "1", real: true, prog: walk(true), mo: walkOn(builtinDisk)},
		{name: "rev/walkdir-spawn-racy+user", kind: "1", racy: true, real: true, prog: walk(false), mo: walkOn(userDisk), planted: revBoth},
		{name: "rev/walkdir-spawn-safe+user", kind: "1", real: true, prog: walk(true), mo: walkOn(userDisk)},
		{name: "rev/walkdir-spawn-plain-builtin-racy", kind: "1", racy: true, real: true, prog: walk(false), planted: revBoth},
		{name: "rev/copy-fanin-racy", kind: "1", racy: true, real: true, prog: fanin(false), mo: copyOn(builtinDisk), planted: revBoth},
		{name: "rev/copy-fanin-safe", kind: "1", real: true, prog: fanin(true), mo: copyOn(builtinDisk)},
		{name: "rev/copy-fanin-racy+user", kind: "1", racy: true, real: true, prog: fanin(false), mo: copyOn(userDisk), planted: revBoth},
		{name: "rev/copy-fanin-safe+user", kind: "1", real: true, prog: fanin(true), mo: copyOn(userDisk)},
		{name: "rev/copy-fanin-plain-builtin-racy", kind: "1", racy: true, real: true, prog: fanin(false), planted: revBoth},
		{name: "rev/scrub-timer-then-read-racy", kind: "2b", racy: true, prog: scrubAfter, plain: scrubPlain(true, false), mo: scrubOn(builtinDisk, true), planted: revDevProg},
		{name: "rev/scrub-timer-then-read-racy+user", kind: "2b", racy: true, prog: scrubAfter, plain: scrubPlain(true, false), mo: scrubOn(userDisk, true), planted: revDevProg},
		{name: "rev/scrub-read-then-timer-racy", kind: "2b", racy: true, prog: scrubBefore, plain: scrubPlain(true, true), mo: scrubOn(builtinDisk, true), planted: revDevProg},
		{name: "rev/scrub-read-then-timer-racy+user", kind: "2b", racy: true, prog: scrubBefore, plain: scrubPlain(true, true), mo: scrubOn(userDisk, true), planted: revDevProg},
		{name: "rev/scrub-safe", kind: "2b", prog: scrubAfter, plain: scrubPlain(false, false), mo: scrubOn(builtinDisk, false)},
		{name: "rev/scrub-safe+user", kind: "2b", prog: scrubAfter, plain: scrubPlain(false, false), mo: scrubOn(userDisk, false)},
		{name: "rev/net-window-wake-racy", kind: "1d", racy: true, real: true, prog: window(false), planted: revBoth},
		{name: "rev/net-window-wake-safe", kind: "1d", real: true, prog: window(true)},
		{name: "rev/net-window-wake-racy+user", kind: "1d", racy: true, real: true, prog: window(false), userNet: true, planted: revBoth},
		{name: "rev/net-window-wake-safe+user", kind: "1d", real: true, prog: window(true), userNet: true},
	}
}

func reviewCases2() []corpusCase {
	on := func(base baseDisk, cp bool) func(m *simworld.MachineOptions) {
		return func(m *simworld.MachineOptions) {
			m.NewDisk = func(env *devenv.Env, mount string) device.Disk {
				return &racedev.LoopScrubDisk{Disk: base(env), Env: env, Copy: cp}
			}
		}
	}
	prog := func(before bool) func(w *dst.World) {
		return func(w *dst.World) {
			f := corpusFile(w, "hello")
			w.Sleep(time.Millisecond)
			data, _, _ := dst.MmapRead(f)
			if before {
				use(data[0])
			}
			w.Sleep(5 * time.Millisecond)
			if !before {
				use(data[0])
			}
			f.Close()
		}
	}
	plain := func(before, cp bool) func() {
		return func() {
			f := racedev.NewLoopScrubFile(&racedev.MemFile{B: []byte("hello")}, racedev.PlainAfter, cp)
			time.Sleep(time.Millisecond)
			data, _, _ := f.(interface {
				MmapRead() ([]byte, func() error, error)
			}).MmapRead()
			if before {
				use(data[0])
			}
			time.Sleep(5 * time.Millisecond)
			if !before {
				use(data[0])
			}
		}
	}
	return []corpusCase{
		{name: "rev/loopscrub-timer-then-read-racy", kind: "2b", racy: true, prog: prog(false), plain: plain(false, false), mo: on(builtinDisk, false), planted: revDevProg},
		{name: "rev/loopscrub-timer-then-read-racy+user", kind: "2b", racy: true, prog: prog(false), plain: plain(false, false), mo: on(userDisk, false), planted: revDevProg},
		{name: "rev/loopscrub-read-then-timer-racy", kind: "2b", racy: true, prog: prog(true), plain: plain(true, false), mo: on(builtinDisk, false), planted: revDevProg},
		{name: "rev/loopscrub-read-then-timer-racy+user", kind: "2b", racy: true, prog: prog(true), plain: plain(true, false), mo: on(userDisk, false), planted: revDevProg},
		{name: "rev/loopscrub-safe", kind: "2b", prog: prog(false), plain: plain(false, true), mo: on(builtinDisk, true)},
		{name: "rev/loopscrub-safe+user", kind: "2b", prog: prog(false), plain: plain(false, true), mo: on(userDisk, true)},
	}
}

func reviewCases3() []corpusCase {
	on := func(base baseDisk, cp bool) func(m *simworld.MachineOptions) {
		return func(m *simworld.MachineOptions) {
			m.NewDisk = func(env *devenv.Env, mount string) device.Disk {
				return &racedev.WriteBehindDisk{Disk: base(env), Env: env, Copy: cp}
			}
		}
	}
	prog := func(w *dst.World) {
		f := corpusFile(w, "")
		buf := []byte("hello")
		f.Write(buf)
		copy(buf, "jello")
		w.Sleep(5 * time.Millisecond)
		f.Close()
	}
	plain := func(cp bool) func() {
		return func() {
			f := racedev.NewWriteBehindFile(&racedev.MemFile{B: make([]byte, 5)}, racedev.PlainAfter, cp)
			buf := []byte("hello")
			f.Write(buf)
			copy(buf, "jello")
			time.Sleep(5 * time.Millisecond)
		}
	}
	return []corpusCase{
		{name: "rev/writebehind-retains-racy", kind: "2b", racy: true, prog: prog, plain: plain(false), mo: on(builtinDisk, false), planted: revDevProg},
		{name: "rev/writebehind-retains-racy+user", kind: "2b", racy: true, prog: prog, plain: plain(false), mo: on(userDisk, false), planted: revDevProg},
		{name: "rev/writebehind-safe", kind: "2b", prog: prog, plain: plain(true), mo: on(builtinDisk, true)},
		{name: "rev/writebehind-safe+user", kind: "2b", prog: prog, plain: plain(true), mo: on(userDisk, true)},
	}
}
