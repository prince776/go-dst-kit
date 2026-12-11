package sched

// Design BD (the race POC): B's per-task executors, always on, with D's
// device side. Every call a task's goroutine (its "user half") makes into
// the kit runs on the task's executor, a goroutine of the kit's that
// passes for the task (Current, HeldByCaller, Reads, CurrentTask) while
// the user half waits for it:
//
//   - the scheduler's entry points and sched.Chan (racewrap.go, chan.go);
//   - every call on a device (a simulated World's FS, files, Net,
//     listeners and connections: dst/devwrap.go), whoever wrote it;
//   - device code the kit runs for a task (a fault's injection, the
//     harness's calls on the network, a lifecycle hook).
//
// A call that waits parks the executor, which hands the baton back and
// is woken as the task would be. The kit's own goroutines (the loop, a
// device's own goroutine: a task of an internal machine, an executor)
// run kit code where they are. One execution model: the routing is the
// same with and without -race; only the race annotations (bd_race.go)
// depend on the switch. It adds no step, draw or yield: each call runs
// the same code in the same order, on another goroutine.
//
// An executor can ask its user half to run a function (upCall): the
// program's callbacks inside a device call (a device's own WalkDir), a
// debugger's break, the user half's own stack for a misuse.

import (
	"context"
	"fmt"
	"sort"
	"os"
	"runtime"
	"sync/atomic"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/goid"
)

// kitRoute: always on (Design BD). Kept as a name for the call sites.
const kitRoute = true

// taskBD is a task's executor state.
type taskBD struct {
	x        atomic.Pointer[executor]
	active   bool    // its executor runs a request now (it holds the baton for the task)
	siteHint uint64  // the user half's call site, for noteSite on the executor
	req      *kitReq // the request its executor runs now (innermost)
	// spawnTok is what the task's goroutine acquires first: its spawner's
	// clock (race).
	spawnTok unsafe.Pointer
	// panicStack is the executor's stack of a panic its user half raises
	// again (a device's panic), for the PanicError.
	panicStack string
}

type executor struct {
	g        uint64
	startTok byte
	req      chan *kitReq
	done     chan struct{} // the request ended, or asks for an upcall (req.up)
	up       chan struct{} // the user half ran the upcall
	spare    kitReq        // the request reused without -race (no token outlives it)
}

type kitReq struct {
	fn       func()
	tok      byte // the user half's clock (race)
	out      byte // the executor's clock at the request's end, or at an upcall (race)
	acq      []unsafe.Pointer
	up       func() // an upcall the executor asks of the user half
	panicked bool
	pval     any
	pstack   string
	goexit   bool
}

// isX reports whether g is t's executor.
//
//go:norace
func (t *Task) isX(g uint64) bool {
	x := t.bd.x.Load()
	return x != nil && x.g == g
}

// onX reports whether the caller is t's executor running a request.
//
//go:norace
func (t *Task) onX() bool { return t.bd.active && t.isX(goid.Cheap()) }

// Kit runs fn as kit code: on the calling task's executor when the caller
// is a program task's user half holding the baton; anywhere else (the
// kit's own goroutines, setup before Run, the test after it, a goroutine
// of no run) where it is.
//
//go:norace
func (s *Scheduler) Kit(fn func()) {
	if t := s.running.Load(); t != nil && t.goidShared.Load() == goid.Cheap() && !t.internal() {
		s.kitCall(t, fn)
		return
	}
	fn()
}

// Device runs fn as device code: Kit (one executor per task runs both).
//
//go:norace
func (s *Scheduler) Device(fn func()) { s.Kit(fn) }

// OnDeviceSide reports whether the caller runs kit or device code now: a
// task's executor, a device's own goroutine, or the loop.
//
//go:norace
func (s *Scheduler) OnDeviceSide() bool {
	g := goid.Cheap()
	if t := s.running.Load(); t != nil {
		if t.isX(g) || t.internal() && t.goidShared.Load() == g {
			return true
		}
	}
	return s.looping.Load() && s.loopGoid.Load() == g
}

// kitCall is a user half's request to its executor.
//
//go:norace
func (s *Scheduler) kitCall(t *Task, fn func()) {
	if bdCount {
		bdCounts[callerName(3)+" <- "+callerName(4)]++
	}
	x := t.bd.x.Load()
	if x == nil {
		x = s.startExecutor(t)
	}
	r := newKitReq(x)
	r.fn = fn
	t.bd.panicStack = ""
	s.raceKitRequest(t, r) // the user half's clock, for its executor
	if s.opts.Pairs || s.opts.RecordSteps {
		t.bd.siteHint = callerSite()
	}
	raceOff()
	x.req <- r
	<-x.done
	for r.up != nil { // an upcall: run it here, then let the executor go on
		f := r.up
		r.up = nil
		raceOn()
		raceKitResult(r)
		f()
		s.raceKitRequest(t, r)
		raceOff()
		x.up <- struct{}{}
		<-x.done
	}
	raceOn()
	raceKitResult(r)
	goexit, panicked, pval := r.goexit, r.panicked, r.pval
	if panicked {
		t.bd.panicStack = r.pstack
	}
	freeKitReq(x, r)
	if goexit {
		runtime.Goexit()
	}
	if panicked {
		panic(pval)
	}
}

// startExecutor makes t's executor (from t's user half, sync hidden). It
// inherits the task's goroutine labels (the stall watcher's).
//
//go:norace
func (s *Scheduler) startExecutor(t *Task) *executor {
	x := &executor{req: make(chan *kitReq), done: make(chan struct{}), up: make(chan struct{})}
	started := make(chan uint64)
	RaceRelease(unsafe.Pointer(&x.startTok)) // the starter's clock, before the go statement hidden
	raceOff()
	go x.run(s, t, started)
	x.g = <-started
	registry.Store(x.g, t) // it passes for t (CurrentTask)
	t.bd.x.Store(x)
	raceOn()
	return x
}

//go:norace
func (x *executor) run(s *Scheduler, t *Task, started chan<- uint64) {
	raceFirst(unsafe.Pointer(&x.startTok)) // first, before it reads a global
	raceKitEnter(s)                        // its sync hidden for good: a domain of its own
	raceKitNote(s)
	g := goid.Cheap()
	started <- g
	var cur *kitReq
	defer func() {
		// runtime.Goexit in a request's code (the goroutine ends): the
		// user half ends too.
		if cur != nil {
			cur.goexit = true
			t.bd.active = false
			x.done <- struct{}{}
		}
		registry.CompareAndDelete(g, t)
	}()
	for r := range x.req {
		cur = r
		x.serve(s, t, r)
		cur = nil
		x.done <- struct{}{}
	}
}

// serve runs request r for t (also nested, inside an upcall).
//
//go:norace
func (x *executor) serve(s *Scheduler, t *Task, r *kitReq) {
	s.raceKitTurn(r)
	prevActive, prevReq := t.bd.active, t.bd.req
	t.bd.active, t.bd.req = true, r
	x.call(r)
	t.bd.active, t.bd.req = prevActive, prevReq
	s.raceKitOut(r)
}

// call runs r's function, keeping a panic (and its stack, the device's
// frames) for the user half.
//
//go:norace
func (x *executor) call(r *kitReq) {
	defer func() {
		if v := recover(); v != nil {
			r.panicked, r.pval, r.pstack = true, v, executorStack()
		}
	}()
	r.fn()
}

// upCall runs f on the user half of the task whose request the calling
// executor runs, and returns when it has; anything else runs f where it
// is. The user half may make kit calls meanwhile: they are served here.
//
//go:norace
func (s *Scheduler) upCall(f func()) {
	t := s.running.Load()
	if t == nil || !t.onX() {
		f()
		return
	}
	x := t.bd.x.Load()
	r := t.bd.req
	s.raceKitOut(r) // the device's results so far, for f
	r.up = f
	x.done <- struct{}{}
	for {
		select {
		case <-x.up:
			s.raceKitTurn(r) // the user half's clock after f
			return
		case nr := <-x.req: // a call f made
			x.serve(s, t, nr)
			x.done <- struct{}{}
		}
	}
}

// UpCall is upCall for dst: f is the program's (a callback a device's
// call makes), run on the caller's own goroutine.
//
//go:norace
func (s *Scheduler) UpCall(f func()) { s.upCall(f) }

// bdEnd ends t's executor as t's goroutine ends.
//
//go:norace
func (t *Task) bdEnd() {
	if x := t.bd.x.Load(); x != nil {
		raceOff()
		close(x.req)
		raceOn()
		t.bd.x.Store(nil)
	}
}

// bdParked is how many goroutines t leaves parked for good with it (its
// executor), forgetting them ([nothing-leaks]).
//
//go:norace
func (t *Task) bdParked() int {
	x := t.bd.x.Load()
	if x == nil {
		return 0
	}
	registry.CompareAndDelete(x.g, t)
	return 1
}

// bdSiteHint is the user half's call site, for noteSite on t's executor
// (whose own stack holds only the kit's and the device's frames), else 0.
//
//go:norace
func (t *Task) bdSiteHint() uint64 {
	if t.bd.active {
		return t.bd.siteHint
	}
	return 0
}

// bdStack is the user half's stack when the caller is t's executor
// running a request (a misuse's), else "".
//
//go:norace
func (s *Scheduler) bdUserStack() string {
	t := s.running.Load()
	if t == nil || !t.onX() {
		return ""
	}
	var st string
	s.upCall(func() { st = callerStackHere() })
	return st
}

// goDev starts a device's goroutine (a task of an internal machine): a
// function of its own, so a race report's creation stack tells a device
// goroutine from a program's.
func goDev(t *Task, fn func(), labels context.Context) { go t.main(fn, labels) }

// panicStack is userStack for a panic in t's goroutine: one its executor
// raised first (a device's panic, raised again by the user half) has the
// executor's frames on top.
func (t *Task) panicStack() string {
	st := userStack()
	if ps := t.bd.panicStack; ps != "" {
		t.bd.panicStack = ""
		return ps + "\n" + st
	}
	return st
}

// noescape hides p from escape analysis (as the runtime's does).
//
//go:nosplit
func noescape(p unsafe.Pointer) unsafe.Pointer {
	x := uintptr(p)
	return unsafe.Pointer(x ^ 0)
}

// forceEscape makes x escape to the heap (escape analysis sees the store;
// it never runs): a value an executor reaches through a pointer hidden
// from escape analysis (noescape) must never be on a task's stack, which
// may move.
//
//go:noinline
func forceEscape(x any) {
	if escapeNever {
		escapeSink = x
	}
}

var (
	escapeNever bool
	escapeSink  any
)

var bdCount = os.Getenv("DST_BD_COUNT") == "1"
var bdCounts = map[string]int{}

func callerName(skip int) string {
	pc, _, _, _ := runtime.Caller(skip)
	f := runtime.FuncForPC(pc)
	if f == nil {
		return "?"
	}
	return f.Name()
}

// BDCounts (measurement): kit calls by the routed function.
func BDCounts() map[string]int { return bdCounts }

func bdDump(steps uint64) {
	type kv struct {
		k string
		v int
	}
	var l []kv
	tot := 0
	for k, v := range bdCounts {
		l = append(l, kv{k, v})
		tot += v
	}
	sort.Slice(l, func(i, j int) bool { return l[i].v > l[j].v })
	fmt.Fprintf(os.Stderr, "BDCOUNT steps=%d kitcalls=%d\n", steps, tot)
	for i, e := range l {
		if i == 12 {
			break
		}
		fmt.Fprintf(os.Stderr, "BDCOUNT %8d %s\n", e.v, e.k)
	}
	clear(bdCounts)
}
