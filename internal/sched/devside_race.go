//go:build race

package sched

// Design D's race domain for the device side (devside.go), under the
// switch only. The device side's goroutines (the executors, the loop's
// device goroutine, the devices' own goroutines) run with their sync
// hidden for good, at raceDevDepth: beyond every depth a program edge's
// annotation tries (0..raceMaxDepth for a task's, the loop's and the
// sink's for a release), so nothing they do is released to a task. They
// take the baton one at a time, and pass their history on in that order
// through devTok: each acquires it as it takes the baton (and the loop's
// clock, loopTok), and merges its clock into it as it gives the baton
// back. A task's history flows in at each call (the request's token,
// released by the user half: the call happens before the device runs
// it) and at a device goroutine's spawn; nothing flows out.

import (
	"os"
	"runtime"
	"unsafe"
)

const raceDevDepth = 40

func raceDevEnter() {
	if raceSim {
		for range raceDevDepth {
			runtime.RaceDisable()
		}
	}
}

func raceDevLeave() {
	if raceSim {
		for range raceDevDepth {
			runtime.RaceEnable()
		}
	}
}

// raceDevOp runs op at the device side's depth (raceDevDepth, plus the
// nesting of the kit's own hidden regions).
func raceDevOp(op func(unsafe.Pointer), p unsafe.Pointer) {
	if raceSim && !raceNoEdges {
		raceTry(op, p, raceDevDepth, raceDevDepth+raceMaxDepth)
	}
}

func (s *Scheduler) raceDevTurn() {
	raceDevOp(runtime.RaceAcquire, unsafe.Pointer(&s.r.loopTok))
	raceDevOp(runtime.RaceAcquire, unsafe.Pointer(&s.r.devTok))
}

// devMode (DST_D_MODE, the POC's measurement knob): "" or "strict" is D
// as briefed (one device domain, history flows in, nothing out but
// ioSync); "a" adds a per-request out edge (the executor's clock at the
// request's end, acquired by the user half: the device's results); "b" is
// "a" with per-task executor domains: an executor never merges into
// devTok, so no task's history reaches another's through the device side
// (device-side races between executors are then the filter's).
var devMode = os.Getenv("DST_D_MODE")

var raceDevPerTask = raceSim && devMode == "b"
var raceDevOutEdge = raceSim && (devMode == "a" || devMode == "b")

func raceDevOut(r *devReq) {
	if raceDevOutEdge {
		raceDevOp(runtime.RaceRelease, unsafe.Pointer(&r.out))
	}
}

func raceDevResult(r *devReq) {
	if raceDevOutEdge {
		raceAtAlways(runtime.RaceAcquire, unsafe.Pointer(&r.out))
	}
}

func (s *Scheduler) raceDevYield() {
	raceDevOp(runtime.RaceReleaseMerge, unsafe.Pointer(&s.r.devTok))
	s.raceDevJoinOnly()
}

// raceDevJoinOnly merges the caller's clock into devJoin, which only
// Run's caller acquires, after the run (a device's Release, the kit's
// own post-run reads): in mode b an executor merges only there.
func (s *Scheduler) raceDevJoinOnly() {
	raceDevOp(runtime.RaceReleaseMerge, unsafe.Pointer(&s.r.devJoin))
}

// raceDevRequest: the user half's clock, for its executor (r.tok); and
// joinTok and its machine's, as a handoff would (Final checks, a
// restart), since the executor may hand the baton off in its place.
func (s *Scheduler) raceDevRequest(t *Task, r *devReq) {
	if !raceSim {
		return
	}
	raceAtAlways(runtime.RaceRelease, unsafe.Pointer(&r.tok))
	s.raceTaskJoin(t)
}

func raceDevReqTurn(r *devReq) { raceDevOp(runtime.RaceAcquire, unsafe.Pointer(&r.tok)) }

// raceDevWoke and raceDevJoin are the device side's turn at a task's
// wake and handoff, made by whichever goroutine holds the task's baton.
//
//go:norace
func (s *Scheduler) raceDevWoke(t *Task) {
	if raceSim && (t.dev.active || t.internal()) {
		s.raceDevTurn()
	}
}

//go:norace
func (s *Scheduler) raceDevJoin(t *Task) {
	if raceSim && (t.dev.active && !raceDevPerTask || t.internal()) {
		s.raceDevYield()
	} else if raceSim && t.dev.active {
		s.raceDevJoinOnly()
	}
}

// raceDevSpawned: a device's goroutine starts with its spawner's clock
// even when the spawner is on the device side (raceSpawned's depths
// don't reach it).
//
// A program's task spawned from the device side (a process a fault
// boots, on the executor of the harness's task) gets what the spawn
// would have given it on the task's own goroutine: the history of the
// task the executor runs for, held by the request's token. Nothing of
// the device side's.
//
//go:norace
func raceDevSpawned(s *Scheduler, t *Task) {
	if !raceSim {
		return
	}
	if t.internal() {
		if c := s.cur; raceDevPerTask && c != nil && c.dev.active {
			return // b: an executor's clock holds its task's history
		}
		raceDevOp(runtime.RaceRelease, unsafe.Pointer(t))
		return
	}
	if c := s.cur; c != nil && c.dev.active && c.dev.req != nil {
		t.dev.spawnTok = &c.dev.req.tok
	}
}

// raceDevFirst: a task's first acts (depth 0, before it reads anything
// recorded). A device's goroutine takes the device side's history
// (devTok: the run's setup, the device side's own), which in mode b is
// all it starts with; a program's task spawned from the device side, its
// spawning request's token. (go:norace: it reads before it has acquired.)
//
//go:norace
func raceDevFirst(t *Task) {
	if t.Machine != nil && t.Machine.Internal && t.s != nil {
		runtime.RaceAcquire(unsafe.Pointer(&t.s.r.devTok))
	}
	if t.dev.spawnTok != nil {
		runtime.RaceAcquire(unsafe.Pointer(t.dev.spawnTok))
	}
}

// raceDevSetup: Run's caller's history (the run's setup: the devices
// made, files written before Run) for the device side; raceDevJoined:
// the device side's history for Run's caller after the run.
func (s *Scheduler) raceDevSetup() { RaceReleaseMerge(unsafe.Pointer(&s.r.devTok)) }
func (s *Scheduler) raceDevJoined() {
	RaceAcquire(unsafe.Pointer(&s.r.devTok))
	RaceAcquire(unsafe.Pointer(&s.r.devJoin))
}

func raceLoopTok(s *Scheduler) unsafe.Pointer { return unsafe.Pointer(&s.r.loopTok) }

// RaceIOWrite and RaceIORead are syscall.Write's and syscall.Read's edge
// ($GOROOT/src/syscall/syscall_unix.go: race.ReleaseMerge(&ioSync)
// before a write, race.Acquire(&ioSync) after a read that returned no
// error), on the caller's goroutine, per run.
func (s *Scheduler) RaceIOWrite() { RaceReleaseMerge(unsafe.Pointer(&s.r.ioSync)) }
func (s *Scheduler) RaceIORead()  { RaceAcquire(unsafe.Pointer(&s.r.ioSync)) }
