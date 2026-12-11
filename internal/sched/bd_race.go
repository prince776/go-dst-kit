//go:build race

package sched

// Design BD's race domains (bd.go), under the switch only: D-b's shape
// over B's executors.
//
//   - An executor runs with its sync hidden for good, at raceKitDepth
//     (beyond every depth a program edge's annotation tries). At each
//     request it takes the run's setup and the device side's own history
//     (devTok), the loop's clock (loopTok: the loop never acquires, so no
//     task's history), and its user half's clock (the request's token: the
//     call happens before the kit runs it). At the request's end it
//     releases its clock to the request (out), which the user half
//     acquires: the call's results (a received value's memory, an error,
//     a FileInfo the device made) happen before the user half reads them.
//     It never merges into anything another task takes, so no task's
//     history reaches another task through the kit: each executor is a
//     domain of its own, a synchronous call in happens-before terms.
//   - A device's own goroutine (a task of an internal machine) runs at
//     raceKitDepth too, and passes the device side's own history on
//     (devTok), which holds no task's.
//   - The program's edges (a channel's, a WaitGroup's) are tokens the
//     user halves release and acquire themselves (racesim_race.go).
//
// The kit's goroutines take the baton one at a time, but nothing orders
// their accesses to the kit's and the devices' own memory for the race
// detector: those reports are dropped by goroutine identity
// (RaceKitPeers), the one filter rule.

import (
	"github.com/prince776/go-dst-kit/internal/goid"
	"os"
	"runtime"
	"sync"
	"unsafe"
)

const raceKitDepth = 40

// raceKitGs maps each kit goroutine of a run (its loop, executors, device
// goroutines) to the run's scheduler, for RaceKitPeers. Goroutine ids are
// never reused; a run's entries go at its Release.
var raceKitGs sync.Map

//go:norace
func raceKitNote(s *Scheduler) {
	if raceSim {
		raceKitGs.Store(goid.ID(), s)
	}
}

// RaceKitPeers reports whether goroutines g1 and g2 are both kit
// goroutines of one run: they take that run's baton in turn, so an access
// of one is never concurrent with the other's.
func RaceKitPeers(g1, g2 uint64) bool {
	a, ok1 := raceKitGs.Load(g1)
	b, ok2 := raceKitGs.Load(g2)
	return ok1 && ok2 && a == b
}

// RaceKitGoroutines lists the kit goroutines noted so far: goroutine id
// to its run's scheduler serial (the corpus prints them for the parent's
// filter).
func RaceKitGoroutines() map[uint64]uint64 {
	m := map[uint64]uint64{}
	raceKitGs.Range(func(k, v any) bool {
		m[k.(uint64)] = uint64(v.(*Scheduler).serial)
		return true
	})
	return m
}

// raceKitForget drops the run's entries (Release).
func (s *Scheduler) raceKitForget() {
	if !raceSim {
		return
	}
	raceKitGs.Range(func(k, v any) bool {
		if v == s {
			raceKitGs.Delete(k)
		}
		return true
	})
}

// raceKitEnter: an executor's or a device goroutine's sync is hidden for
// good.
//
//go:norace
func raceKitEnter(s *Scheduler) {
	if raceSim {
		for range raceKitDepth {
			runtime.RaceDisable()
		}
	}
}

// raceKitOp runs op at the kit goroutines' depth (plus the nesting of the
// kit's own hidden regions).
func raceKitOp(op func(unsafe.Pointer), p unsafe.Pointer) {
	if raceSim && !raceNoEdges {
		raceTry(op, p, raceKitDepth, raceKitDepth+raceMaxDepth)
	}
}

func (s *Scheduler) raceKitBase() {
	raceKitOp(runtime.RaceAcquire, unsafe.Pointer(&s.r.startTok))
	raceKitOp(runtime.RaceAcquire, unsafe.Pointer(&s.r.loopTok))
	raceKitOp(runtime.RaceAcquire, unsafe.Pointer(&s.r.devTok))
}

// raceKitRequest: the user half's clock, for its executor (r.tok); and
// joinTok and its machine's, as a handoff would (Final checks, a
// restart), since the executor may hand the baton off in its place.
func (s *Scheduler) raceKitRequest(t *Task, r *kitReq) {
	if !raceSim {
		return
	}
	raceAtAlways(runtime.RaceRelease, unsafe.Pointer(&r.tok))
	s.raceTaskJoin(t)
}

// raceKitTurn: the executor takes the request (and the base) as it starts
// it, or resumes it after an upcall.
//
//go:norace
func (s *Scheduler) raceKitTurn(r *kitReq) {
	if !raceSim {
		return
	}
	s.raceKitBase()
	raceKitOp(runtime.RaceAcquire, unsafe.Pointer(&r.tok))
}

// raceKitOut: the executor's clock, for its user half (r.out), and for
// Run's caller after the run (devJoin).
//
//go:norace
func (s *Scheduler) raceKitOut(r *kitReq) {
	if !raceSim || r == nil {
		return
	}
	if !raceNoOut {
		raceKitOp(runtime.RaceRelease, unsafe.Pointer(&r.out))
	}
	raceKitOp(runtime.RaceReleaseMerge, unsafe.Pointer(&s.r.devJoin))
}

// raceNoOut (measurement only, DST_BD_NOOUT=1): no out edge (D strict).
var raceNoOut = os.Getenv("DST_BD_NOOUT") == "1"

// raceKitResult: the user half takes its executor's clock as the call
// returns, and the program edges the call listed for it.
func raceKitResult(r *kitReq) {
	if !raceSim {
		return
	}
	if !raceNoOut {
		raceAtAlways(runtime.RaceAcquire, unsafe.Pointer(&r.out))
	}
	for _, p := range r.acq {
		raceAtAlways(runtime.RaceAcquire, p)
	}
	r.acq = r.acq[:0]
}

// raceKitWoke and raceKitJoin are a kit goroutine's turn at a task's wake
// and handoff, made by whichever goroutine holds the task's baton: an
// executor parked in a request, or a device's own goroutine.
//
//go:norace
func (s *Scheduler) raceKitWoke(t *Task) {
	if raceSim && (t.bd.active || t.internal()) {
		s.raceKitBase()
	}
}

//go:norace
func (s *Scheduler) raceKitJoin(t *Task) {
	if !raceSim {
		return
	}
	if t.internal() {
		raceKitOp(runtime.RaceReleaseMerge, unsafe.Pointer(&s.r.devTok)) // the device side's own
	}
	if t.bd.active || t.internal() {
		raceKitOp(runtime.RaceReleaseMerge, unsafe.Pointer(&s.r.devJoin))
	}
}

// raceKitFirst: a device goroutine's first acts (depth 0, before it reads
// anything recorded): the setup and the device side's history.
//
//go:norace
func raceKitFirst(t *Task) {
	if raceSim && t.internal() && t.s != nil {
		runtime.RaceAcquire(unsafe.Pointer(&t.s.r.devTok))
	}
}

// raceDevSetup: Run's caller's history (the run's setup: the devices
// made, files written before Run) for the kit side; raceDevJoined: the
// kit side's history for Run's caller after the run.
func (s *Scheduler) raceDevSetup() { RaceReleaseMerge(unsafe.Pointer(&s.r.devTok)) }
func (s *Scheduler) raceDevJoined() {
	RaceAcquire(unsafe.Pointer(&s.r.devTok))
	RaceAcquire(unsafe.Pointer(&s.r.devJoin))
}

// RaceIOWrite and RaceIORead are syscall.Write's and syscall.Read's edge
// ($GOROOT/src/syscall/syscall_unix.go: race.ReleaseMerge(&ioSync)
// before a write, race.Acquire(&ioSync) after a read that returned no
// error), on the caller's goroutine, per run.
func (s *Scheduler) RaceIOWrite() { RaceReleaseMerge(unsafe.Pointer(&s.r.ioSync)) }
func (s *Scheduler) RaceIORead()  { RaceAcquire(unsafe.Pointer(&s.r.ioSync)) }

// Under -race every request is new: its tokens (tok) may be held by a
// channel's state after it ends.
//
//go:norace
func newKitReq(x *executor) *kitReq { return &kitReq{} }

//go:norace
func freeKitReq(x *executor, r *kitReq) {}
