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
	"sync"
	"time"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/goid"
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
	if raceLoopSeen && isLoopG() {
		return // AW2-L (BD-2's): the loop, at depth 0, makes no program edge
	}
	if raceAWDevHideKit && isHidG() {
		return // AW2-c': no program edge from inside a device call
	}
	raceTry(op, p, 0, raceMaxDepth)
}

// raceLoopSeen (race POC AW2-L, DST_AW_LOOPSEEN=1; BD-2's change ported):
// the loop's and the watcher's own sync is seen (they run at depth 0, not
// raceLoopDepth), so a real lock between two runs' loops orders their
// accesses, and a run's loop is ordered after the previous run's through
// Run's caller. The loop still never acquires a task's clock: its
// program-edge annotations are skipped (isLoopG), and everything it
// shares with a task's goroutine is hidden on the task's side (the kit's
// entry points; device calls under AW2-c).
var raceLoopSeen = os.Getenv("DST_AW_LOOPSEEN") == "1"

//go:norace
func isLoopG() bool {
	runtime.RaceDisable()
	_, ok := loops.Load(goid.Cheap())
	runtime.RaceEnable()
	return ok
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
	if raceAWDevHideKit && isHidG() {
		return // AW2-c'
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
	if raceSim && !raceLoopSeen {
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
	if raceLoopSeen {
		runtime.RaceRelease(p)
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
	sinkTok  byte // the loop's clock, for the sink at each callback
	endTok   byte // the sink's clock, for Run's caller
	sink     *raceSink
	ioSync   byte // race POC AW: syscall's ioSync, per run
	devTok   byte // race POC AW-2: every device call's history (DST_AW_TOKEN=1)
	timerTok byte // race POC AW2-a: device calls' clocks, for device timers (DST_AW_TIMERTOK=1)
	polled   int  // the report count at the last racePoll
	noJoin   bool // race POC AW3-T: the sink's next job takes no task's clock (joinTok)
	// queues stands for Scheduler.queues under the switch: the runtime
	// instruments a map's own code (go:norace or not), and every task's
	// Lock/Unlock/Wait touches the map, so each pair of tasks would be a
	// race the detector finds (and pays for) and the filter drops. A list
	// in go:norace code isn't instrumented. Keys with no waiter are
	// removed, so it holds the keys being waited on now.
	queues []raceQueue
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

// RaceIOWrite and RaceIORead are syscall.Write's and syscall.Read's
// edge ($GOROOT/src/syscall/syscall_unix.go:182-250: ReleaseMerge(&ioSync)
// before a write, Acquire(&ioSync) after a read that returned no error),
// on the caller's goroutine, per run (race POC AW's World layer).
func (s *Scheduler) RaceIOWrite() { RaceReleaseMerge(unsafe.Pointer(&s.r.ioSync)) }
func (s *Scheduler) RaceIORead()  { RaceAcquire(unsafe.Pointer(&s.r.ioSync)) }

// raceAWSink (race POC AW-3, DST_AW_SINK=1): a device's timer callback
// runs on the sink, not on the loop. The sink acquires every task's clock
// (joinTok) before each callback and never releases to a task, so a
// task's device access before the timer is ordered before the timer's,
// and no task gains another's history. Without it the loop runs the
// callback, and every such pair is a report the filter then drops.
var raceAWSink = os.Getenv("DST_AW_SINK") == "1"

// DevTimer runs a device's timer callback fn (devenv.Env.After) as
// device code: on the sink under AW-3, else here, on the loop.
//
//go:norace
func (s *Scheduler) DevTimer(fn func()) {
	if raceSim && raceAWTimerTok {
		if raceLoopSeen {
			runtime.RaceAcquire(unsafe.Pointer(&s.r.timerTok))
		} else {
			raceAtDepth(raceLoopDepth, runtime.RaceAcquire, unsafe.Pointer(&s.r.timerTok))
		}
	}
	if raceSim && raceAWSink && !raceNoSink {
		owner := s.cbOwner
		s.onSink(func() { s.callback("", owner, func() { devmark.Call(s, fn) }) })
		return
	}
	devmark.Call(s, fn)
}

// raceAW3Timer (race POC AW3-T, DST_AW3_TIMERGO=1, a measurement): a
// device's timer callback runs on the sink, as Go runs an AfterFunc
// callback on a goroutine of its own, with Go's timer edge and no other:
// the goroutine that armed it released a token of the timer's own as it
// armed it (DevArm: $GOROOT/src/runtime/time.go's racerelease in newTimer
// and Reset, raceacquirectx in unlockAndRun), and the callback acquires
// it. The sink takes the loop's clock (no task's history, under L) and,
// for these jobs, not joinTok; it never releases to a task. So the
// callback's writes aren't ordered before the tasks' later steps
// (REVIEW-AW2 F2), and what the arming task did before arming is ordered
// before the callback (a program's callback a device calls from its
// timer).
var raceAW3Timer = os.Getenv("DST_AW3_TIMERGO") == "1" || raceAW3TimerTok

// raceAW3TimerTok (race POC AW3-TT, DST_AW3_TIMERTOK=1, a cost
// measurement on top of AW3-T): instead of a token per timer, every
// task's device call release-merges into the run's timer token as it
// ends (AW2-a's token), and a device timer's callback on the sink
// acquires it (no allocation or release at arming). AW2-a leaked it through the
// loop's clock to every woken task; on the sink, which never releases to
// a task, it orders only device timers after earlier device calls.
var raceAW3TimerTok = os.Getenv("DST_AW3_TIMERTOK") == "1"

// DevArm is called by the goroutine arming a device timer, under the
// switch: the timer's token, released now (AW3-T), or nil.
//
//go:norace
func (s *Scheduler) DevArm() *byte {
	if !raceSim || !raceAW3Timer {
		return nil
	}
	if raceAW3TimerTok {
		// AW3-TT: one run-wide token, which every task's device call
		// release-merges into as it ends (DevLeave); no edge here.
		return &s.r.timerTok
	}
	tok := new(byte)
	RaceRelease(unsafe.Pointer(tok))
	return tok
}

// DevTimerArmed is DevTimer for a timer DevArm armed.
//
//go:norace
func (s *Scheduler) DevTimerArmed(tok *byte, fn func()) {
	if tok == nil || raceNoSink {
		s.DevTimer(fn)
		return
	}
	owner := s.cbOwner
	s.r.noJoin = true
	s.onSink(func() {
		raceAtDepth(raceSinkDepth, runtime.RaceAcquire, unsafe.Pointer(tok))
		s.callback("", owner, func() { devmark.Call(s, fn) })
	})
	s.r.noJoin = false
}

// raceAWToken (race POC AW-2, a measurement): a device call acquires the
// run's device token as it starts and release-merges it as it ends (D-a's
// shape), so device code is ordered by edges instead of the filter.
var raceAWToken = os.Getenv("DST_AW_TOKEN") == "1"

func (s *Scheduler) raceDevTokAcquire() {
	if raceSim && raceAWToken {
		RaceAcquire(unsafe.Pointer(&s.r.devTok))
	}
}

func (s *Scheduler) raceDevTokRelease() {
	if raceSim && raceAWToken {
		RaceReleaseMerge(unsafe.Pointer(&s.r.devTok))
	}
}

// raceAWTimerTok (race POC AW2-a, a measurement): a task's device call
// release-merges its clock into the run's timer token as it ends, and a
// device's timer callback on the loop acquires it first, so the task's
// device accesses are ordered before the timer's (most of the reports AW
// drops). The loop's clock then holds tasks' histories, and it gives it
// to every task at its wake-up (loopTok): the measurement of that leak.
var raceAWTimerTok = os.Getenv("DST_AW_TIMERTOK") == "1"

func (s *Scheduler) raceTimerTokRelease() {
	if raceSim && (raceAWTimerTok || raceAW3TimerTok) {
		RaceReleaseMerge(unsafe.Pointer(&s.r.timerTok))
	}
}

// raceAWDevHide (race POC AW2-c, DST_AW_DEVHIDE=1): a program task's
// device call runs with its synchronisation hidden, beyond the depth any
// annotation tries (raceDevHideDepth > raceMaxDepth): neither the real
// sync a device uses (a sync.Mutex, a channel) nor the kit's program
// edges for the World's primitives it uses (dst.Mutex, Chan, Cond) make
// an edge into or out of the task while it is in device code. So no
// task's history reaches another task through a device: only ioSync,
// recorded on the caller outside the call, as syscall.Read and Write do.
// As the call ends, the task acquires the loop's clock (which holds no
// task's history): a wake inside the call skipped it.
var raceAWDevHide = os.Getenv("DST_AW_DEVHIDE") == "1"

// raceAWDevHideKit (AW2-c', DST_AW_DEVHIDE=kit): only the kit's own
// program edges (the World's primitives used inside a device call) are
// skipped; the device's real sync (a sync.Mutex, a sync.Pool's own
// annotations) stays seen. The task's goroutine is noted in hidG.
var raceAWDevHideKit = os.Getenv("DST_AW_DEVHIDE") == "kit"

var hidG sync.Map // goid -> true: a task's goroutine inside a device call (AW2-c')

// hidSet and hidDel change hidG with sync hidden: the map's own
// synchronisation (its atomics and mutex) would otherwise be an edge
// between every two tasks that enter a device call.
//
//go:norace
func hidSet(g uint64, on bool) {
	runtime.RaceDisable()
	if on {
		hidG.Store(g, true)
	} else {
		hidG.Delete(g)
	}
	runtime.RaceEnable()
}

//go:norace
func isHidG() bool {
	runtime.RaceDisable()
	_, ok := hidG.Load(goid.Cheap())
	runtime.RaceEnable()
	return ok
}

const raceDevHideDepth = raceMaxDepth + 1

//go:norace
func (s *Scheduler) raceDevHide(t *Task) {
	if !raceSim || !(raceAWDevHide || raceAWDevHideKit) || t.goid == 0 || goid.Cheap() != t.goid {
		return
	}
	t.devHid = true
	if raceAWDevHideKit {
		hidSet(t.goid, true)
		return
	}
	for range raceDevHideDepth {
		runtime.RaceDisable()
	}
}

//go:norace
func (s *Scheduler) raceDevUnhide(t *Task) {
	if !t.devHid {
		return
	}
	t.devHid = false
	if raceAWDevHideKit {
		hidSet(t.goid, false)
	} else {
		for range raceDevHideDepth {
			runtime.RaceEnable()
		}
	}
	RaceAcquire(unsafe.Pointer(&s.r.loopTok))
}

//go:norace
func (s *Scheduler) raceProgEnter(t *Task) {
	if t != nil && t.devHid && raceAWDevHideKit && goid.Cheap() == t.goid {
		hidSet(t.goid, false)
		return
	}
	if t != nil && t.devHid && goid.Cheap() == t.goid {
		for range raceDevHideDepth {
			runtime.RaceEnable()
		}
	}
}

//go:norace
func (s *Scheduler) raceProgLeave(t *Task) {
	if t != nil && t.devHid && raceAWDevHideKit && goid.Cheap() == t.goid {
		hidSet(t.goid, true)
		return
	}
	if t != nil && t.devHid && goid.Cheap() == t.goid {
		for range raceDevHideDepth {
			runtime.RaceDisable()
		}
	}
}

func (s *Scheduler) raceTaskJoin(t *Task) {
	s.raceNoteOwner(t)
	if t != nil && t.devHid && raceAWDevHide {
		// AW2-c: a handoff inside a device call, at the hidden depth.
		// joinTok and the machine's token go only to Run's caller, the
		// sink, a Final check and a restarted incarnation, never to
		// another task of this incarnation: no leak.
		raceTry(runtime.RaceReleaseMerge, unsafe.Pointer(&s.r.joinTok), raceDevHideDepth, raceDevHideDepth+raceMaxDepth)
		if t.Machine != nil {
			raceTry(runtime.RaceReleaseMerge, unsafe.Pointer(&t.Machine.r.tok), raceDevHideDepth, raceDevHideDepth+raceMaxDepth)
		}
		return
	}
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
		s.r.polled = s.r.seen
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
	RaceAcquire(unsafe.Pointer(&s.r.endTok))
}

// raceSpawned releases the spawner's clock to the new task t; t acquires
// it first (raceStarted). A go statement made with sync hidden gives the
// child nothing, so this is the spawn's edge.
func raceSpawned(t *Task) {
	if raceSim && !(raceAWDevHideKit && isHidG()) {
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

// The sink: under the switch, the callbacks that run between steps (the
// harness's Always, State and Progress functions, through AfterStep; the
// race filter's poll) run on a goroutine of their own rather than on the
// loop. Before each callback it takes the clock of every task (joinTok,
// which each task merges into at its handoffs) and the loop's (sinkTok),
// so its reads of what the tasks wrote are ordered after the writes and
// aren't races: the race detector neither reports them nor pays a stack
// restore for them. Its sync is hidden at raceSinkDepth, beyond every
// depth an annotation tries, so it never releases its clock (which holds
// every task's history) to a task; only Run's caller takes it, once the
// run is over (endTok). A task's write after a callback read the same
// word is still a race the detector sees (the task never acquires the
// sink's clock); the filter drops it by the kit-goroutine rule.
const raceSinkDepth = 32

type raceSink struct {
	job     chan func()
	done    chan bool // true: the job returned; false: it ended the goroutine (runtime.Goexit)
	g       uint64
	goexit  string // the stack of a Goexit, for the failure
	stopped chan struct{}
}

// betweenSteps runs a callback between steps on the sink (under the
// switch only).
//
//go:norace
func (s *Scheduler) betweenSteps(what string, owner Inc, fn func()) {
	if raceNoSink {
		s.callback(what, owner, fn)
		return
	}
	s.onSink(func() { s.callback(what, owner, fn) })
}

// raceNoSink (spike measurement only) runs the callbacks on the loop.
var raceNoSink = os.Getenv("DST_RACESIM_NOSINK") == "1"

// raceChecks runs the between-step callbacks (AfterStep: Always, State,
// Progress) under the switch, on the sink, at the cost of the races on
// what they read: off by default (DST_RACESIM_CHECKS=1).
var raceChecks = os.Getenv("DST_RACESIM_CHECKS") == "1" || raceNoSink

// onSink runs fn on the sink, from the loop, which waits for it. The sink
// passes for the loop meanwhile (OnLoop, CurrentLoop, loopOrCaller).
//
//go:norace
func (s *Scheduler) onSink(fn func()) {
	k := s.r.sink
	if k == nil {
		k = &raceSink{job: make(chan func()), done: make(chan bool), stopped: make(chan struct{})}
		started := make(chan uint64)
		go raceSinkRun(s, k.job, k.done, &k.goexit, k.stopped, started) // sync hidden: an empty clock
		k.g = <-started
		loops.Store(k.g, s)
		s.r.sink = k
	}
	raceLoopRelease(unsafe.Pointer(&s.r.sinkTok))
	loop := s.loopGoid.Load()
	s.loopGoid.Store(k.g)
	if raceAW3Timer {
		// AW3-T: the hand-off is the kit's own; sinkTok above is the
		// edge. Under L the loop's sync is seen, and two seen channel
		// operations per device timer cost ~4x at history 7 (measured).
		runtime.RaceDisable()
	}
	k.job <- fn
	ok := <-k.done
	if raceAW3Timer {
		runtime.RaceEnable()
	}
	s.loopGoid.Store(loop)
	s.raceNoteOwner(nil)
	if !ok {
		loops.Delete(k.g)
		s.r.sink = nil
		s.Fail(&MisuseError{msg: "a callback run between steps (an Always check, a State or Progress function) ended its goroutine with runtime.Goexit: " +
			"t.FailNow, t.Fatal, t.SkipNow or a require.* on the test's own *testing.T, or a library calling runtime.Goexit. Inside a simulation, assert with h.T(check), whose failures fail the seed ([loop-goexit-no-hang])", Stack: k.goexit})
	}
}

// raceSinkRun is the sink's goroutine.
//
//go:norace
func raceSinkRun(s *Scheduler, job <-chan func(), done chan<- bool, goexit *string, stopped chan<- struct{}, started chan<- uint64) {
	for range raceSinkDepth {
		runtime.RaceDisable()
	}
	started <- goid.Cheap()
	for fn := range job {
		raceAtDepth(raceSinkDepth, runtime.RaceAcquire, unsafe.Pointer(&s.r.sinkTok))
		if !s.r.noJoin {
			raceAtDepth(raceSinkDepth, runtime.RaceAcquire, unsafe.Pointer(&s.r.joinTok))
		}
		raceSinkCall(fn, done, goexit)
		done <- true
	}
	raceAtDepth(raceSinkDepth, runtime.RaceRelease, unsafe.Pointer(&s.r.endTok)) // for Run's caller
	close(stopped)
}

//go:norace
func raceSinkCall(fn func(), done chan<- bool, goexit *string) {
	ok := false
	defer func() {
		if !ok {
			*goexit = goexitStack()
			done <- false
		}
	}()
	fn()
	ok = true
}

// raceAtDepth runs op at depth 0 from a goroutine at depth d.
func raceAtDepth(d int, op func(unsafe.Pointer), p unsafe.Pointer) {
	for range d {
		runtime.RaceEnable()
	}
	op(p)
	for range d {
		runtime.RaceDisable()
	}
}

// raceSinkStop ends the run's sink, from the loop as Run ends.
//
//go:norace
func (s *Scheduler) raceSinkStop() {
	if k := s.r.sink; k != nil {
		close(k.job)
		<-k.stopped
		loops.Delete(k.g)
		s.r.sink = nil
	}
}

// racePoll runs the race filter (Options.RaceCheck) on the sink when the
// race detector wrote a report since the last poll: a kept report fails
// the run at once, rather than at the end of the seed.
//
//go:norace
func (s *Scheduler) racePoll() {
	if !raceSim || s.opts.RaceCheck == nil {
		return
	}
	n := runtime.RaceErrors()
	if n <= s.r.polled {
		return
	}
	s.r.polled = n
	s.betweenSteps("the race filter", Inc{}, func() {
		if err := s.opts.RaceCheck(); err != nil {
			s.Logf("race: the race detector's report %d is the program's: the run stops", n)
			s.Fail(err)
		}
	})
}

type raceQueue struct {
	key any
	q   []*Task
}

//go:norace
func (s *Scheduler) raceQueueOf(key any) []*Task {
	for i := range s.r.queues {
		if s.r.queues[i].key == key {
			return s.r.queues[i].q
		}
	}
	return nil
}

//go:norace
func (s *Scheduler) raceSetQueue(key any, q []*Task) {
	for i := range s.r.queues {
		if s.r.queues[i].key == key {
			if len(q) == 0 {
				last := len(s.r.queues) - 1
				s.r.queues[i] = s.r.queues[last]
				s.r.queues[last] = raceQueue{}
				s.r.queues = s.r.queues[:last]
			} else {
				s.r.queues[i].q = q
			}
			return
		}
	}
	if len(q) > 0 {
		s.r.queues = append(s.r.queues, raceQueue{key, q})
	}
}
