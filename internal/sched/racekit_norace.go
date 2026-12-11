//go:build !race

package sched

// Design B's executors (the race POC). Under the switch, a task's call
// into the kit (a scheduler entry point, a channel operation, a device's
// Read or Write routed by dst.KitRead/KitWrite) runs on the task's
// executor, a goroutine of the kit's own, while the task's goroutine (its
// user half) waits:
//
//   - the user half releases its clock at the request's token (a fresh
//     address per request) and hands the request over with its sync
//     hidden; the executor acquires the token, the loop's clock (loopTok)
//     and the other executors' (kitTok), runs the call, and merges its
//     clock into kitTok for the loop and the next executor;
//   - the executor passes for the task (Current, HeldByCaller,
//     CurrentTask): a call that waits (Park, a device's Cond) parks the
//     executor, which hands the baton back and is woken by the loop, its
//     sync seen (the kit domain's);
//   - nothing of the executor's is released to the user half: results come
//     back through memory the user half reads uninstrumented (the
//     wrappers are go:norace), and the program edges the call implies are
//     tokens the user half acquires itself after the reply (req.acq);
//   - a panic in the call is raised again on the user half; a Goexit ends
//     both.
//
// An executor is made at a task's first call and ends with the task.

import (
	"runtime"
	"sync"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/goid"
)

// taskRace is a task's Design B state.
type taskRace struct {
	x        *executor
	xg       uint64         // x's goroutine (read through atomics: xgA)
	req      *kitReq        // the request its executor runs (the executor's only)
	rtok     unsafe.Pointer // what the task's goroutine acquires first (raceSpawned)
	siteHint uint64         // the user half's call site, for noteSite on the executor
}

type executor struct {
	g    uint64
	req  chan *kitReq
	done chan struct{}
}

type kitReq struct {
	fn       func()
	tok      *byte
	acq      []unsafe.Pointer
	panicked bool
	pval     any
	goexit   bool
}

// raceOnX reports whether the calling goroutine is t's executor.
//
//go:norace
func raceOnX(t *Task) bool {
	x := t.r.x
	return x != nil && x.g == goid.Cheap()
}

// raceIsX reports whether g is t's executor (for the identity checks).
//
//go:norace
func raceIsX(t *Task, g uint64) bool {
	if !kitRoute {
		return false
	}
	x := t.r.x
	return x != nil && x.g == g
}

// Kit runs fn as kit code: on the calling task's executor when the caller
// is a task's user half holding the baton; else where it is (the kit's
// own goroutines run kit code directly; any other goroutine with its sync
// hidden, as the spike's wrappers did).
//
//go:norace
func (s *Scheduler) Kit(fn func()) {
	if onKit() {
		fn()
		return
	}
	t := s.running.Load()
	route := t != nil && t.goidShared.Load() == goid.Cheap()
	if !route {
		fn()
		return
	}
	s.kitCall(t, fn)
}

// kitCall is a user half's request to its executor.
//
//go:norace
func (s *Scheduler) kitCall(t *Task, fn func()) {
	r := &kitReq{fn: fn, tok: new(byte)}
	if s.opts.Pairs || s.opts.RecordSteps {
		t.r.siteHint = callerSite()
	}
	x := t.r.x
	if x == nil {
		x = s.startExecutor(t)
	}
	x.req <- r
	<-x.done
	if r.goexit {
		runtime.Goexit()
	}
	if r.panicked {
		panic(r.pval)
	}
}

// startExecutor makes t's executor (from t's user half, sync hidden).
//
//go:norace
func (s *Scheduler) startExecutor(t *Task) *executor {
	x := &executor{req: make(chan *kitReq), done: make(chan struct{})}
	started := make(chan uint64)
	go x.run(t, started)
	x.g = <-started
	registry.Store(x.g, t) // it passes for t (CurrentTask)
	kitG.Store(x.g, true)
	t.r.x = x
	return x
}

//go:norace
func (x *executor) run(t *Task, started chan<- uint64) {
	g := goid.Cheap()
	started <- g
	for r := range x.req {
		t.r.req = r
		ok := x.call(r)
		t.r.req = nil
		x.done <- struct{}{}
		if !ok {
			break // a Goexit: the user half ends too
		}
	}
	kitG.Delete(g)
	if v, ok := registry.Load(g); ok && v.(*Task) == t {
		registry.Delete(g)
	}
}

// call runs r's function, keeping a panic for the user half; it reports
// false for a Goexit.
//
//go:norace
func (x *executor) call(r *kitReq) (ok bool) {
	returned := false
	defer func() {
		if returned {
			ok = true
			return
		}
		if v := recover(); v != nil {
			r.panicked, r.pval = true, v
			ok = true
			return
		}
		r.goexit = true // runtime.Goexit: re-run on the user half
		ok = false
	}()
	r.fn()
	returned = true
	return
}

// raceKitTask makes a device's own goroutine (a task of an internal
// machine: a host's devices, the network fabric) the kit's: it runs the
// device's code, which the program's calls run on the executors.
//
//go:norace
func raceKitTask(t *Task) {
	if kitRoute && t.internal() {
		kitG.Store(goid.Cheap(), true)
	}
}

// raceTaskEnd ends t's executor as t's goroutine ends.
//
//go:norace
func raceTaskEnd(t *Task) {
	if kitRoute && t.internal() {
		kitG.Delete(goid.Cheap())
	}
	if x := t.r.x; x != nil {
		close(x.req)
		t.r.x = nil
	}
}

// raceSiteHint is the user half's call site, for noteSite on t's
// executor (whose own stack holds only the kit's frames), else 0.
//
//go:norace
func raceSiteHint(t *Task) uint64 {
	if kitRoute && raceOnX(t) {
		return t.r.siteHint
	}
	return 0
}

// raceGoHide and raceGoShow hide a go statement's edge (Design B: a
// task's goroutine starts with nothing of its spawner's but the token).
func raceGoHide() {
	if kitRoute {
	}
}

func raceGoShow() {
	if kitRoute {
	}
}


// Scratch (the coordinator's B+D cost question): B's executors without
// -race, switched on by DST_B_ALWAYS=1 (racesim_norace.go's kitRoute).

type waiterRace struct{}

var kitG sync.Map

//go:norace
func onKit() bool {
	g := goid.Cheap()
	_, ok := kitG.Load(g)
	if !ok {
		_, ok = loops.Load(g)
	}
	return ok
}

func raceStartTok(t *Task) unsafe.Pointer { return nil }
func raceLoopLeave()                      {}
func (s *Scheduler) raceLoopTook()        {}

// KitAlways reports whether B's routing runs without -race (scratch).
func KitAlways() bool { return kitRoute }
