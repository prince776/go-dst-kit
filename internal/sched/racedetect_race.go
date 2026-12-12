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
//     spawn (raceSpawned), context cancellation, a timer's arming, the
//     values a channel carries (dst's channel-value boundary) and I/O
//     (ioSync: RaceIOWrite, RaceIORead).
//   - The loop and the stall watcher run with their own synchronisation
//     seen (depth 0), so two runs' loops racing on a global are seen and a
//     real lock between them orders them. The loop never acquires a task's
//     clock: the program-edge annotations return early on a loop goroutine
//     (isLoopG). Nothing it does carries one task's history to another.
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
	"os"
	"runtime"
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
// main goroutine, with sync seen. (A worker runs with GOMAXPROCS 1; with
// more, another P's context could still be made hidden.)
func init() {
	if raceSim {
		t := time.NewTimer(time.Nanosecond)
		<-t.C
	}
}

// RaceSim reports whether race detection under simulation is on in this
// process: a -race build whose worker serves runs with Options.Race.
func RaceSim() bool { return raceSim }

const raceMaxDepth = 6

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
// scheduling (Scheduler.OnLoop). A primitive's loop path asks it to keep
// the loop's releases from erasing a task's (dst.Mutex.Unlock).
func RaceLoop() bool { return raceSim && isLoopG() }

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
	endTok   byte // every device timer's clock, for Run's caller
	// queues stands for Scheduler.queues under the switch: the runtime
	// instruments a map's own code (go:norace or not), and every task's
	// Lock/Unlock/Wait touches the map, so each pair of tasks would be a
	// race the detector finds (and pays for) and the filter drops. A list
	// in go:norace code isn't instrumented. Keys with no waiter are
	// removed, so it holds the keys being waited on now.
	queues []raceQueue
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
	if raceSim && t.raceAcq != nil {
		runtime.RaceAcquire(t.raceAcq)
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
type chanRace struct {
	slots    []byte
	freed    []unsafe.Pointer
	toks     []unsafe.Pointer
	sendx    uint64
	recvx    uint64
	closeTok byte
	timerTok unsafe.Pointer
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
	if w.r.tok != nil {
		RaceAcquire(w.r.tok) // a timer's value: its arming ([race-timer-chan-edge])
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

// Device timers (DESIGN-RACE §4.7): under the switch a device's timer
// (sim.Env.After, through DevAfter) runs as Go runs an AfterFunc
// callback: on a goroutine of its own, ordered after the timer's arming
// ($GOROOT/src/runtime/time.go: racerelease in newTimer and Reset,
// raceacquirectx in unlockAndRun) and before nothing. So, per fire:
//
//   - the goroutine arming a device timer releases a token of that
//     timer's own (DevAfter: the devTimer's address);
//   - the loop starts a fresh goroutine for the callback (fireGo), at its
//     own depth 0 (L): the goroutine starts with the loop's clock, which
//     holds no task's history (the loop never acquires one), and then
//     acquires the timer's token, never every task's clock;
//   - the callback runs at depth 0, its sync seen, as in Go: a device's
//     own lock taken in the callback orders it before the device's later
//     calls that take that lock. Two device timers are ordered only by
//     their own sync, as two AfterFunc callbacks;
//   - the loop waits for it, as it does for any callback, and the
//     hand-off is hidden on the loop's side: the loop never takes the
//     callback's clock, so the callback's writes aren't ordered before
//     the tasks' later steps (through loopTok). The goroutine's clock goes
//     to endTok as it ends, for Run's caller (raceRunJoined), as every
//     task's goes to joinTok.
//
// Meanwhile the fire goroutine passes for the loop FOR SCHEDULING
// (OnLoop, CurrentLoop, loopOrCaller): the callback may use what a loop
// callback may. It is NOT the loop for race detection (isLoopG, RaceLoop
// are false on it: fireGs): the program-edge annotations' acquires run on
// it as on a task, and a dst.Mutex it takes is acquired as Go's Lock
// does, so its sync is Go's both ways. Nothing is drawn, yielded or
// logged, and the loop goes on only once the callback has returned: no
// seed moves.

// raceFire is one device timer's fire.
type raceFire struct {
	s      *Scheduler
	t      *devTimer
	owner  Inc
	g      uint64
	done   chan bool // true: the callback returned; false: it ended the goroutine (runtime.Goexit)
	goexit string    // the stack of a Goexit, for the failure
}

// devTimerFire runs a device timer's callback on a goroutine of its own,
// from the loop's callback (devTimer.Fire), which owns it (cbOwner).
//
//go:norace
func (s *Scheduler) devTimerFire(t *devTimer) { s.fireGo(t) }

// fireGo starts the fire goroutine from the loop at its depth 0, and
// waits for it with the hand-off hidden.
//
//go:norace
func (s *Scheduler) fireGo(t *devTimer) {
	f := &raceFire{s: s, t: t, owner: s.cbOwner, done: make(chan bool)}
	loop := s.loopGoid.Load()
	go raceFireRun(f)
	runtime.RaceDisable() // the hand-off is the kit's own: the loop takes nothing from the callback
	ok := <-f.done
	loops.Delete(f.g)
	fireGs.Delete(f.g)
	s.loopGoid.Store(loop)
	runtime.RaceEnable()
	if !ok {
		s.Fail(&MisuseError{msg: "a device's timer callback ended its goroutine with runtime.Goexit: " +
			"t.FailNow, t.Fatal, t.SkipNow or a require.* on the test's own *testing.T, or a library calling runtime.Goexit. Inside a simulation, assert with h.T(check), whose failures fail the seed ([loop-goexit-no-hang])", Stack: f.goexit})
	}
}

// raceFireRun is a fire goroutine: it passes for the loop (the kit's
// sync hidden), then runs the callback (fireCall).
//
//go:norace
func raceFireRun(f *raceFire) {
	runtime.RaceDisable()
	f.g = goid.Cheap()
	fireGs.Store(f.g, struct{}{})
	f.s.loopGoid.Store(f.g)
	loops.Store(f.g, f.s)
	f.done <- f.s.fireCall(f)
}

// fireCall runs the callback as the loop runs one (guarded: a panic fails
// the run), at depth 0 after Go's timer edge (the arming's token); its
// clock goes to endTok. It returns false only to a Goexit's deferred
// send: the goroutine is ending, and the loop is told.
//
//go:norace
func (s *Scheduler) fireCall(f *raceFire) bool {
	ok := false
	defer func() {
		if !ok {
			f.goexit = goexitStack()
			f.done <- false
		}
	}()
	runtime.RaceEnable()
	runtime.RaceAcquire(unsafe.Pointer(f.t))
	s.callback("", f.owner, f.t.fn)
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
