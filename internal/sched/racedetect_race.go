//go:build race

package sched

// Race detection under simulation (DESIGN-RACE §4.1-4.2), in a -race
// build with the switch on (RaceSim). Every simulated goroutine runs on one
// hidden baton, handed over through real channels: the race detector
// would see each hand-off as a happens-before edge, every access ordered,
// and report almost nothing. So:
//
//   - A task's goroutine hides the kit's synchronisation from the race
//     detector (raceOff/raceOn: runtime.RaceDisable, which nests), and
//     the kit's own state is go:norace. Only the program's code runs with
//     its synchronisation seen.
//   - The program's real happens-before edges are added back by hand,
//     where Go's runtime records them: channel send, receive and close
//     (chanRace), Mutex, RWMutex, WaitGroup, Once and Cond (dst), goroutine
//     spawn (raceSpawned), context cancellation, a timer's arming and
//     I/O (ioSync: RaceIOWrite, RaceIORead). A channel's value isn't
//     annotated: the program's own accesses to what it sends are seen.
//   - The loop and the stall watcher run with their own synchronisation
//     seen (depth 0), so two runs' loops racing on a global are seen and a
//     real lock between them orders them. The loop never acquires a task's
//     clock: the program-edge annotations return early on a loop goroutine
//     (isLoopG), and every callback that runs code other than the kit's
//     own bookkeeping (a device's timer, a context's deadline, an
//     AfterStep check) runs on a goroutine of its own (fireGo), never on
//     the loop. Nothing it does carries one task's history to another.
//
// Depth: RaceDisable nests (the goroutine's raceignore count), and
// RaceAcquire and RaceRelease do nothing unless the count is 0. The
// annotations don't know their caller's depth, so raceTry tries each depth
// from 0 to raceMaxDepth: enabling k times reaches 0 only when the depth
// is k, and the operation is skipped at every other k (the count is then
// above or below 0).
//
// The switch is the process's: a worker serving a run with Options.Race
// (or -dst.race) is started with RaceEnv set, and reads it once here,
// before anything runs. Without the switch every hook returns at once.

import (
	"fmt"
	"github.com/prince776/go-dst-kit/internal/devtypes"
	"os"
	"reflect"
	"runtime"
	"runtime/debug"
	"sync"
	"time"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/goid"
)

var raceSim = os.Getenv(RaceEnv) == "1"

// The runtime runs timer callbacks (a real time.Timer's send) in a race
// context per P, made the first time a timer fires there, from whichever
// goroutine runs it (runtime/time.go, timers.run: racegostart). Made from
// a goroutine whose sync is hidden, it starts with an empty clock, and
// every timer callback then races with the process's init (time.Now's
// read of startNano vs time.init). So fire one timer at init, from the
// main goroutine, with sync seen.
//
// So the worker's race context per P is made with sync seen, race
// detection pins GOMAXPROCS to 1 in a process with the switch on, as a
// worker gets by default ([worker-gomaxprocs]): with more Ps, another
// P's context could be made from a hidden goroutine, and its timer
// callbacks would look unordered with init (REVIEW-A N7). A simulation
// runs on one goroutine at a time; only the garbage collector loses
// parallelism.
func init() {
	if raceSim {
		runtime.GOMAXPROCS(1)
		t := time.NewTimer(time.Nanosecond)
		<-t.C
	}
}

// RaceSim reports whether race detection under simulation is on in this
// process: a -race build whose worker serves runs with Options.Race.
func RaceSim() bool { return raceSim }

const raceMaxDepth = 6

// raceDepthCheck: in the kit's own test binaries (the main module is the
// kit's), the hidden depth of each goroutine is tracked, and an annotation
// made deeper than raceMaxDepth fails loudly (raceTry) instead of being
// skipped. The depth is a static property of the kit's code (a device's
// own code runs at depth 0, so nesting devices doesn't deepen it), so the
// kit's tests and gates are where a deeper nesting would show. Users'
// binaries don't pay for the tracking.
var raceDepthCheck = raceSim && kitBinary()

func kitBinary() bool {
	bi, ok := debug.ReadBuildInfo()
	return ok && bi.Main.Path == "github.com/prince776/go-dst-kit"
}

// raceDepths is each goroutine's hidden depth (goid -> *int), with
// raceDepthCheck only.
var raceDepths sync.Map

//go:norace
func raceDepthAdd(n int) {
	g := goid.Cheap()
	v, ok := raceDepths.Load(g)
	if !ok {
		v, _ = raceDepths.LoadOrStore(g, new(int))
	}
	d := v.(*int)
	*d += n
	if *d == 0 {
		raceDepths.Delete(g)
	}
}

// raceDepthReset starts a kit goroutine's tracked depth at 0: goid.Cheap
// is the g's address, which the runtime reuses once a goroutine exits,
// and a task's goroutine exits hidden.
//
//go:norace
func raceDepthReset() {
	if raceDepthCheck {
		raceDepths.Delete(goid.Cheap())
	}
}

//go:norace
func raceDepth() int {
	if v, ok := raceDepths.Load(goid.Cheap()); ok {
		return *v.(*int)
	}
	return 0
}

// raceOff and raceOn stay inlinable (one call each): they run around
// every hidden region, and a call more each costs 1.2x on a raft seed.
// The depth check, the kit's own binaries only, swaps in raceDisable and
// raceEnable that track it.
func raceOff() {
	if raceSim {
		raceDisable()
	}
}

func raceOn() {
	if raceSim {
		raceEnable()
	}
}

var raceDisable, raceEnable = func() (func(), func()) {
	if raceDepthCheck {
		return func() { runtime.RaceDisable(); raceDepthAdd(1) }, func() { raceDepthAdd(-1); runtime.RaceEnable() }
	}
	return runtime.RaceDisable, runtime.RaceEnable
}()

// RaceOff and RaceOn hide the calling goroutine's synchronisation between
// them (the kit's bookkeeping in dst). They nest.
func RaceOff() { raceOff() }
func RaceOn()  { raceOn() }

// raceAt runs op (an acquire) at the caller's depth, from a task: never
// on a loop goroutine, whose clock must never hold a task's history.
func raceAt(op func(unsafe.Pointer), p unsafe.Pointer) {
	if !raceSim || p == nil || isLoopG() {
		return
	}
	raceTry(op, p, 0, raceMaxDepth)
}

// raceReleaseAt runs op (a release) at the caller's depth, from any
// goroutine: a release from the loop carries no task's history (the loop
// never acquires one).
func raceReleaseAt(op func(unsafe.Pointer), p unsafe.Pointer) {
	if !raceSim || p == nil {
		return
	}
	raceTry(op, p, 0, raceMaxDepth)
}

// isLoopG reports whether the caller is a scheduler's loop goroutine FOR
// RACE DETECTION (rule L): its sync is seen and it never acquires a
// task's clock. A device timer's fire goroutine passes for the loop for
// scheduling (it is in loops: OnLoop, CurrentLoop) but is not one here:
// its sync is Go's, seen both ways (DESIGN-RACE §4.7), so it is in
// fireGs too and isLoopG is false on it.
//
//go:norace
func isLoopG() bool {
	runtime.RaceDisable()
	g := goid.Cheap()
	_, ok := loops.Load(g)
	if ok {
		_, fire := fireGs.Load(g)
		ok = !fire
	}
	runtime.RaceEnable()
	return ok
}

// fireGs holds the device timers' fire goroutines while they run
// (goid.Cheap() -> struct{}): in loops for scheduling, not loops for race
// detection (isLoopG).
var fireGs sync.Map

// RaceLoop reports whether the caller is a run's loop goroutine for race
// detection (isLoopG): under the switch, the real loop only, never a
// device timer's fire goroutine, which only passes for the loop for
// scheduling (Scheduler.OnLoop). A primitive's loop path asks it: the
// run's loop taking a program's lock under race detection is a kit bug
// (dst's loopRaceBug).
func RaceLoop() bool { return raceSim && isLoopG() }

func raceTry(op func(unsafe.Pointer), p unsafe.Pointer, from, to int) {
	if raceDepthCheck {
		if d := raceDepth(); d > to {
			panic(fmt.Sprintf("go-dst-kit bug: a race annotation made at hidden depth %d, past raceMaxDepth (%d): it would be skipped, an edge lost ([race-depth-bounded])", d, to))
		}
	}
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

// RaceAcquire, RaceRelease and RaceReleaseMerge are the runtime's, at
// whatever depth (up to raceMaxDepth) the caller has hidden its sync.
func RaceAcquire(p unsafe.Pointer)      { raceAt(runtime.RaceAcquire, p) }
func RaceRelease(p unsafe.Pointer)      { raceReleaseAt(runtime.RaceRelease, p) }
func RaceReleaseMerge(p unsafe.Pointer) { raceReleaseAt(runtime.RaceReleaseMerge, p) }

// schedRace is a scheduler's race state. loopTok carries the loop's clock
// (no task's history) to every task at its wake-up; joinTok gathers every
// task's clock at each handoff, for Run's caller after Run returns and for
// the Final checks (RaceJoinAll); watchTok orders the stall watcher after
// the loop that starts it; ioSync is syscall's ioSync, per run.
type schedRace struct {
	loopTok  byte
	joinTok  byte
	watchTok byte
	ioSync   byte
	endTok   byte // every fire goroutine's clock (fireGo), for Run's caller
	stepTok  byte // the AfterStep checks' chain: each check after the one before (raceAfterStep)
	// queues stands for Scheduler.queues under the switch: the runtime
	// instruments a map's own code (go:norace or not), and every task's
	// Lock/Unlock/Wait touches the map, so each pair of tasks would be a
	// race the detector finds (and pays for) and the filter drops. A list
	// in go:norace code isn't instrumented. Keys with no waiter are
	// removed, so it holds the keys being waited on now.
	queues []raceQueue
	// devTypes are the names of the device types the World layer met in
	// this run (RaceNoteDevice): the handles devices hand out, a fake's
	// Opened resources, and what each wraps. devSeen dedups by concrete
	// type. Neither holds a device's value.
	devSeen  map[reflect.Type]bool
	devTypes map[string]bool
}

func (s *Scheduler) raceWatchGoing() { raceGoing(unsafe.Pointer(&s.r.watchTok)) }
func (s *Scheduler) raceWatchFirst() { raceFirst(unsafe.Pointer(&s.r.watchTok)) }

// raceLoopWake releases the loop's clock at loopTok, from the loop (at
// depth 0: its own sync is seen), as it hands a task the baton.
func (s *Scheduler) raceLoopWake() {
	if raceSim {
		runtime.RaceRelease(unsafe.Pointer(&s.r.loopTok))
	}
}

// raceTaskWoke is a task's acquire of the loop's clock at its wake-up: the
// kit's state the loop wrote between steps, and no task's history.
func (s *Scheduler) raceTaskWoke() { RaceAcquire(unsafe.Pointer(&s.r.loopTok)) }

// RaceJoinAll orders everything every task did up to its last handoff
// before the caller's next access: the harness's Final checks, which run
// once the workload is over (the kit's wait for it is hidden).
func (s *Scheduler) RaceJoinAll() { RaceAcquire(unsafe.Pointer(&s.r.joinTok)) }

// RaceIOWrite and RaceIORead are syscall.Write's and syscall.Read's
// edge ($GOROOT/src/syscall/syscall_unix.go: ReleaseMerge(&ioSync) before
// a write, Acquire(&ioSync) after a read that returned no error), on the
// caller's goroutine, per run (the World layer's device calls).
func (s *Scheduler) RaceIOWrite() { RaceReleaseMerge(unsafe.Pointer(&s.r.ioSync)) }
func (s *Scheduler) RaceIORead()  { RaceAcquire(unsafe.Pointer(&s.r.ioSync)) }

// raceTaskJoin merges t's clock into joinTok (Run's caller, the Final
// checks) and its machine's token (the machine's next incarnation), as t
// hands the baton back. Neither is ever acquired by another task of the
// same incarnation. go:norace: its reads of t are the kit's (Release
// clears t.Machine once the run is over).
//
//go:norace
func (s *Scheduler) raceTaskJoin(t *Task) {
	RaceReleaseMerge(unsafe.Pointer(&s.r.joinTok))
	if t != nil && t.Machine != nil {
		RaceReleaseMerge(unsafe.Pointer(&t.Machine.r.tok))
	}
}

// taskRace is a task's race state (Task.r): nothing without -race, so a
// Task is main's size there.
type taskRace struct {
	blockedFn func() string  // a reason built only when read (Chan's Send, Recv), with blocked == ""
	reborn    bool           // the first task of a restarted machine's incarnation
	devDepth  int            // the device calls the task is inside (devcall.go)
	acq       unsafe.Pointer // what the task acquires first (SpawnAfter), or nil
}

// raceBlocked sets the reason built only when read (nil: none).
//
//go:norace
func (t *Task) raceBlocked(f func() string) { t.r.blockedFn = f }

//go:norace
func (t *Task) raceBlockedFn() func() string { return t.r.blockedFn }

//go:norace
func (t *Task) raceSetAcq(p unsafe.Pointer) { t.r.acq = p }

// DevInside reports whether the running task is inside a device call.
//
//go:norace
func (s *Scheduler) DevInside() bool { return s.cur != nil && s.cur.r.devDepth > 0 }

// DevEnter and DevLeave are internal/devmark's Depth: a device call by
// the running task (if any) starts and ends. DevEnter returns the task,
// for DevLeave: the call may end after the task has stopped being the
// running one (its goroutine exiting under a crash runs the defer).
//
//go:norace
func (s *Scheduler) DevEnter() any {
	t := s.cur
	if t == nil {
		return nil
	}
	t.r.devDepth++
	return t
}

//go:norace
func (s *Scheduler) DevLeave(v any) {
	if t, _ := v.(*Task); t != nil {
		t.r.devDepth--
	}
}

// ProgEnter and ProgLeave bracket the program's code called back from
// inside a device call (devmark.Prog): ProgEnter sets the running task's
// device-call depth to 0 and returns what it was, ProgLeave restores it.
// A goroutine the callback starts is the program's (a parallel walk's
// workers), and a device call the callback makes counts from 0 again.
//
//go:norace
func (s *Scheduler) ProgEnter() int {
	t := s.cur
	if t == nil {
		return 0
	}
	d := t.r.devDepth
	t.r.devDepth = 0
	return d
}

//go:norace
func (s *Scheduler) ProgLeave(d int) {
	if t := s.cur; t != nil {
		t.r.devDepth = d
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
		t.r.reborn = true
	}
}

// raceReborn runs as the task's goroutine starts (depth 0, as raceFirst).
func raceReborn(t *Task) {
	if t.r.reborn {
		runtime.RaceAcquire(unsafe.Pointer(&t.Machine.r.tok))
	}
}

// raceRunJoined is Run's caller's acquire, after the run: the loop's last
// clock and every task's.
func (s *Scheduler) raceRunJoined() {
	RaceAcquire(unsafe.Pointer(&s.r.loopTok))
	RaceAcquire(unsafe.Pointer(&s.r.joinTok))
	RaceAcquire(unsafe.Pointer(&s.r.endTok))
}

// raceSpawned releases the spawner's clock to the new task t; t acquires
// it first (raceFirst). A go statement made with sync hidden gives the
// child nothing, so this is the spawn's edge.
func raceSpawned(t *Task) {
	if raceSim {
		raceTry(runtime.RaceRelease, unsafe.Pointer(t), 0, raceMaxDepth)
	}
}

// raceFirst is a kit goroutine's first act, before it reads anything: a
// go statement made with sync hidden gives the child an empty clock, so
// even the package's globals would look unordered. It acquires what its
// starter released at p (raceSpawned, raceGoing). The goroutine is new,
// at depth 0, and its clock is empty until this acquire, so its read of
// the switch is go:norace.
//
//go:norace
func raceFirst(p unsafe.Pointer) {
	raceDepthReset()
	if raceSim {
		runtime.RaceAcquire(p)
	}
}

// raceFirstAcq is a task's acquire of what SpawnAfter gave it (a timer's
// arming), right after raceFirst: the field was written before the go
// statement, which raceFirst's acquire orders.
//
//go:norace
func raceFirstAcq(t *Task) {
	if raceSim && t.r.acq != nil {
		runtime.RaceAcquire(t.r.acq)
	}
}

// raceGoing releases the starter's clock at p before it starts a kit
// goroutine (the watcher, the sampler) that begins with raceFirst(p).
func raceGoing(p unsafe.Pointer) {
	if raceSim {
		raceTry(runtime.RaceRelease, p, 0, raceMaxDepth)
	}
}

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
//   - A timer's value ([race-timer-chan-edge]): the loop sends it
//     (TrySendTimer) and never releases a task's clock (rule L), so the
//     value carries its timer's token instead, the address its arming
//     (NewTimer, NewTicker, Reset) released: timerTok while the loop's
//     send runs, then the buffered value's toks entry or the woken
//     receiver's waiter token, which the receive acquires. Go's chain is
//     the same edge: resetTimer's release, the timer's run acquiring it,
//     then sendTime's send (runtime/time.go, time/sleep.go). A tick
//     dropped for a full channel carries nothing, as in Go.
//   - addr is the channel's own word, as the runtime's c.raceaddr()
//     (runtime/chan.go): a send records a read of it and a close a write
//     (chansend's racereadpc, closechan's racewritepc, selectgo's
//     racereadpc for each send case it polls), so a close unordered with
//     a send is a race, as Go reports it (RaceAddr; dst records them on
//     the program's goroutine).
//   - A buffered channel of a zero-size element keeps one sync object for
//     every slot, closeTok, as Go's racenotify does (runtime/chan.go:
//     with elemsize 0, qp is c.buf, which is c.raceaddr(), close's
//     release address too): every send and receive acquires it and
//     releases into it, so each is ordered after every earlier one (and
//     a woken waiter merges its clock in too, as racenotify's sg half).
type chanRace struct {
	slots    []byte
	freed    []unsafe.Pointer
	toks     []unsafe.Pointer
	sendx    uint64
	recvx    uint64
	closeTok byte
	addr     byte
	timerTok unsafe.Pointer
}

// RaceAddr is the channel's own word (chanRace.addr), for dst's
// recording of a send's read and a close's write.
//
//go:norace
func (c *Chan[T]) RaceAddr() unsafe.Pointer { return unsafe.Pointer(&c.r.addr) }

// zeroSlots: a buffered channel of a zero-size element (one sync object,
// closeTok, for every slot).
//
//go:norace
func (c *Chan[T]) zeroSlots() bool {
	var z T
	return c.size > 0 && unsafe.Sizeof(z) == 0
}

// zeroNotify is racenotify for a zero-size element: acquire the one
// object, then release into it.
//
//go:norace
func (c *Chan[T]) zeroNotify() {
	q := unsafe.Pointer(&c.r.closeTok)
	RaceAcquire(q)
	RaceReleaseMerge(q)
}

// waiterRace is a waiter's race state: tok, the timer token of the value
// that completed it (a receive woken by a timer's send).
type waiterRace struct{ tok unsafe.Pointer }

// TrySendTimer is TrySend for a timer's value, from the loop: under race
// detection the value carries tok, its timer's token, to the receive
// that takes it ([race-timer-chan-edge]).
//
//go:norace
func (c *Chan[T]) TrySendTimer(v T, tok unsafe.Pointer) bool {
	if !raceSim {
		return c.TrySend(v)
	}
	c.r.timerTok = tok
	ok := c.TrySend(v)
	c.r.timerTok = nil
	return ok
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
	r.r.tok = c.r.timerTok // a timer's value: the receive acquires its token (RaceWoke)
	if c.size == 0 {
		RaceAcquire(p) // the receive happens before the send completes
		RaceRelease(p)
		return
	}
	c.raceInit()
	i := c.r.sendx % uint64(c.size)
	if c.zeroSlots() {
		c.zeroNotify()      // the sender's half; the receiver merges in at its wake (RaceWoke)
		RaceReleaseMerge(p) // the receiver acquires the sender's clock, the object's included
		c.r.sendx++
		c.r.recvx++
		return
	}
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
	if c.zeroSlots() && c.Kind&ChanTimer == 0 {
		c.zeroNotify()
		c.r.toks = append(c.r.toks, nil) // nothing per value: the one object holds it
		c.r.sendx++
		return
	}
	RaceAcquire(c.r.freed[i]) // the receive C before
	tok := unsafe.Pointer(&c.r.slots[i])
	if c.Kind&ChanTimer != 0 {
		tok = c.r.timerTok // a timer's send (the loop's): its timer's token, no release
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
	if c.zeroSlots() && c.Kind&ChanTimer == 0 {
		c.zeroNotify()
		c.r.toks = c.r.toks[1:]
		c.r.recvx++
		return
	}
	RaceAcquire(c.r.toks[0])
	c.r.toks[0] = nil
	c.r.toks = c.r.toks[1:]
	i := c.r.recvx % uint64(c.size)
	p := unsafe.Pointer(&c.r.slots[i])
	RaceRelease(p)
	c.r.freed[i] = p
	c.r.recvx++
}

// raceDrainBuf: a timer's Stop or Reset dropped the buffered value, as
// the runtime's timerchandrain does: no edge.
//
//go:norace
func (c *Chan[T]) raceDrainBuf() {
	if !raceSim {
		return
	}
	c.raceInit()
	c.r.toks[0] = nil
	c.r.toks = c.r.toks[1:]
	c.r.freed[c.r.recvx%uint64(c.size)] = nil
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
	if c.zeroSlots() {
		c.r.toks = append(c.r.toks, nil) // the sender merges in at its wake (RaceWoke)
	} else {
		c.r.toks = append(c.r.toks, p)
	}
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
	if w.r.tok != nil {
		RaceAcquire(w.r.tok) // a timer's value: its arming ([race-timer-chan-edge])
	}
	if c.zeroSlots() {
		RaceReleaseMerge(unsafe.Pointer(&c.r.closeTok)) // racenotify's sg half: the waiter's clock into the one object
	}
}

// raceRelease drops the run's race state with the rest of it (Release).
func (s *Scheduler) raceRelease() { s.r.queues = nil }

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

// Loop callbacks that run code other than the kit's own bookkeeping
// (DESIGN-RACE §4.2 rule L, §4.7): a device's timer (sim.Env.After,
// through DevAfter), a context's deadline and a harness's timer (AtGo),
// and an AfterStep check. The loop runs at depth 0 with its own sync seen,
// so if such code ran on it, any sync the runtime or std records inside
// it (a std context's mutex, an atomic, a device's lock) would hand the
// loop the clock of the task that last released there, and the loop would
// hand that to every task at its wake-up (loopTok): a task's history
// reaching every other task, and their races unreported. So under the
// switch each runs as Go runs a time.AfterFunc callback, on a goroutine
// of its own, ordered after its arming and before nothing:
//
//   - the goroutine arming the timer releases a token of that timer's
//     own (DevAfter, AtGo: the devTimer's address); an AfterStep check
//     has no arming and no token;
//   - the loop starts a fresh goroutine for the callback (fireGo), at its
//     own depth 0 (L): the goroutine starts with the loop's clock, which
//     holds no task's history (the loop never acquires one), and then
//     acquires the timer's token, never every task's clock;
//   - the callback runs at depth 0, its sync seen, as in Go: a device's
//     own lock taken in the callback orders it before the device's later
//     calls that take that lock; a deadline's cancel takes the context's
//     mutex as Go's timer goroutine does. Two callbacks are ordered only
//     by their own sync, as two AfterFunc callbacks;
//   - the loop waits for it, as it does for any callback, and the
//     hand-off is hidden on the loop's side: the loop never takes the
//     callback's clock, so whatever the callback acquired from a task
//     never reaches the tasks' later steps (through loopTok). The
//     goroutine's clock goes to endTok as it ends, for Run's caller
//     (raceRunJoined), as every task's goes to joinTok.
//
// What stays on the loop is the kit's own bookkeeping, whose sync no task
// releases with it seen: a sleep's wake, a dst timer's or ticker's send
// and AfterFunc's spawn (their edges are explicit annotations), a Cond's
// timeout, a fork (TestRaceLoopTakesNoTaskClock covers each kind).
//
// Meanwhile the fire goroutine passes for the loop FOR SCHEDULING
// (OnLoop, CurrentLoop, loopOrCaller): the callback may use what a loop
// callback may. It is NOT the loop for race detection (isLoopG, RaceLoop
// are false on it: fireGs): the program-edge annotations' acquires run on
// it as on a task, and a dst.Mutex it takes is acquired as Go's Lock
// does, so its sync is Go's both ways. Nothing is drawn, yielded or
// logged, and the loop goes on only once the callback has returned: no
// seed moves.

// raceFire is one callback's fire.
type raceFire struct {
	s      *Scheduler
	what   string // the callback's name for a PanicError ("": a timer's)
	who    string // the callback, for a Goexit's MisuseError
	owner  Inc
	fn     func()
	tok    unsafe.Pointer // the arming's token, nil for none
	chain  unsafe.Pointer // a token acquired first and released last (the AfterStep checks'), nil for none
	g      uint64
	done   chan bool // true: the callback returned; false: it ended the goroutine (runtime.Goexit)
	goexit string    // the stack of a Goexit, for the failure
}

// devTimerFire runs a timer's callback (DevAfter, AtGo) on a goroutine of
// its own, from the loop's callback (devTimer.Fire), which owns it
// (cbOwner).
//
//go:norace
func (s *Scheduler) devTimerFire(t *devTimer) {
	s.fireGo("", "a timer callback (a device's timer, a context's deadline)", s.cbOwner, t.fn, unsafe.Pointer(t), nil)
}

// raceAfterStep runs the AfterStep check on a goroutine of its own, under
// the switch; it reports false without it (the loop runs the check). The
// checks are one observer between steps, as they were on the loop: each
// is ordered after the one before (stepTok), and after nothing a task did
// that its own sync doesn't give it.
//
//go:norace
func (s *Scheduler) raceAfterStep() bool {
	if !raceSim {
		return false
	}
	s.fireGo("an invariant (AfterStep)", "a callback run between steps (an Always check, a State or Progress function)", Inc{}, s.afterStepCheck, nil, unsafe.Pointer(&s.r.stepTok))
	return true
}

// afterStepCheck is afterStep's check, as raceAfterStep runs it.
func (s *Scheduler) afterStepCheck() {
	if err := s.opts.AfterStep(); err != nil {
		s.Fail(err)
	}
}

// fireGo starts the fire goroutine from the loop at its depth 0, and
// waits for it with the hand-off hidden.
//
//go:norace
func (s *Scheduler) fireGo(what, who string, owner Inc, fn func(), tok, chain unsafe.Pointer) {
	f := &raceFire{s: s, what: what, who: who, owner: owner, fn: fn, tok: tok, chain: chain, done: make(chan bool)}
	loop := s.loopGoid.Load()
	go raceFireRun(f)
	runtime.RaceDisable() // the hand-off is the kit's own: the loop takes nothing from the callback
	ok := <-f.done
	loops.Delete(f.g)
	fireGs.Delete(f.g)
	s.loopGoid.Store(loop)
	runtime.RaceEnable()
	if !ok {
		s.Fail(&MisuseError{msg: f.who + " ended its goroutine with runtime.Goexit: " +
			"t.FailNow, t.Fatal, t.SkipNow or a require.* on the test's own *testing.T, or a library calling runtime.Goexit. Inside a simulation, assert with h.T(check), whose failures fail the seed ([loop-goexit-no-hang])", Stack: f.goexit})
	}
}

// raceFireRun is a fire goroutine: it passes for the loop (the kit's
// sync hidden), then runs the callback (fireCall).
//
//go:norace
func raceFireRun(f *raceFire) {
	raceDepthReset()
	runtime.RaceDisable()
	f.g = goid.Cheap()
	fireGs.Store(f.g, struct{}{})
	f.s.loopGoid.Store(f.g)
	loops.Store(f.g, f.s)
	f.done <- f.s.fireCall(f)
}

// fireCall runs the callback as the loop runs one (guarded: a panic fails
// the run), at depth 0 after Go's timer edge (the arming's token, if
// any); its clock goes to endTok. It returns false only to a Goexit's
// deferred send: the goroutine is ending, and the loop is told.
//
//go:norace
func (s *Scheduler) fireCall(f *raceFire) bool {
	ok := false
	defer func() {
		if !ok {
			f.goexit = goexitStack()
			// Its clock, for Run's caller and the next check, as a
			// callback that returned gives it.
			if f.chain != nil {
				RaceRelease(f.chain)
			}
			RaceReleaseMerge(unsafe.Pointer(&s.r.endTok))
			f.done <- false
		}
	}()
	runtime.RaceEnable()
	if f.tok != nil {
		runtime.RaceAcquire(f.tok)
	}
	if f.chain != nil {
		runtime.RaceAcquire(f.chain)
	}
	s.callback(f.what, f.owner, f.fn)
	if f.chain != nil {
		runtime.RaceRelease(f.chain)
	}
	runtime.RaceReleaseMerge(unsafe.Pointer(&s.r.endTok))
	runtime.RaceDisable()
	ok = true
	return true
}

// RaceBuild is whether this is a -race build.
const RaceBuild = true

// RacePlant holds planted kit races for the race corpus's truly
// concurrent kit cases (internal/racecorpus's corpus, kind 3-conc): hooks
// the run's loop calls as it starts and after each step, and the stall
// watcher at each tick. Test-only and internal: nothing in the kit sets
// them, and they exist only in a -race build (racedetect_norace.go has
// no hooks). Set before any run starts.
var RacePlant struct {
	RunStart, LoopStep, Watch func()
}

//go:norace
func racePlantRun() {
	if f := RacePlant.RunStart; f != nil {
		f()
	}
}

//go:norace
func racePlantStep() {
	if f := RacePlant.LoopStep; f != nil {
		f()
	}
}

//go:norace
func racePlantWatch() {
	if f := RacePlant.Watch; f != nil {
		f()
	}
}

// RaceNoteDevice records v's type, a device's own value the World layer
// met (a handle a device handed out, a fake's Opened resource), and the
// types it wraps (devtypes.Add), so that race detection's filter counts
// their methods as device code ([race-device-package]); once per
// concrete type, keeping no reference to v (a leak detector must still
// see it dropped). It is the kit's bookkeeping, hidden from the race
// detector. Nothing with race detection off.
func (s *Scheduler) RaceNoteDevice(v any) {
	if !raceSim || v == nil {
		return
	}
	raceOff()
	t := reflect.TypeOf(v)
	if !s.r.devSeen[t] {
		if s.r.devSeen == nil {
			s.r.devSeen, s.r.devTypes = map[reflect.Type]bool{}, map[string]bool{}
		}
		s.r.devSeen[t] = true
		devtypes.Add(s.r.devTypes, v)
	}
	raceOn()
}

// RaceDeviceTypes is the type names RaceNoteDevice recorded, unsorted.
func (s *Scheduler) RaceDeviceTypes() []string {
	out := make([]string, 0, len(s.r.devTypes))
	for n := range s.r.devTypes {
		out = append(out, n)
	}
	return out
}
