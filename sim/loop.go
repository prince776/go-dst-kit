// Package sim is the core of a deterministic simulation: a single-threaded
// discrete-event loop with a virtual clock, and a seeded random generator.
//
// Everything in a simulation happens as an event on one Loop: a node's tick,
// a packet arriving, a disk write completing, a crash, a client request.
// The loop runs one event at a time, in virtual-time order. Time jumps
// straight to the next event, so an hour of a quiet cluster costs
// microseconds. With all randomness drawn from a Rand seeded once, the whole
// run is a pure function of the seed: a failure replays exactly.
//
// The loop also keeps a fingerprint of the run, a hash of everything traced.
// Running a seed twice and comparing fingerprints is how you find out that
// something nondeterministic has leaked in (a map iteration, the wall clock,
// a goroutine). Checkpoints narrow down where.
//
// Nothing in this package starts a goroutine, reads the wall clock, or uses
// global randomness.
//
// Children: Loop, Rand, Timer
// Depends on: platform
package sim

import (
	"container/heap"
	"encoding/binary"
	"hash"
	"hash/fnv"
	"time"

	"github.com/prince776/go-dst-kit/platform"
)

// Loop is a single-threaded discrete-event scheduler with a virtual clock.
// It is not safe for concurrent use.
//
// Verified:
//   - [time-order] Events run in nondecreasing virtual time. Events
//     scheduled for the same instant run in the order they were scheduled,
//     never in heap or map order.
//   - [no-time-travel] Scheduling an event in the past runs it at the
//     current time. Now never decreases.
//   - [run-until] RunUntil(t, nil) runs exactly the events scheduled at or
//     before t (including ones those events schedule at or before t), and
//     leaves Now at t.
//   - [stop-prevents] A Timer stopped before its event runs never runs, and
//     Stop reports true exactly when it prevented the run.
//   - [fingerprint] Two loops that trace the same records at the same
//     virtual times have the same fingerprint. Changing a label, a value,
//     the bytes or the time of any record changes it.
//   - [checkpoints] After every CheckpointEvery steps the loop records the
//     fingerprint so far, so two runs' checkpoints agree up to the first
//     divergence.
type Loop struct {
	now   time.Duration
	seq   uint64
	steps uint64
	q     eventQueue

	trace       hash.Hash64
	checkpoints []uint64

	// CheckpointEvery is how many steps pass between recorded fingerprints.
	// Zero disables checkpoints. NewLoop sets it to 1000.
	CheckpointEvery uint64
	// OnTrace, if set, is called with every traced record (for verbose
	// logs). It must not schedule events.
	OnTrace func(now time.Duration, step uint64, label string)
}

type event struct {
	at      time.Duration
	seq     uint64
	fn      func()
	stopped bool
}

type eventQueue []*event

func (q eventQueue) Len() int { return len(q) }
func (q eventQueue) Less(i, j int) bool {
	if q[i].at != q[j].at {
		return q[i].at < q[j].at
	}
	return q[i].seq < q[j].seq
}
func (q eventQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *eventQueue) Push(x any)   { *q = append(*q, x.(*event)) }
func (q *eventQueue) Pop() any {
	old := *q
	e := old[len(old)-1]
	old[len(old)-1] = nil
	*q = old[:len(old)-1]
	return e
}

// NewLoop returns a loop at virtual time 0.
func NewLoop() *Loop {
	return &Loop{trace: fnv.New64a(), CheckpointEvery: 1000}
}

// Now is the virtual time elapsed since the start of the simulation.
func (l *Loop) Now() time.Duration { return l.now }

// Steps is the number of events run so far.
func (l *Loop) Steps() uint64 { return l.steps }

// Pending is the number of scheduled events not yet run (including stopped
// timers not yet discarded).
func (l *Loop) Pending() int { return l.q.Len() }

// Timer is a handle to a scheduled event.
type Timer struct{ e *event }

// Stop prevents the event from running. It reports whether it did so:
// false if the event already ran or was already stopped.
func (t Timer) Stop() bool {
	if t.e == nil || t.e.stopped || t.e.fn == nil {
		return false
	}
	t.e.stopped = true
	return true
}

// At schedules fn to run at virtual time t, or now if t is in the past.
func (l *Loop) At(t time.Duration, fn func()) Timer {
	if t < l.now {
		t = l.now
	}
	l.seq++
	e := &event{at: t, seq: l.seq, fn: fn}
	heap.Push(&l.q, e)
	return Timer{e}
}

// After schedules fn to run d after now.
func (l *Loop) After(d time.Duration, fn func()) Timer { return l.At(l.now+d, fn) }

// Step runs the next event that wasn't stopped. It returns false if none
// remain.
func (l *Loop) Step() bool {
	for l.q.Len() > 0 {
		e := heap.Pop(&l.q).(*event)
		if e.stopped {
			continue
		}
		l.now = e.at
		l.steps++
		fn := e.fn
		e.fn = nil // marks it as run, for Timer.Stop
		fn()
		if l.CheckpointEvery > 0 && l.steps%l.CheckpointEvery == 0 {
			l.checkpoints = append(l.checkpoints, l.trace.Sum64())
		}
		return true
	}
	return false
}

// RunUntil runs events scheduled at or before t, in order, until stop
// returns true (checked after each event) or none remain. If it wasn't
// stopped, it then advances Now to t.
func (l *Loop) RunUntil(t time.Duration, stop func() bool) {
	for {
		l.dropStopped()
		if l.q.Len() == 0 || l.q[0].at > t {
			break
		}
		l.Step()
		if stop != nil && stop() {
			return
		}
	}
	if l.now < t {
		l.now = t
	}
}

func (l *Loop) dropStopped() {
	for l.q.Len() > 0 && l.q[0].stopped {
		heap.Pop(&l.q)
	}
}

// Trace mixes a record into the run's fingerprint: the current virtual
// time, a label and any number of values.
func (l *Loop) Trace(label string, vals ...uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(l.now))
	l.trace.Write(b[:])
	binary.LittleEndian.PutUint64(b[:], uint64(len(label)))
	l.trace.Write(b[:])
	l.trace.Write([]byte(label))
	for _, v := range vals {
		binary.LittleEndian.PutUint64(b[:], v)
		l.trace.Write(b[:])
	}
	if l.OnTrace != nil {
		l.OnTrace(l.now, l.steps, label)
	}
}

// TraceBytes mixes a record with a byte payload (for example a message)
// into the fingerprint.
func (l *Loop) TraceBytes(label string, p []byte) {
	l.Trace(label, uint64(len(p)))
	l.trace.Write(p)
}

// Fingerprint is the hash of everything traced so far.
func (l *Loop) Fingerprint() uint64 { return l.trace.Sum64() }

// Checkpoints returns the fingerprints recorded every CheckpointEvery steps.
func (l *Loop) Checkpoints() []uint64 { return l.checkpoints }

// Clock returns a platform.Clock that reads epoch plus the loop's virtual
// time.
//
// Verified:
//   - [clock-follows-loop] Now() is always epoch plus the loop's Now.
func (l *Loop) Clock(epoch time.Time) platform.Clock { return loopClock{l, epoch} }

type loopClock struct {
	l     *Loop
	epoch time.Time
}

func (c loopClock) Now() time.Time { return c.epoch.Add(c.l.now) }
