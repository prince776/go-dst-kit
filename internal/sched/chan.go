package sched

import (
	"fmt"
	"unsafe"
)

// Chan is a model of a Go channel whose waits the scheduler sees. It
// follows the Go runtime's semantics: values are FIFO, blocked senders and
// receivers are served in FIFO order, a receiver waiting on an unbuffered
// channel takes a value straight from a sender, and close wakes everyone.
//
// Verified:
//   - [chan-matches-go] Channel programs produce exactly the outcomes Go's
//     semantics allow. Checked on small programs: the outcomes across seeds
//     equal those an independent model of channels and select allows.
//   - [chan-panics-match-go] A send on a closed channel, a close of a
//     closed channel and a negative buffer size panic as Go's runtime
//     does: with a runtime.Error carrying the runtime's message.
type Chan[T any] struct {
	r      chanRace // the race spike's state (nothing without -race); first, so it takes no padding
	obj    ObjID    // its number in a run recording its steps (YieldOn)
	s      *Scheduler
	id     int
	size   int
	buf    []T
	closed bool
	recvq  []*Waiter[T]
	sendq  []*Waiter[T]
	// Kind marks a channel handed out receive-only or as a timer's; set
	// by its maker, before anyone else holds it.
	Kind uint8
}

// Chan.Kind's bits.
const (
	ChanRecvOnly uint8 = 1 << iota // handed out receive-only (a timer's C, a context's Done)
	ChanTimer                      // a timer's or ticker's: Len and Cap are 0
)

// SelState is shared by every waiter of one select: the first to fire wins.
type SelState struct {
	Fired bool
	Index int
}

// Waiter is a task blocked on a channel, alone or as one arm of a select.
type Waiter[T any] struct {
	r           waiterRace // Design B's state (nothing without -race)
	t           *Task
	sel         *SelState
	idx         int
	Val         T
	OK          bool
	ClosedPanic bool
}

//go:norace
func (w *Waiter[T]) alive() bool {
	return (w.sel == nil || !w.sel.Fired) && !w.t.killed
}

// RuntimeError is what a channel misuse panics with, as the Go runtime's
// value is a runtime.Error ([chan-panics-match-go]): a recover that tells
// runtime errors from other panics sees the same.
type RuntimeError string

func (e RuntimeError) Error() string { return string(e) }

// RuntimeError marks it a runtime.Error.
func (RuntimeError) RuntimeError() {}

// NewChan makes a channel with the given buffer size, which make would
// accept.
func NewChan[T any](s *Scheduler, size int) *Chan[T] {
	if size < 0 {
		panic(RuntimeError("makechan: size out of range"))
	}
	c := &Chan[T]{s: s, id: s.NextID(), size: size}
	forceEscape(c) // BD: on the heap always (hidden: an executor holds it)
	return c
}

// ObjID is c's number in a run recording its steps (YieldOn).
//
//go:norace
func (c *Chan[T]) ObjID() *ObjID { return &c.obj }

//go:norace
func (c *Chan[T]) String() string { return fmt.Sprintf("chan#%d", c.id) }

// Len and Cap are len(c) and cap(c).
//
//go:norace
func (c *Chan[T]) Len() int {
	raceOff()
	ok := c.s.Reads()
	raceOn()
	if !ok { // a foreign goroutine ([foreign-reads-fail])
		return 0
	}
	return len(c.buf)
}

//go:norace
func (c *Chan[T]) Cap() int { return c.size }

//go:norace
func (c *Chan[T]) hasAlive(q *[]*Waiter[T]) bool {
	for len(*q) > 0 && !(*q)[0].alive() {
		*q = (*q)[1:]
	}
	return len(*q) > 0
}

//go:norace
func (c *Chan[T]) popAlive(q *[]*Waiter[T]) *Waiter[T] {
	if !c.hasAlive(q) {
		return nil
	}
	w := (*q)[0]
	*q = (*q)[1:]
	return w
}

//go:norace
func (c *Chan[T]) fire(w *Waiter[T]) {
	if w.sel != nil {
		w.sel.Fired, w.sel.Index = true, w.idx
	}
	c.s.Ready(w.t)
}

// SendReady reports whether a send would complete (or panic) now.
//
//go:norace
func (c *Chan[T]) sendReadySync() bool {
	return c.closed || c.hasAlive(&c.recvq) || len(c.buf) < c.size
}

// TrySend sends without blocking and reports whether it did. It panics if
// the channel is closed. Usable from timer callbacks.
//
//go:norace
func (c *Chan[T]) trySendSync(v T) bool {
	if c.closed {
		panic(RuntimeError("send on closed channel"))
	}
	raceOff()
	if r := c.popAlive(&c.recvq); r != nil {
		r.Val, r.OK = v, true
		c.raceSendTo(r)
		c.fire(r)
		raceOn()
		return true
	}
	if len(c.buf) < c.size {
		c.buf = append(c.buf, v)
		c.raceSendBuf()
		raceOn()
		return true
	}
	raceOn()
	return false
}

// RecvReady reports whether a receive would complete now.
//
//go:norace
func (c *Chan[T]) recvReadySync() bool {
	return len(c.buf) > 0 || c.hasAlive(&c.sendq) || c.closed
}

// TryRecv receives without blocking. done reports whether it did; ok is
// false for a closed, drained channel.
//
//go:norace
func (c *Chan[T]) tryRecvSync() (v T, ok, done bool) {
	raceOff()
	if len(c.buf) > 0 {
		c.raceRecvBuf()
		v = c.buf[0]
		var zero T
		c.buf[0] = zero
		c.buf = c.buf[1:]
		if len(c.buf) == 0 {
			c.buf = c.buf[:0:0]
		}
		if sw := c.popAlive(&c.sendq); sw != nil {
			c.buf = append(c.buf, sw.Val)
			c.raceMoveIn(sw)
			c.fire(sw)
		}
		raceOn()
		return v, true, true
	}
	if sw := c.popAlive(&c.sendq); sw != nil {
		c.raceRecvFrom(sw)
		c.fire(sw)
		raceOn()
		return sw.Val, true, true
	}
	if c.closed {
		c.raceRecvClosed()
		raceOn()
		return v, false, true
	}
	raceOn()
	return v, false, false
}

// Send is c <- v from the current task.
//
//go:norace
func (c *Chan[T]) sendSync(v T) {
	s := c.s
	if !s.YieldOn("chan", &c.obj) {
		return // a goroutine of no run: dropped ([foreign-caller-survives])
	}
	if c.TrySend(v) {
		return
	}
	raceOff()
	w := &Waiter[T]{t: s.Current(), Val: v}
	c.sendq = append(c.sendq, w)
	w.racePark()
	s.ParkLazy(func() string { return fmt.Sprintf("send on %s (buffer %d/%d)", c, len(c.buf), c.size) })
	c.RaceWoke(w, false)
	raceOn()
	if w.ClosedPanic {
		panic(RuntimeError("send on closed channel"))
	}
}

// Recv is <-c from the current task.
//
//go:norace
func (c *Chan[T]) recvSync() (T, bool) {
	s := c.s
	if !s.YieldOn("chan", &c.obj) {
		var zero T
		return zero, false // a goroutine of no run ([foreign-caller-survives])
	}
	if v, ok, done := c.TryRecv(); done {
		return v, ok
	}
	raceOff()
	w := &Waiter[T]{t: s.Current()}
	c.recvq = append(c.recvq, w)
	w.racePark()
	s.ParkLazy(func() string { return fmt.Sprintf("receive from %s (empty)", c) })
	c.RaceWoke(w, true)
	raceOn()
	return w.Val, w.OK
}

// Close is close(c) from the current task.
//
//go:norace
func (c *Chan[T]) closeSync() {
	if c.s.YieldOn("chan", &c.obj) {
		c.CloseNow()
	}
}

// CloseNow closes without yielding. Usable from timer callbacks.
//
//go:norace
func (c *Chan[T]) closeNowSync() {
	if c.closed {
		panic(RuntimeError("close of closed channel"))
	}
	raceOff()
	c.raceClose()
	c.closed = true
	for w := c.popAlive(&c.recvq); w != nil; w = c.popAlive(&c.recvq) {
		var zero T
		w.Val, w.OK = zero, false
		c.fire(w)
	}
	for w := c.popAlive(&c.sendq); w != nil; w = c.popAlive(&c.sendq) {
		w.ClosedPanic = true
		c.fire(w)
	}
	raceOn()
}

// EnqueueRecv registers the current task as one receiving arm of a select.
//
//go:norace
func (c *Chan[T]) enqueueRecvSync(sel *SelState, idx int) *Waiter[T] {
	raceOff()
	w := &Waiter[T]{t: c.s.Current(), sel: sel, idx: idx}
	if w.t != nil { // else a goroutine of no run: never enqueued
		c.recvq = append(c.recvq, w)
		w.racePark()
	}
	raceOn()
	return w
}

// EnqueueSend registers the current task as one sending arm of a select.
//
//go:norace
func (c *Chan[T]) enqueueSendSync(sel *SelState, idx int, v T) *Waiter[T] {
	raceOff()
	w := &Waiter[T]{t: c.s.Current(), sel: sel, idx: idx, Val: v}
	if w.t != nil {
		c.sendq = append(c.sendq, w)
		w.racePark()
	}
	raceOn()
	return w
}

// Sched returns the channel's scheduler.
//
//go:norace
func (c *Chan[T]) Sched() *Scheduler { return c.s }

// SendReady: see sendReadySync (Design B: on the task's executor).
//
//go:norace
func (c *Chan[T]) SendReady() bool {
	if kitRoute {
		c := c.hidden()
		var r bool
		c.s.Kit(func() { r = c.sendReadySync() })
		return r
	}
	return c.sendReadySync()
}

// TrySend: see trySendSync (Design B: on the task's executor).
//
//go:norace
func (c *Chan[T]) TrySend(v T) bool {
	if kitRoute {
		c := c.hidden()
		var r bool
		c.s.Kit(func() { r = c.trySendSync(v) })
		return r
	}
	return c.trySendSync(v)
}

// RecvReady: see recvReadySync (Design B: on the task's executor).
//
//go:norace
func (c *Chan[T]) RecvReady() bool {
	if kitRoute {
		c := c.hidden()
		var r bool
		c.s.Kit(func() { r = c.recvReadySync() })
		return r
	}
	return c.recvReadySync()
}

// Send: see sendSync (Design B: on the task's executor).
//
//go:norace
func (c *Chan[T]) Send(v T) {
	if kitRoute {
		c := c.hidden()
		c.s.Kit(func() { c.sendSync(v) })
		return
	}
	c.sendSync(v)
}

// Close: see closeSync (Design B: on the task's executor).
//
//go:norace
func (c *Chan[T]) Close() {
	if kitRoute {
		c := c.hidden()
		c.s.Kit(func() { c.closeSync() })
		return
	}
	c.closeSync()
}

// CloseNow: see closeNowSync (Design B: on the task's executor).
//
//go:norace
func (c *Chan[T]) CloseNow() {
	if kitRoute {
		c := c.hidden()
		c.s.Kit(func() { c.closeNowSync() })
		return
	}
	c.closeNowSync()
}

// EnqueueRecv: see enqueueRecvSync (Design B: on the task's executor).
//
//go:norace
func (c *Chan[T]) EnqueueRecv(sel *SelState, idx int) *Waiter[T] {
	if kitRoute {
		c := c.hidden()
		var r *Waiter[T]
		c.s.Kit(func() { r = c.enqueueRecvSync(sel, idx) })
		return r
	}
	return c.enqueueRecvSync(sel, idx)
}

// EnqueueSend: see enqueueSendSync (Design B: on the task's executor).
//
//go:norace
func (c *Chan[T]) EnqueueSend(sel *SelState, idx int, v T) *Waiter[T] {
	if kitRoute {
		c := c.hidden()
		var r *Waiter[T]
		c.s.Kit(func() { r = c.enqueueSendSync(sel, idx, v) })
		return r
	}
	return c.enqueueSendSync(sel, idx, v)
}

// TryRecv: see tryRecvSync (Design B: on the task's executor).
//
//go:norace
func (c *Chan[T]) TryRecv() (v T, ok, done bool) {
	if kitRoute {
		c := c.hidden()
		c.s.Kit(func() { v, ok, done = c.tryRecvSync() })
		return
	}
	return c.tryRecvSync()
}

// Recv: see recvSync (Design B: on the task's executor).
//
//go:norace
func (c *Chan[T]) Recv() (v T, ok bool) {
	if kitRoute {
		c := c.hidden()
		c.s.Kit(func() { v, ok = c.recvSync() })
		return
	}
	return c.recvSync()
}

// hidden is c, hidden from escape analysis (BD): a routed operation's
// closure holds the channel, which would make every value c is reached
// from leak, the real path's too (a select's cases and their callbacks:
// TestRealPathAllocs). c is a heap object the caller holds meanwhile.
//
//go:nosplit
//go:norace
func (c *Chan[T]) hidden() *Chan[T] { return (*Chan[T])(noescape(unsafe.Pointer(c))) }
