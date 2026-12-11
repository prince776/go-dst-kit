//go:build race

package sched

// Race detection under simulation, Design B (the race POC, on the spike's
// Design A): the kit's code runs on the kit's own goroutines (the loop,
// and an executor per task: racekit_race.go), which form one domain for
// the race detector: their synchronisation with each other is seen, they
// may take any task's clock, and nothing of theirs is ever released to a
// task. A task's goroutine (its "user half") runs the program, hides its
// own synchronisation with the kit (runtime.RaceDisable), and gets the
// program's real happens-before edges added back by hand, on its own
// goroutine only (runtime.RaceRelease/RaceAcquire/RaceReleaseMerge). No
// report needs a filter: kit memory is touched by the kit domain only.
// Switched on by DST_RACESIM=1 in a -race build; off, every hook here
// returns at once.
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

// raceOff and raceOn hide the caller's sync in kit code (they nest).
// Design BD: the kit's own goroutines sit deeper still (the loop at
// raceLoopDepth, the executors and device goroutines at raceKitDepth),
// so no annotation a task's goroutine makes at depth 0..raceMaxDepth
// ever fires on them.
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
	if !raceSim || p == nil { // BD: tried at depths no kit goroutine is at
		return
	}
	if raceLoopSeen && isLoopG() {
		return // BD-2: the loop, at depth 0, makes no program edge
	}
	raceTry(op, p, 0, raceMaxDepth)
}

// raceLoopSeen (BD-2, the default; DST_BD_LOOPHIDDEN=1 is BD-1's hidden
// loop): the loop's (and the watcher's) own sync is seen, as B's was: a
// real lock between two runs' loops orders their accesses. The loop
// still never acquires a task's clock: its program-edge annotations are
// skipped (isLoopG), and everything it shares with a task's goroutine or
// an executor is hidden on their side.
var raceLoopSeen = os.Getenv("DST_BD_LOOPHIDDEN") != "1"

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
	raceTry(op, p, 0, raceMaxDepth)
	raceTry(op, p, raceLoopDepth, raceLoopDepth+raceMaxDepth) // the loop's (it holds no task's history)
}

// RaceAcquire, RaceRelease and RaceReleaseMerge are the runtime's, at
// whatever depth (up to raceMaxDepth) the caller has hidden its sync.
func RaceAcquire(p unsafe.Pointer)      { raceAt(runtime.RaceAcquire, p) }
func RaceRelease(p unsafe.Pointer)      { raceReleaseAt(runtime.RaceRelease, p) }
func RaceReleaseMerge(p unsafe.Pointer) { raceReleaseAt(runtime.RaceReleaseMerge, p) }

// raceLoopEnter puts the loop goroutine at raceLoopDepth for good: its
// synchronisation is never seen, and it never acquires, so its clock
// never holds any task's history (Design BD, as A and D: the executors
// take the loop's clock, loopTok, at each request).
func raceLoopEnter() {
	if raceSim && !raceLoopSeen {
		for range raceLoopDepth {
			runtime.RaceDisable()
		}
	}
}

func raceLoopLeave() {}

// raceLoopRelease releases the loop's own clock at p, from the loop's top
// level (exactly raceLoopDepth).
func raceLoopRelease(p unsafe.Pointer) {
	if !raceSim {
		return
	}
	if raceLoopSeen {
		runtime.RaceRelease(p)
		return
	}
	raceAtDepth(raceLoopDepth, runtime.RaceRelease, p)
}

// schedRace is a scheduler's race state: loopTok carries the loop's clock
// to every task at its wake-up; joinTok gathers every task's clock at each
// handoff, for the goroutine that called Run, after it returns.
type schedRace struct {
	devTok   byte // the device side's own history (device goroutines, the setup): no task's
	devJoin  byte // every kit goroutine's history, for Run's caller after the run only
	ioSync   byte // syscall's ioSync, per run
	startTok byte // Design B: Run's caller's clock at Run (the setup), for every task
	loopTok  byte
	joinTok  byte
	watchTok byte
	sinkTok  byte // the loop's clock, for the sink at each callback
	endTok   byte // the sink's clock, for Run's caller
	sink     *raceSink
	polled   int // the report count at the last racePoll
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
func (s *Scheduler) raceTaskWoke() {} // Design B: a user half never takes the loop's clock

// raceLoopTook: BD's loop takes nothing.
func (s *Scheduler) raceLoopTook() {}

// RaceJoinAll orders everything every task did up to its last handoff
// before the caller's next access: the harness's Final checks, which run
// once the workload is over (the kit's wait for it is hidden).
func (s *Scheduler) RaceJoinAll() { RaceAcquire(unsafe.Pointer(&s.r.joinTok)) }

//go:norace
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
// before it are no task's of this run. Design B: Run's caller releases its
// clock (the run's setup: the scheduler's making, the hosts') for every
// task, which takes it first (raceStarted): a task the loop starts (an
// AfterFunc's) gets nothing else, as the loop's clock holds the tasks'.
func (s *Scheduler) raceStart() {
	if raceSim {
		raceAtAlways(runtime.RaceRelease, unsafe.Pointer(&s.r.startTok))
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

// raceSpawned gives the new task t its spawner's clock, which t acquires
// first (task main). A go statement made with sync hidden gives the
// child nothing, so this is the spawn's edge:
//   - from an executor running the spawner's request (every spawn a
//     program makes: spawn is routed), a program task takes the request's
//     token (the spawner's user half's clock at the call); a device's
//     goroutine nothing of it (raceKitSpawned);
//   - from a task's own goroutine (a device's goroutine, setup), its clock;
//   - from the loop (a timer's AfterFunc), nothing (dst adds the arm's edge).
func raceSpawned(t *Task) {
	if !raceSim {
		return
	}
	if c := t.s.cur; c != nil && c.bd.req != nil && c.onX() {
		if !t.internal() {
			t.bd.spawnTok = unsafe.Pointer(&c.bd.req.tok)
		}
		return
	}
	raceTry(runtime.RaceRelease, unsafe.Pointer(t), 0, raceMaxDepth)
	raceTry(runtime.RaceRelease, unsafe.Pointer(t), raceKitDepth, raceKitDepth+raceMaxDepth)
	t.bd.spawnTok = unsafe.Pointer(t)
}

// raceStartTok is what a new task acquires first (raceSpawned's).
//
//go:norace
func raceStartTok(t *Task) unsafe.Pointer { return t.bd.spawnTok }

// raceFirst is a kit goroutine's first act, before it reads anything: a
// go statement made with sync hidden gives the child an empty clock, so
// even the package's globals would look unordered. It acquires what its
// starter released at p (raceSpawned, raceGoing). The goroutine is new,
// at depth 0; it reads no global (raceSim) first.
func raceFirst(p unsafe.Pointer) {
	if p != nil {
		runtime.RaceAcquire(p)
	}
}

// raceGoing releases the loop's clock at p before it starts a kit
// goroutine (the watcher, the sampler) that begins with raceFirst(p).
func raceGoing(p unsafe.Pointer) { raceReleaseAt(runtime.RaceRelease, p) }

// chanRace is a channel's race state (Design B). Edges follow Go's memory
// model: a send happens before its receive completes; on a buffered
// channel of capacity C, the kth receive happens before the (k+C)th send
// completes; on an unbuffered one, the receive happens before the send
// completes too; a close happens before a receive that sees it.
//
// The channel's code runs on the kit domain (the requesting task's
// executor, or the loop for a timer's send), which may release nothing.
// So every operation carries a token (curTok: its user half released its
// clock there before the request), and the channel only moves token
// addresses: freed[i] is the token of the receive that last freed slot i,
// toks the send tokens of the buffered values, closeTok the close's. What
// an operation must take is listed (bAcquire) and its user half acquires
// it after the reply; a parked waiter's list (Waiter.r.acq) is filled by
// whoever completes it, and taken over when it wakes (RaceWoke).
type chanRace struct {
	freed    []unsafe.Pointer
	toks     []unsafe.Pointer
	sendx    uint64
	recvx    uint64
	closeTok unsafe.Pointer
}

// waiterRace is a waiter's: its operation's token, and what it must take.
type waiterRace struct {
	tok unsafe.Pointer
	acq []unsafe.Pointer
}

//go:norace
func (c *Chan[T]) raceInit() {
	if len(c.r.freed) == 0 {
		c.r.freed = make([]unsafe.Pointer, c.size)
	}
}

// curTok is the token of the operation under way: the running task's
// request, when its executor runs it; nil on the loop (a timer's send).
//
//go:norace
func (s *Scheduler) curTok() unsafe.Pointer {
	if t := s.cur; t != nil && t.bd.req != nil && t.onX() {
		return unsafe.Pointer(&t.bd.req.tok)
	}
	return nil
}

// bAcquire lists p for the operation's user half (on its executor), or
// acquires it now (a user half: a select's arm, completed in dst); the
// loop takes nothing.
//
//go:norace
func (s *Scheduler) bAcquire(p unsafe.Pointer) {
	if p == nil {
		return
	}
	if t := s.cur; t != nil && t.bd.req != nil && t.onX() {
		t.bd.req.acq = append(t.bd.req.acq, p)
		return
	}
	raceAtAlways(runtime.RaceAcquire, p) // nothing on the kit domain
}

// raceSendTo: the current operation's send completes a parked receiver r.
//
//go:norace
func (c *Chan[T]) raceSendTo(r *Waiter[T]) {
	if !raceSim {
		return
	}
	tok := c.s.curTok()
	r.r.acq = append(r.r.acq, tok) // the send happens before the receive completes
	if c.size == 0 {
		c.s.bAcquire(r.r.tok) // the receive happens before the send completes
		return
	}
	c.raceInit()
	i := c.r.sendx % uint64(c.size)
	c.s.bAcquire(c.r.freed[i]) // the receive C before
	c.r.freed[i] = r.r.tok     // r's receive frees the slot
	c.r.sendx++
	c.r.recvx++
}

// raceSendBuf: the current operation's send went into the buffer.
//
//go:norace
func (c *Chan[T]) raceSendBuf() {
	if !raceSim {
		return
	}
	c.raceInit()
	i := c.r.sendx % uint64(c.size)
	c.s.bAcquire(c.r.freed[i]) // the receive C before
	tok := c.s.curTok()
	if c.Kind&ChanTimer != 0 {
		tok = nil // a timer's send (the loop's): no edge
	}
	c.r.toks = append(c.r.toks, tok)
	c.r.sendx++
}

// raceRecvBuf: the current operation took the buffer's head.
//
//go:norace
func (c *Chan[T]) raceRecvBuf() {
	if !raceSim {
		return
	}
	c.raceInit()
	c.s.bAcquire(c.r.toks[0])
	c.r.toks[0] = nil
	c.r.toks = c.r.toks[1:]
	i := c.r.recvx % uint64(c.size)
	c.r.freed[i] = c.s.curTok()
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
	sw.r.acq = append(sw.r.acq, c.s.curTok())
	c.r.toks = append(c.r.toks, sw.r.tok)
	c.r.sendx++
}

// raceRecvFrom: the current operation took a parked sender's value
// (unbuffered).
//
//go:norace
func (c *Chan[T]) raceRecvFrom(sw *Waiter[T]) {
	if !raceSim {
		return
	}
	c.s.bAcquire(sw.r.tok)
	sw.r.acq = append(sw.r.acq, c.s.curTok()) // the receive happens before the send completes
}

//go:norace
func (c *Chan[T]) raceRecvClosed() {
	if raceSim {
		c.s.bAcquire(c.r.closeTok)
	}
}

//go:norace
func (c *Chan[T]) raceClose() {
	if raceSim {
		c.r.closeTok = c.s.curTok()
	}
}

// racePark: the current operation is about to park as waiter w.
//
//go:norace
func (w *Waiter[T]) racePark() {
	if raceSim && w.t != nil {
		w.r.tok = w.t.s.curTok()
	}
}

// RaceWoke is a parked waiter's take once woken (a select's arm calls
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
	for _, p := range w.r.acq {
		c.s.bAcquire(p)
	}
	w.r.acq = nil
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
	k.job <- fn
	ok := <-k.done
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
		raceAtDepth(raceSinkDepth, runtime.RaceAcquire, unsafe.Pointer(&s.r.joinTok))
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
