package corpus

// Race POC AW3's own corpus cases: what a real user's code or device does
// that the marker rule might get wrong. Each runs on a built-in base disk
// and a user-written one (blobfs) under the same user-style wrapper.

import (
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/racereport"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

func isAW3(f racereport.Frame) bool {
	return strings.HasSuffix(f.File, "/internal/racecorpus/corpus/aw3.go")
}
func aw3Both(a, b racereport.Frame) bool { return isAW3(a) && isAW3(b) }

// aw3Same: both sides are one function of the case's (the planted
// callback-vs-callback pair), not, say, the callback against the
// program's setup before it armed the timer.
func aw3Same(a, b racereport.Frame) bool { return isAW3(a) && isAW3(b) && a.Func == b.Func }
func aw3DevProg(a, b racereport.Frame) bool {
	return isDev(a) && isAW3(b) || isDev(b) && isAW3(a)
}

func aw3Cases() []corpusCase {
	var out []corpusCase
	for _, on := range []struct {
		sfx  string
		base baseDisk
	}{{"", builtinDisk}, {"+user", userDisk}} {
		out = append(out, aw3CasesOn(on.sfx, on.base)...)
	}
	return out
}

func aw3CasesOn(sfx string, base baseDisk) []corpusCase {
	disk := func(mk func(env *devenv.Env, d device.Disk) device.Disk) func(m *simworld.MachineOptions) {
		return func(m *simworld.MachineOptions) {
			m.NewDisk = func(env *devenv.Env, mount string) device.Disk { return mk(env, base(env)) }
		}
	}
	// A1: a write-behind device stages a Write's buffer from a goroutine
	// of its own (not a timer, as rev/writebehind): racy when it keeps the
	// program's buffer, which the program reuses.
	wbGo := func(cp bool) func(m *simworld.MachineOptions) {
		return disk(func(env *devenv.Env, d device.Disk) device.Disk {
			return &racedev.WBGoDisk{Disk: d, Env: env, Copy: cp}
		})
	}
	wbProg := func(w *dst.World) {
		f := corpusFile(w, "")
		buf := []byte("hello")
		f.Write(buf)
		copy(buf, "jello")
		w.Sleep(5 * time.Millisecond)
		f.Close()
	}
	wbPlain := func(cp bool) func() {
		return func() {
			f := racedev.NewWBGoFile(&racedev.MemFile{B: make([]byte, 5)}, func(fn func()) {
				go func() { time.Sleep(time.Millisecond); fn() }()
			}, cp)
			buf := []byte("hello")
			f.Write(buf)
			copy(buf, "jello")
			time.Sleep(5 * time.Millisecond)
		}
	}
	// A2: lazy DirEntry.Info (os's shape on Linux): the program's Info
	// call runs device code past the wrapper, unmarked, while another task
	// writes the file through the wrapper. Real Go: an lstat, no race.
	lazy := disk(func(env *devenv.Env, d device.Disk) device.Disk { return &racedev.LazyDisk{Disk: d} })
	lazyProg := func(w *dst.World) {
		corpusFileNamed(w, "a.txt", "aaaa").Close()
		wait2(w, func() {
			es, err := w.FS().ReadDir(".")
			if err != nil {
				panic(err)
			}
			for _, e := range es {
				if fi, err := e.Info(); err == nil {
					use(fi.Size())
				}
			}
		}, func() {
			f, err := w.FS().OpenFile("a.txt", os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				panic(err)
			}
			f.Write([]byte("bbbbbbbb"))
			f.Close()
		})
	}
	// A3: a device that tells the program about changes by calling the
	// program's callback from its timer (fsnotify-shaped, by callback).
	// Two writes, two timers, two callbacks bumping the program's
	// counter: unlocked (racy, as two time.AfterFunc callbacks in Go) or
	// under a sync.Mutex (safe).
	notify := disk(func(env *devenv.Env, d device.Disk) device.Disk { return racedev.NewNotifyDisk(env, d) })
	type watcher interface{ Watch(func(string)) }
	notifyProg := func(locked bool) func(w *dst.World) {
		return func(w *dst.World) {
			wt, ok := dst.As[watcher](w.FS())
			if !ok {
				panic("no watcher")
			}
			b := &box{}
			var mu sync.Mutex
			wt.Watch(func(string) {
				if locked {
					mu.Lock()
					defer mu.Unlock()
				}
				b.x++
			})
			wr := func(name string) func() {
				return func() {
					f := corpusFileNamed(w, name, "x")
					f.Close()
				}
			}
			wait2(w, wr("a.txt"), wr("b.txt"))
			w.Sleep(5 * time.Millisecond)
		}
	}
	notifyPlain := func(locked bool) func() {
		return func() {
			n := &racedev.Notifier{After: racedev.PlainAfter}
			b := &box{}
			var mu sync.Mutex
			n.Watch(func(string) {
				if locked {
					mu.Lock()
					defer mu.Unlock()
				}
				b.x++
			})
			plain2(func() { n.Touch("a.txt") }, func() { n.Touch("b.txt") })
			time.Sleep(5 * time.Millisecond)
		}
	}
	// A4: the WalkDir callback makes a device call of its own (opens and
	// reads the file) and then starts a worker: the nested call must leave
	// the callback's depth as it found it, so the worker is the program's.
	walkOpen := func(locked bool) func(w *dst.World) {
		return func(w *dst.World) {
			corpusFileNamed(w, "a.txt", "a").Close()
			corpusFileNamed(w, "b.txt", "b").Close()
			b := &box{}
			var mu dst.Mutex
			var wg dst.WaitGroup
			dst.WalkDir(w.FS(), ".", func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() && strings.HasSuffix(p, ".txt") {
					f, err := w.FS().OpenFile(p, os.O_RDONLY, 0)
					if err != nil {
						panic(err)
					}
					io.ReadAll(f)
					f.Close()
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
	walkDisk := disk(func(env *devenv.Env, d device.Disk) device.Disk { return &racedev.WalkDisk{Disk: d} })
	return []corpusCase{
		{name: "aw3/writebehind-goroutine-racy" + sfx, kind: "2b", racy: true, prog: wbProg, plain: wbPlain(false), mo: wbGo(false), planted: aw3DevProg},
		{name: "aw3/writebehind-goroutine-safe" + sfx, kind: "2b", prog: wbProg, plain: wbPlain(true), mo: wbGo(true)},
		{name: "aw3/lazy-direntry-info-safe" + sfx, kind: "special", real: true, prog: lazyProg, mo: lazy},
		{name: "aw3/notify-callback-racy" + sfx, kind: "1", racy: true, prog: notifyProg(false), plain: notifyPlain(false), mo: notify, planted: aw3Same},
		{name: "aw3/notify-callback-safe" + sfx, kind: "1", prog: notifyProg(true), plain: notifyPlain(true), mo: notify},
		{name: "aw3/walkdir-open-then-spawn-racy" + sfx, kind: "1", racy: true, real: true, prog: walkOpen(false), mo: walkDisk, planted: aw3Both},
		{name: "aw3/walkdir-open-then-spawn-safe" + sfx, kind: "1", real: true, prog: walkOpen(true), mo: walkDisk},
	}
}
