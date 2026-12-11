package sched

// Design D (the race POC): devices run on the kit's side, like a kernel.
// Every call into a device (a dst.FS or dst.Net device's methods, its
// lifecycle hooks, its timers, the faults the harness injects into it)
// runs on a device-side goroutine, whoever wrote the device:
//
//   - from a task's goroutine: on the task's executor, a goroutine of the
//     kit's that passes for the task (Current, HeldByCaller, CurrentTask)
//     while the task's own goroutine (its user half) waits for it. A call
//     that waits (a device's Cond, a Sleep) parks the executor, which
//     hands the baton back and is woken as the task would be;
//   - from the loop (a device's timer, a crash a runner's timer makes, a
//     check between steps that asks a device something): on the loop's
//     device goroutine (devLoop), which passes for the loop meanwhile;
//   - from device-side code (an executor, the devLoop, a device's own
//     goroutine: a task of an internal machine): where it is;
//   - from anywhere else (setup before Run, the test after it, a
//     goroutine of no run): where it is.
//
// The routing is always on, with and without -race: the program sees the
// same execution either way. It adds no step, draw or yield: each device
// call runs the same code in the same order, on another goroutine. Under
// the race switch (devside_race.go) the device side is one domain of its
// own: its goroutines take the baton in turn and pass their history on
// to each other (devTok), the history of a task's goroutine flows in at
// each call (the call happens before the device runs it), and nothing
// flows out: a task never acquires anything of the device side's. Only
// Go's own I/O edge (syscall.Write's ReleaseMerge(&ioSync), a successful
// Read's Acquire) is added, by the caller, between tasks.

import (
	"context"
	"runtime"
	"sync/atomic"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/goid"
)

// taskDev is a task's device side.
type taskDev struct {
	x        atomic.Pointer[executor]
	active   bool    // its executor runs a request now (it holds the baton for the task)
	siteHint uint64  // the user half's call site, for noteSite on the executor
	req      *devReq // the request its executor runs now
	// spawnTok, for a program's task spawned from the device side (a
	// process a fault boots): the spawning request's token, which holds
	// the history of the task the request runs for (race).
	spawnTok *byte
}

type executor struct {
	g        uint64
	startTok byte
	req      chan *devReq
	done     chan struct{}
}

type devReq struct {
	fn       func()
	tok      byte // the user half's clock (race)
	out      byte // the executor's clock at the request's end (race, DST_D_MODE a and b)
	panicked bool
	pval     any
	goexit   bool
}

// isX reports whether g is t's executor.
//
//go:norace
func (t *Task) isX(g uint64) bool {
	x := t.dev.x.Load()
	return x != nil && x.g == g
}

// Device runs fn as device code, on a device-side goroutine (see above).
//
//go:norace
func (s *Scheduler) Device(fn func()) {
	g := goid.Cheap()
	if t := s.running.Load(); t != nil {
		if t.isX(g) {
			fn()
			return
		}
		if t.goidShared.Load() == g {
			if t.internal() { // a device's own goroutine
				fn()
				return
			}
			s.devCall(t, fn)
			return
		}
	}
	if s.looping.Load() && s.loopGoid.Load() == g {
		if k := s.dl; k != nil && k.g == g {
			fn()
			return
		}
		s.devLoopCall(fn)
		return
	}
	fn()
}

// OnDeviceSide reports whether the caller runs device code now: a task's
// executor, the loop's device goroutine, or a device's own goroutine.
//
//go:norace
func (s *Scheduler) OnDeviceSide() bool {
	g := goid.Cheap()
	if t := s.running.Load(); t != nil {
		if t.isX(g) || t.internal() && t.goidShared.Load() == g {
			return true
		}
	}
	k := s.dl
	return k != nil && s.looping.Load() && s.loopGoid.Load() == g && k.g == g
}

// devCall is a user half's request to its executor.
//
//go:norace
func (s *Scheduler) devCall(t *Task, fn func()) {
	r := &devReq{fn: fn}
	s.raceDevRequest(t, r) // the user half's clock, for the device side
	if s.opts.Pairs || s.opts.RecordSteps {
		t.dev.siteHint = callerSite()
	}
	raceOff()
	x := t.dev.x.Load()
	if x == nil {
		x = s.startExecutor(t)
	}
	x.req <- r
	<-x.done
	raceOn()
	raceDevResult(r)
	if r.goexit {
		runtime.Goexit()
	}
	if r.panicked {
		panic(r.pval)
	}
}

// startExecutor makes t's executor (from t's user half, sync hidden). It
// inherits the task's goroutine labels (the stall watcher's).
//
//go:norace
func (s *Scheduler) startExecutor(t *Task) *executor {
	x := &executor{req: make(chan *devReq), done: make(chan struct{})}
	started := make(chan uint64)
	RaceRelease(unsafe.Pointer(&x.startTok)) // the starter's clock, before the go statement hidden
	go x.run(s, t, started)
	x.g = <-started
	registry.Store(x.g, t) // it passes for t (CurrentTask)
	t.dev.x.Store(x)
	return x
}

//go:norace
func (x *executor) run(s *Scheduler, t *Task, started chan<- uint64) {
	raceFirst(unsafe.Pointer(&x.startTok)) // first, before it reads a global
	raceDevEnter()                         // the device side's goroutines run with their sync hidden for good
	g := goid.Cheap()
	started <- g
	var cur *devReq
	defer func() {
		// runtime.Goexit in a request's code (the goroutine ends): the
		// user half ends too.
		if cur != nil {
			cur.goexit = true
			t.dev.active = false
			x.done <- struct{}{}
		}
		registry.CompareAndDelete(g, t)
	}()
	for r := range x.req {
		cur = r
		s.raceDevTurn()
		raceDevReqTurn(r)
		t.dev.active, t.dev.req = true, r
		x.call(r)
		t.dev.active, t.dev.req = false, nil
		raceDevOut(r)
		if !raceDevPerTask {
			s.raceDevYield()
		} else {
			s.raceDevJoinOnly()
		}
		cur = nil
		x.done <- struct{}{}
	}
}

// call runs r's function, keeping a panic for the user half.
//
//go:norace
func (x *executor) call(r *devReq) {
	defer func() {
		if v := recover(); v != nil {
			r.panicked, r.pval = true, v
		}
	}()
	r.fn()
}

// devEnd ends t's executor as t's goroutine ends.
//
//go:norace
func (t *Task) devEnd() {
	if x := t.dev.x.Load(); x != nil {
		raceOff()
		close(x.req)
		raceOn()
		t.dev.x.Store(nil)
	}
}

// devParked is how many goroutines t's device side leaves parked for
// good with it (its executor), forgetting them ([nothing-leaks]).
//
//go:norace
func (t *Task) devParked() int {
	x := t.dev.x.Load()
	if x == nil {
		return 0
	}
	registry.CompareAndDelete(x.g, t)
	return 1
}

// devSiteHint is the user half's call site, for noteSite on t's executor
// (whose own stack holds only the kit's and the device's frames), else 0.
//
//go:norace
func (t *Task) devSiteHint() uint64 {
	if t.dev.active {
		return t.dev.siteHint
	}
	return 0
}

// devLoop is the loop's device goroutine: it runs device code the loop
// calls (a device's timer), passing for the loop meanwhile.
type devLoop struct {
	g        uint64
	startTok byte
	job      chan func()
	done     chan devLoopRes
}

type devLoopRes struct {
	panicked bool
	pval     any
	stack    string
	goexit   bool
}

//go:norace
func (s *Scheduler) devLoopCall(fn func()) {
	RaceRelease(raceLoopTok(s)) // the loop's clock now (from the loop's top level only)
	raceOff()
	k := s.dl
	if k == nil {
		k = &devLoop{job: make(chan func()), done: make(chan devLoopRes)}
		started := make(chan uint64)
		RaceRelease(unsafe.Pointer(&k.startTok))
		go k.run(s, started)
		k.g = <-started
		loops.Store(k.g, s)
		s.dl = k
	}
	prev := s.loopGoid.Load()
	s.loopGoid.Store(k.g)
	k.job <- fn
	res := <-k.done
	s.loopGoid.Store(prev)
	s.raceNoteOwner(nil)
	if res.goexit {
		loops.Delete(k.g)
		s.dl = nil
	}
	raceOn()
	if res.goexit {
		runtime.Goexit() // as it would have on the loop
	}
	if res.panicked {
		s.devPanicStack = res.stack
		panic(res.pval)
	}
}

//go:norace
func (k *devLoop) run(s *Scheduler, started chan<- uint64) {
	raceFirst(unsafe.Pointer(&k.startTok))
	raceDevEnter()
	started <- goid.Cheap()
	running := false
	defer func() {
		if running {
			k.done <- devLoopRes{goexit: true}
		}
	}()
	for fn := range k.job {
		running = true
		s.raceDevTurn()
		res := k.call(fn)
		s.raceDevYield()
		running = false
		k.done <- res
	}
}

//go:norace
func (k *devLoop) call(fn func()) (res devLoopRes) {
	defer func() {
		if v := recover(); v != nil {
			res = devLoopRes{panicked: true, pval: v, stack: userStack()}
		}
	}()
	fn()
	return
}

// devLoopStop ends the loop's device goroutine, as Run ends.
//
//go:norace
func (s *Scheduler) devLoopStop() {
	if k := s.dl; k != nil {
		raceOff()
		close(k.job)
		raceOn()
		loops.Delete(k.g)
		s.dl = nil
	}
}

// goDev starts a device's goroutine (a task of an internal machine): a
// function of its own, so a race report's creation stack tells a device
// goroutine from a program's.
func goDev(t *Task, fn func(), labels context.Context) { go t.main(fn, labels) }
