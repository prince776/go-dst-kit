package corpus

// Fake = device twins (DESIGN-RACE §13): each device case whose device's
// logic matters, again with the same logic as a service fake behind a
// dst.Call wrapper, without a service host (the op runs in the caller's
// goroutine) and with one ("+svc": dsttest's Harness.Service, the op on
// the service host's serve goroutine). Race detection treats a fake as a
// device, so a twin's verdict must be its device case's, except the pairs
// pairDiffers lists with the reason. Each has a plain-Go reference: the
// same fake called directly from real goroutines.

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/racereport"
)

// fake is a service fake (test code): its methods are what a test-side
// wrapper's dst.Call runs as the op. One per case.
type fake struct {
	retain, leak bool
	mu           sync.Mutex
	kept, data   []byte
	staged       []byte
	vals         map[string]int
	fns          []func(string)
	written      bool
}

func newFake() *fake { return &fake{data: []byte("hello"), vals: map[string]int{}} }

// later runs fn after d on the op's World (a fake's own timer).
func later(ctx context.Context, d time.Duration, fn func()) {
	if w := dst.FromContext(ctx); w != nil {
		w.AfterFunc(d, fn)
		return
	}
	time.AfterFunc(d, fn)
}

// spawn runs fn on a goroutine of the op's World (a fake's own).
func spawn(ctx context.Context, fn func()) {
	if w := dst.FromContext(ctx); w != nil {
		w.Go(fn)
		return
	}
	go fn()
}

// sleep sleeps on the op's World.
func sleep(ctx context.Context, d time.Duration) {
	if w := dst.FromContext(ctx); w != nil {
		w.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (f *fake) Put(ctx context.Context, p []byte) {
	if f.retain {
		f.kept = p
	} else {
		f.kept = slices.Clone(p)
	}
}

func (f *fake) Sync(ctx context.Context) {
	n := 0
	for _, b := range f.kept {
		n += int(b)
	}
	use(n)
}

func (f *fake) Map(ctx context.Context) []byte {
	if f.leak {
		return f.data
	}
	return slices.Clone(f.data)
}

func (f *fake) ReadAll(ctx context.Context) []byte { return slices.Clone(f.data) }

func (f *fake) WriteData(ctx context.Context, p []byte) { copy(f.data, p) }

// MapScrub is Map, then a scrub of the data from the fake's timer 1ms on
// (ScrubDisk's).
func (f *fake) MapScrub(ctx context.Context) []byte {
	out := f.Map(ctx)
	later(ctx, time.Millisecond, func() { copy(f.data, "hellp") })
	return out
}

// PutBehind stages p from the fake's timer 1ms on (WriteBehindDisk's):
// the caller's buffer itself unless it copies.
func (f *fake) PutBehind(ctx context.Context, p []byte) {
	q := p
	if !f.retain {
		q = slices.Clone(p)
	}
	later(ctx, time.Millisecond, func() { f.staged = append(f.staged[:0], q...) })
}

// PutBehindGo stages p from a goroutine of the fake's (WBGoDisk's).
func (f *fake) PutBehindGo(ctx context.Context, p []byte) {
	q := p
	if !f.retain {
		q = slices.Clone(p)
	}
	spawn(ctx, func() {
		sleep(ctx, time.Millisecond)
		f.mu.Lock()
		f.staged = append(f.staged[:0], q...)
		f.mu.Unlock()
	})
}

func (f *fake) Watch(ctx context.Context, fn func(string)) { f.fns = append(f.fns, fn) }

// Touch calls the watchers from the fake's timer 1ms on (NotifyDisk's).
func (f *fake) Touch(ctx context.Context, name string) {
	fns := f.fns
	later(ctx, time.Millisecond, func() {
		for _, fn := range fns {
			fn(name)
		}
	})
}

// CopyTo writes the fake's 8 bytes to the program's writer from inside
// the op, 4 at a time (CopyDisk's WriteTo), through dst.Callback: the
// writer is the program's code.
func (f *fake) CopyTo(ctx context.Context, w io.Writer) {
	for range 2 {
		dst.Callback(ctx, func() { w.Write([]byte("abcd")) })
	}
}

// Walk calls the program's fn on two names from inside the op
// (WalkDisk's WalkDir), through dst.Callback.
func (f *fake) Walk(ctx context.Context, fn func(string)) {
	dst.Callback(ctx, func() { fn("a.txt") })
	dst.Callback(ctx, func() { fn("b.txt") })
}

func (f *fake) PutKey(ctx context.Context, k string) { f.vals[k]++ }

// LockedWrite and LockedStat hold the fake's sync.Mutex (LockDisk's).
func (f *fake) LockedWrite(ctx context.Context) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.written = true
}

func (f *fake) LockedStat(ctx context.Context) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.written
}

// client is the test-side wrapper: each method a dst.Call of the fake's
// (svc names the service: a service host's name, or one no host has), or
// in plain Go (w nil) the fake's method itself.
type client struct {
	w   *dst.World
	svc string
	f   *fake
}

func do[T any](c client, op func(ctx context.Context) T) T {
	if c.w == nil {
		return op(context.Background())
	}
	v, _ := dst.Call(c.w, context.Background(), c.svc+".op", dst.Errors{}, func(ctx context.Context) (T, error) { return op(ctx), nil })
	return v
}

func (c client) put(p []byte)    { do(c, func(ctx context.Context) int { c.f.Put(ctx, p); return 0 }) }
func (c client) sync()           { do(c, func(ctx context.Context) int { c.f.Sync(ctx); return 0 }) }
func (c client) mapped() []byte  { return do(c, c.f.Map) }
func (c client) readAll() []byte { return do(c, c.f.ReadAll) }
func (c client) writeData(p []byte) {
	do(c, func(ctx context.Context) int { c.f.WriteData(ctx, p); return 0 })
}
func (c client) mapScrub() []byte { return do(c, c.f.MapScrub) }
func (c client) putBehind(p []byte) {
	do(c, func(ctx context.Context) int { c.f.PutBehind(ctx, p); return 0 })
}
func (c client) putBehindGo(p []byte) {
	do(c, func(ctx context.Context) int { c.f.PutBehindGo(ctx, p); return 0 })
}
func (c client) watch(fn func(string)) {
	do(c, func(ctx context.Context) int { c.f.Watch(ctx, fn); return 0 })
}
func (c client) touch(name string) {
	do(c, func(ctx context.Context) int { c.f.Touch(ctx, name); return 0 })
}
func (c client) copyTo(w io.Writer) {
	do(c, func(ctx context.Context) int { c.f.CopyTo(ctx, w); return 0 })
}
func (c client) walk(fn func(string)) {
	do(c, func(ctx context.Context) int { c.f.Walk(ctx, fn); return 0 })
}
func (c client) putKey(k string) {
	do(c, func(ctx context.Context) int { c.f.PutKey(ctx, k); return 0 })
}
func (c client) lockedWrite() {
	do(c, func(ctx context.Context) int { c.f.LockedWrite(ctx); return 0 })
}
func (c client) lockedStat() bool { return do(c, c.f.LockedStat) }

// env is what a fake program runs with: its client, and the World's (or
// plain Go's) goroutines, channels, sleep and lock.
type env struct {
	c     client
	pair  func(a, b func())
	sleep func(time.Duration)
	sig   func() (send, recv func())
	lock  func() (lock, unlock func())
	group func() (gogo func(func()), wait func())
}

func simEnv(w *dst.World, svc string, f *fake) env {
	return env{
		c:     client{w: w, svc: svc, f: f},
		pair:  func(a, b func()) { wait2(w, a, b) },
		sleep: w.Sleep,
		sig: func() (func(), func()) {
			ch := dst.MakeChan[int](w, 0)
			return func() { ch.Send(1) }, func() { ch.Recv() }
		},
		lock: func() (func(), func()) {
			var mu dst.Mutex
			return mu.Lock, mu.Unlock
		},
		group: func() (func(func()), func()) {
			var wg dst.WaitGroup
			return func(fn func()) { wg.Go(w, fn) }, wg.Wait
		},
	}
}

func plainEnv(f *fake) env {
	return env{
		c:     client{f: f},
		pair:  plain2,
		sleep: time.Sleep,
		sig: func() (func(), func()) {
			ch := make(chan int)
			return func() { ch <- 1 }, func() { <-ch }
		},
		lock: func() (func(), func()) {
			var mu sync.Mutex
			return mu.Lock, mu.Unlock
		},
		group: func() (func(func()), func()) {
			var wg sync.WaitGroup
			return func(fn func()) { wg.Add(1); go func() { defer wg.Done(); fn() }() }, wg.Wait
		},
	}
}

// fakeShape is one device logic as a fake: its program over an env, and
// the device cases it twins (racy, safe).
type fakeShape struct {
	name       string
	racyTwin   string // the device case the racy fake twins ("" none)
	safeTwin   string
	racy       bool // the racy program is racy in plain Go
	setup      func(f *fake, racy bool)
	prog       func(e env, racy bool)
	planted    func(a, b racereport.Frame) bool
	noRef      bool // no plain-Go reference
	noSafeTwin bool // no safe program (the racy one has no safe device twin)
}

func isFakeFile(f racereport.Frame) bool {
	return strings.HasSuffix(f.File, "/internal/racecorpus/corpus/fakes.go")
}

// fakeCode: a frame of the fake's own methods (or a closure in one).
func fakeCode(f racereport.Frame) bool { return isFakeFile(f) && strings.Contains(f.Func, "(*fake).") }

// fakeVsProgram: the fake's code against the program's (this file's).
func fakeVsProgram(a, b racereport.Frame) bool {
	return fakeCode(a) && isFakeFile(b) && !fakeCode(b) || fakeCode(b) && isFakeFile(a) && !fakeCode(a)
}

// fakeProgBoth: both the program's code in this file.
func fakeProgBoth(a, b racereport.Frame) bool {
	return isFakeFile(a) && !fakeCode(a) && isFakeFile(b) && !fakeCode(b)
}

// fakeSame: the same function of the program's on both sides (the
// notification callback against itself).
func fakeSame(a, b racereport.Frame) bool { return fakeProgBoth(a, b) && a.Func == b.Func }

var fakeShapes = []fakeShape{
	{name: "retains-write-buf", racyTwin: "2b/disk-retains-write-buf", safeTwin: "2b/disk-retains-safe", racy: true,
		setup: func(f *fake, racy bool) { f.retain = racy }, planted: fakeVsProgram,
		prog: func(e env, racy bool) {
			buf := []byte("hello")
			send, recv := e.sig()
			e.pair(func() { e.c.put(buf); send(); copy(buf, "jello") }, func() { recv(); e.c.sync() })
		}},
	{name: "leak-program-writes", racyTwin: "2b/disk-leak-program-writes-on-builtin", safeTwin: "2b/disk-leak-program-writes-safe-on-builtin", racy: true,
		setup: func(f *fake, racy bool) { f.leak = racy }, planted: fakeVsProgram,
		prog: func(e env, racy bool) {
			data := e.c.mapped()
			e.pair(func() { copy(data, "jello") }, func() { use(e.c.readAll()) })
		}},
	{name: "leak-device-writes", racyTwin: "2b/disk-leak-device-writes-on-builtin", safeTwin: "2b/disk-leak-device-writes-safe-on-builtin", racy: true,
		setup: func(f *fake, racy bool) { f.leak = racy }, planted: fakeVsProgram,
		prog: func(e env, racy bool) {
			data := e.c.mapped()
			e.pair(func() { use(data[0]) }, func() { e.c.writeData([]byte("jello")) })
		}},
	{name: "scrub-timer-then-read", racyTwin: "rev/scrub-timer-then-read-racy", safeTwin: "rev/scrub-safe", racy: true,
		setup: func(f *fake, racy bool) { f.leak = racy }, planted: fakeVsProgram,
		prog: func(e env, racy bool) {
			data := e.c.mapScrub()
			e.sleep(5 * time.Millisecond)
			use(data[0])
		}},
	{name: "scrub-read-then-timer", racyTwin: "rev/scrub-read-then-timer-racy", racy: true, noSafeTwin: true,
		setup: func(f *fake, racy bool) { f.leak = racy }, planted: fakeVsProgram,
		prog: func(e env, racy bool) {
			data := e.c.mapScrub()
			use(data[0])
			e.sleep(5 * time.Millisecond)
		}},
	{name: "writebehind-retains", racyTwin: "rev/writebehind-retains-racy", safeTwin: "rev/writebehind-safe", racy: true,
		setup: func(f *fake, racy bool) { f.retain = racy }, planted: fakeVsProgram,
		prog: func(e env, racy bool) {
			buf := []byte("hello")
			e.c.putBehind(buf)
			copy(buf, "jello")
			e.sleep(5 * time.Millisecond)
		}},
	{name: "writebehind-goroutine", racyTwin: "aw3/writebehind-goroutine-racy", safeTwin: "aw3/writebehind-goroutine-safe", racy: true,
		setup: func(f *fake, racy bool) { f.retain = racy }, planted: fakeVsProgram,
		prog: func(e env, racy bool) {
			buf := []byte("hello")
			e.c.putBehindGo(buf)
			copy(buf, "jello")
			e.sleep(5 * time.Millisecond)
		}},
	{name: "notify-callback", racyTwin: "aw3/notify-callback-racy", safeTwin: "aw3/notify-callback-safe", racy: true,
		setup: func(f *fake, racy bool) {}, planted: fakeSame,
		prog: func(e env, racy bool) {
			b := &box{}
			var mu sync.Mutex
			e.c.watch(func(string) {
				if !racy {
					mu.Lock()
					defer mu.Unlock()
				}
				b.x++
			})
			e.pair(func() { e.c.touch("a.txt") }, func() { e.c.touch("b.txt") })
			e.sleep(5 * time.Millisecond)
		}},
	{name: "copy-fanin", racyTwin: "rev/copy-fanin-racy", safeTwin: "rev/copy-fanin-safe", racy: true,
		setup: func(f *fake, racy bool) {}, planted: fakeProgBoth,
		prog: func(e env, racy bool) {
			c := &fakeCounter{}
			if !racy {
				c.lock, c.unlock = e.lock()
			}
			e.pair(func() { e.c.copyTo(c) }, func() { e.c.copyTo(c) })
		}},
	{name: "walk-spawn", racyTwin: "rev/walkdir-spawn-racy", safeTwin: "rev/walkdir-spawn-safe", racy: true,
		setup: func(f *fake, racy bool) {}, planted: fakeProgBoth,
		prog: func(e env, racy bool) {
			b := &box{}
			lock, unlock := e.lock()
			gogo, wait := e.group()
			e.c.walk(func(string) {
				gogo(func() {
					if !racy {
						lock()
						defer unlock()
					}
					b.x++
				})
			})
			wait()
		}},
	// Two calls' ops on the fake's own map, unlocked: the fake's
	// internals (no program race), as kv-two-tasks-device-internal's
	// named device's.
	{name: "two-calls-internal", safeTwin: "2b/kv-two-tasks-device-internal", noRef: true,
		setup: func(f *fake, racy bool) {},
		prog: func(e env, racy bool) {
			e.pair(func() { e.c.putKey("a") }, func() { e.c.putKey("b") })
		}},
	// A writes b.x then the fake; B polls the fake until it sees the
	// write, then reads b.x. Each op under the fake's own sync.Mutex: in
	// Go the lock orders them (safe), unlike a disk's lock against real
	// I/O (aw2/lockdisk-write-then-stat-racy).
	{name: "locked-write-then-stat", safeTwin: "aw2/lockdisk-write-then-stat-racy",
		setup: func(f *fake, racy bool) {},
		prog: func(e env, racy bool) {
			b := &box{}
			e.pair(func() { b.x = 1; e.c.lockedWrite() }, func() {
				for !e.c.lockedStat() {
					e.sleep(time.Millisecond)
				}
				use(b.x)
			})
		}},
}

// fakeCounter is a program's io.Writer counting bytes (revCounter's),
// under its lock when it has one.
type fakeCounter struct {
	lock, unlock func()
	n            int
}

func (c *fakeCounter) Write(p []byte) (int, error) {
	if c.lock != nil {
		c.lock()
		defer c.unlock()
	}
	c.n += len(p)
	return len(p), nil
}

// plainRef is the shape's plain-Go reference: the fake called directly
// from real goroutines; nil when plain Go races in the fake's own
// internals (no reference, as for its device twin).
func (sh fakeShape) plainRef(racy bool) func() {
	if sh.noRef {
		return nil
	}
	return func() {
		f := newFake()
		sh.setup(f, racy)
		sh.prog(plainEnv(f), racy)
	}
}

// fakeCases are the twins, each without and with a service host.
func fakeCases() []corpusCase {
	var out []corpusCase
	for _, sh := range fakeShapes {
		for _, racy := range []bool{true, false} {
			if racy && !sh.racy || !racy && sh.noSafeTwin {
				continue
			}
			twin, suffix := sh.safeTwin, "-safe"
			if racy {
				twin, suffix = sh.racyTwin, "-racy"
			}
			if !sh.racy {
				suffix = ""
			}
			for _, svc := range []string{"", "+svc"} {
				name := "fake/" + sh.name + suffix + svc
				hosted := svc != ""
				out = append(out, corpusCase{name: name, kind: "fake", racy: racy, planted: sh.planted, twin: twin,
					fake: func(h *dsttest.Harness) {
						name := "local"
						if hosted {
							name = "svc"
							h.Service("svc", func(w *dst.World) { w.Sleep(time.Second) })
						}
						f := newFake()
						sh.setup(f, racy)
						h.Host("app", func(w *dst.World) { sh.prog(simEnv(w, name, f), racy) })
					},
					plain: sh.plainRef(racy)})
			}
		}
	}
	return out
}

// fakeOpts are the twins' runs: no faults, a short run.
var fakeOpts = dsttest.Options{FaultPhase: 50 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}
