//go:build race

package sched

// Race detection under simulation (spike, Design A): the kit's own
// synchronisation is hidden from the race detector (runtime.RaceDisable),
// and the program's real happens-before edges are added back by hand
// (runtime.RaceRelease/RaceAcquire/RaceReleaseMerge). Switched on by
// DST_RACESIM=1 in a -race build; off, every hook here returns at once.
//
// Depth: RaceDisable nests (g.raceignore counts), and RaceAcquire and
// RaceRelease do nothing unless the count is 0. The annotations below
// don't know the caller's depth, so raceAt tries each depth from 0 to
// raceMaxDepth: enabling k times reaches 0 only when the depth is k, and
// the operation is skipped at every other k (the count is then above or
// below 0). The loop goroutine sits at raceLoopDepth, beyond any try:
// nothing it runs ever acquires or releases, except raceLoopRelease.

import (
	"os"
	"runtime"
	"time"
	"unsafe"
)

var raceSim = os.Getenv("DST_RACESIM") == "1"

// The runtime runs timer callbacks (a real time.Timer's send) in a race
// context per P, made the first time a timer fires there, from whichever
// goroutine runs it (runtime/time.go, timers.run: racegostart). Made from
// a goroutine whose sync is hidden (the loop, the watcher), it starts
// with an empty clock, and every timer callback then races with the
// process's init (time.Now's read of startNano vs time.init). So fire one
// timer at init, from the main goroutine, with sync seen. (One P per
// worker: GOMAXPROCS 1. With more, another P's context could still be
// made hidden.)
func init() {
	if raceSim {
		t := time.NewTimer(time.Nanosecond)
		<-t.C
	}
}

// raceNoEdges (spike measurement only) hides the kit's sync but adds no
// edge back, to show which safe programs need the added edges.
var raceNoEdges = os.Getenv("DST_RACESIM_NOEDGES") == "1"

// RaceSim reports whether the spike's race annotations are on.
func RaceSim() bool { return raceSim }

const (
	raceMaxDepth  = 6
	raceLoopDepth = 16
)

func raceOff() {
	if raceSim {
		runtime.RaceDisable()
	}
}

func raceOn() {
	if raceSim {
		runtime.RaceEnable()
	}
}

// RaceOff and RaceOn hide the calling goroutine's synchronisation between
// them (kit bookkeeping in dst). They nest.
func RaceOff() { raceOff() }
func RaceOn()  { raceOn() }

func raceAt(op func(unsafe.Pointer), p unsafe.Pointer) {
	if raceNoEdges {
		return
	}
	raceAtAlways(op, p)
}

func raceAtAlways(op func(unsafe.Pointer), p unsafe.Pointer) {
	if !raceSim || p == nil {
		return
	}
	raceTry(op, p, 0, raceMaxDepth)
}

func raceTry(op func(unsafe.Pointer), p unsafe.Pointer, from, to int) {
	for k := from; k <= to; k++ {
		for range k {
			runtime.RaceEnable()
		}
		op(p)
		for range k {
			runtime.RaceDisable()
		}
	}
}

// raceReleaseAt is raceAt for a release, which may also be the loop's: a
// release from the loop carries no task's history (it never acquires),
// so it is tried at the loop's depths too. Acquires never are.
func raceReleaseAt(op func(unsafe.Pointer), p unsafe.Pointer) {
	if raceNoEdges || !raceSim || p == nil {
		return
	}
	raceTry(op, p, 0, raceMaxDepth)
	raceTry(op, p, raceLoopDepth, raceLoopDepth+raceMaxDepth)
}

// RaceAcquire, RaceRelease and RaceReleaseMerge are the runtime's, at
// whatever depth (up to raceMaxDepth) the caller has hidden its sync.
func RaceAcquire(p unsafe.Pointer)      { raceAt(runtime.RaceAcquire, p) }
func RaceRelease(p unsafe.Pointer)      { raceReleaseAt(runtime.RaceRelease, p) }
func RaceReleaseMerge(p unsafe.Pointer) { raceReleaseAt(runtime.RaceReleaseMerge, p) }

// raceLoopEnter puts the loop goroutine (and the watcher) at
// raceLoopDepth for good: its synchronisation is never seen, and it never
// acquires, so its clock never holds any task's history.
func raceLoopEnter() {
	if raceSim {
		for range raceLoopDepth {
			runtime.RaceDisable()
		}
	}
}

// raceLoopRelease releases the loop's own clock at p, from the loop's top
// level (exactly raceLoopDepth): it carries the loop's accesses (the kit's
// state, written between steps) and no task's, as the loop never
// acquires.
func raceLoopRelease(p unsafe.Pointer) {
	if !raceSim {
		return
	}
	for range raceLoopDepth {
		runtime.RaceEnable()
	}
	runtime.RaceRelease(p)
	for range raceLoopDepth {
		runtime.RaceDisable()
	}
}

// schedRace is a scheduler's race state: loopTok carries the loop's clock
// to every task at its wake-up; joinTok gathers every task's clock at each
// handoff, for the goroutine that called Run, after it returns.
type schedRace struct {
	loopTok  byte
	joinTok  byte
	watchTok byte
	// seen is the race detector's report count (runtime.RaceErrors, the
	// process's) at the last check; owners[i] is who held the baton when
	// the process's report i+1 was made: a task, or nil for the loop. A
	// report is written by the goroutine whose access made it, before
	// that goroutine goes on, and only the baton's holder runs, so a
	// report counted between a task's wake and its handoff is that
	// task's. (The stall watcher and the sampler run beside the baton:
	// a report of theirs is put on whoever checks next. Their reports
	// are told apart by the goroutine's creation stack instead.)
	seen   int
	base   int     // the count at the run's start
	owners []*Task // owners[i]: report base+i+1's
}

func (s *Scheduler) raceWatchGoing() { raceGoing(unsafe.Pointer(&s.r.watchTok)) }
func (s *Scheduler) raceWatchFirst() { raceFirst(unsafe.Pointer(&s.r.watchTok)) }
func (s *Scheduler) raceLoopWake() {
	s.raceNoteOwner(nil)
	raceLoopRelease(unsafe.Pointer(&s.r.loopTok))
}
func (s *Scheduler) raceTaskWoke() { RaceAcquire(unsafe.Pointer(&s.r.loopTok)) }

// RaceJoinAll orders everything every task did up to its last handoff
// before the caller's next access: the harness's Final checks, which run
// once the workload is over (the kit's wait for it is hidden).
func (s *Scheduler) RaceJoinAll() { RaceAcquire(unsafe.Pointer(&s.r.joinTok)) }
func (s *Scheduler) raceTaskJoin(t *Task) {
	s.raceNoteOwner(t)
	RaceReleaseMerge(unsafe.Pointer(&s.r.joinTok))
	if t != nil && t.Machine != nil {
		RaceReleaseMerge(unsafe.Pointer(&t.Machine.r.tok))
	}
}

// machineRace is a machine's race state: tok gathers the clock of every
// task of the machine at each handoff; a restart's first task acquires it.
// A process restarts after its previous incarnation died (the kit's crash
// and restart, hidden): what the old one did happens before the new one
// starts, as an OS orders a process's exit before its supervisor's
// restart.
type machineRace struct {
	tok    byte
	reborn bool
}

func raceRestarted(m *Machine) { m.r.reborn = raceSim }

//go:norace
func raceRebornSpawn(t *Task) {
	if m := t.Machine; m != nil && m.r.reborn {
		m.r.reborn = false
		t.reborn = true
	}
}

// raceReborn runs as the task's goroutine starts (depth 0, as raceFirst).
func raceReborn(t *Task) {
	if t.reborn {
		runtime.RaceAcquire(unsafe.Pointer(&t.Machine.r.tok))
	}
}

// raceStart notes the process's report count at the run's start: reports
// before it are no task's of this run.
func (s *Scheduler) raceStart() {
	if raceSim {
		s.r.seen = runtime.RaceErrors()
		s.r.base = s.r.seen
	}
}

// raceNoteOwner gives the reports made since the last check to t (nil:
// the loop). It runs where the baton changes hands, with sync hidden or
// not: it touches only the scheduler's own fields, under the baton.
//
//go:norace
func (s *Scheduler) raceNoteOwner(t *Task) {
	if !raceSim {
		return
	}
	// A slice, not a map: the runtime's map code reports its own
	// accesses, go:norace or not.
	n := runtime.RaceErrors()
	for ; s.r.seen < n; s.r.seen++ {
		s.r.owners = append(s.r.owners, t)
	}
}

// RaceOwner is who held the baton when the process's report number i
// (1-based, in the order the race detector wrote them) was made: a task,
// or loop true for the scheduler's own goroutine; ok false if this run
// didn't see that report (made before or after the run, or with the
// switch off).
func (s *Scheduler) RaceOwner(i int) (t *Task, loop, ok bool) {
	k := i - 1 - s.r.base
	if k < 0 || k >= len(s.r.owners) {
		return nil, false, false
	}
	t = s.r.owners[k]
	return t, t == nil, true
}
func (s *Scheduler) raceRunJoined() {
	RaceAcquire(unsafe.Pointer(&s.r.loopTok))
	RaceAcquire(unsafe.Pointer(&s.r.joinTok))
}

// raceSpawned releases the spawner's clock to the new task t; t acquires
// it first (raceStarted). A go statement made with sync hidden gives the
// child nothing, so this is the spawn's edge.
func raceSpawned(t *Task) {
	if raceSim {
		raceTry(runtime.RaceRelease, unsafe.Pointer(t), 0, raceMaxDepth)
		raceTry(runtime.RaceRelease, unsafe.Pointer(t), raceLoopDepth, raceLoopDepth+raceMaxDepth)
	}
}

// raceFirst is a kit goroutine's first act, before it reads anything: a
// go statement made with sync hidden gives the child an empty clock, so
// even the package's globals would look unordered. It acquires what its
// starter released at p (raceSpawned, raceGoing). The goroutine is new,
// at depth 0; it reads no global (raceSim) first.
func raceFirst(p unsafe.Pointer) { runtime.RaceAcquire(p) }

// raceGoing releases the loop's clock at p before it starts a kit
// goroutine (the watcher, the sampler) that begins with raceFirst(p).
func raceGoing(p unsafe.Pointer) { raceReleaseAt(runtime.RaceRelease, p) }

// chanRace is a channel's race state. Edges follow Go's memory model (and
// the runtime's own instrumentation): a send happens before its receive
// completes; on a buffered channel of capacity C, the kth receive happens
// before the (k+C)th send completes; on an unbuffered one, the receive
// happens before the send completes too; a close happens before a receive
// that sees it.
//
//   - slots[i] is buffer slot i's sync address (sendx and recvx count the
//     values that entered and left the buffer); freed[i] is the address
//     holding the clock of the receive that last freed slot i.
//   - toks parallels the buffer: each buffered value's send clock.
//   - A blocked waiter (a task parked in Send, Recv or a select arm)
//     releases its own clock at the waiter's address before parking, and
//     acquires it when woken: whoever completes its operation merges into
//     it what the waiter must see.
type chanRace struct {
	slots    []byte
	freed    []unsafe.Pointer
	toks     []unsafe.Pointer
	sendx    uint64
	recvx    uint64
	closeTok byte
}

//go:norace
func (c *Chan[T]) raceInit() {
	if len(c.r.slots) == 0 {
		c.r.slots = make([]byte, c.size)
		c.r.freed = make([]unsafe.Pointer, c.size)
	}
}

// raceSendTo: the current goroutine's send completes a parked receiver r.
//
//go:norace
func (c *Chan[T]) raceSendTo(r *Waiter[T]) {
	if !raceSim {
		return
	}
	p := unsafe.Pointer(r)
	if c.size == 0 {
		RaceAcquire(p) // the receive happens before the send completes
		RaceRelease(p)
		return
	}
	c.raceInit()
	i := c.r.sendx % uint64(c.size)
	RaceAcquire(c.r.freed[i])
	RaceReleaseMerge(p)
	c.r.freed[i] = p // r's clock, with the send's: the receive's
	c.r.sendx++
	c.r.recvx++
}

// raceSendBuf: the current goroutine's send went into the buffer.
//
//go:norace
func (c *Chan[T]) raceSendBuf() {
	if !raceSim {
		return
	}
	c.raceInit()
	i := c.r.sendx % uint64(c.size)
	RaceAcquire(c.r.freed[i]) // the receive C before
	tok := unsafe.Pointer(&c.r.slots[i])
	if c.Kind&ChanTimer != 0 {
		tok = nil // a timer's send (the loop's): no edge
	} else {
		RaceRelease(tok)
	}
	c.r.toks = append(c.r.toks, tok)
	c.r.sendx++
}

// raceRecvBuf: the current goroutine took the buffer's head.
//
//go:norace
func (c *Chan[T]) raceRecvBuf() {
	if !raceSim {
		return
	}
	c.raceInit()
	RaceAcquire(c.r.toks[0])
	c.r.toks[0] = nil
	c.r.toks = c.r.toks[1:]
	i := c.r.recvx % uint64(c.size)
	p := unsafe.Pointer(&c.r.slots[i])
	RaceRelease(p)
	c.r.freed[i] = p
	c.r.recvx++
}

// raceMoveIn: after raceRecvBuf, the parked sender sw's value went into
// the freed slot; the receive happens before sw's send completes.
//
//go:norace
func (c *Chan[T]) raceMoveIn(sw *Waiter[T]) {
	if !raceSim {
		return
	}
	p := unsafe.Pointer(sw)
	RaceReleaseMerge(p)
	c.r.toks = append(c.r.toks, p)
	c.r.sendx++
}

// raceRecvFrom: the current goroutine took a parked sender's value
// (unbuffered).
//
//go:norace
func (c *Chan[T]) raceRecvFrom(sw *Waiter[T]) {
	if !raceSim {
		return
	}
	p := unsafe.Pointer(sw)
	RaceAcquire(p)
	RaceRelease(p) // the receive happens before the send completes
}

func (c *Chan[T]) raceRecvClosed() { RaceAcquire(unsafe.Pointer(&c.r.closeTok)) }
func (c *Chan[T]) raceClose()      { RaceRelease(unsafe.Pointer(&c.r.closeTok)) }

// racePark: the current goroutine is about to park as waiter w.
func (w *Waiter[T]) racePark() { RaceRelease(unsafe.Pointer(w)) }

// RaceWoke is a parked waiter's acquire once woken (a select's arm calls
// it for the arm that fired): what completed it, or the close.
//
//go:norace
func (c *Chan[T]) RaceWoke(w *Waiter[T], recv bool) {
	if !raceSim {
		return
	}
	if recv && !w.OK {
		c.raceRecvClosed()
		return
	}
	RaceAcquire(unsafe.Pointer(w))
}

// RaceErrors is the process's race report count (runtime.RaceErrors).
func RaceErrors() int { return runtime.RaceErrors() }
