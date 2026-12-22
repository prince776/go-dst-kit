package dst

import (
	"iter"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// Chan is a channel of T for a World: a plain Go channel in the real
// World, a model of one in the simulated World. The zero Chan is a nil
// channel: sends and receives block forever, and it's never ready in a
// Select.
type Chan[T any] struct {
	rw  chan T   // real, bidirectional
	ro  <-chan T // real, receive side
	sim *sched.Chan[T]
}

// A simulated channel handed out receive-only (a timer's C, a context's
// Done) is marked on the simulated channel itself (sched.Chan.Kind), as
// Go's types make the real ones ([timer-chans-receive-only]); a timer's
// has Go 1.23's Len and Cap ([timer-chans-unbuffered]). The mark is not
// a field of Chan: that would make every Chan, and so every Op a Select2
// passes, bigger on the real World's path too.
const (
	recvOnly  = sched.ChanRecvOnly
	timerChan = sched.ChanTimer
)

// kind is a simulated channel's mark, and 0 for any other.
func (c Chan[T]) kind() uint8 {
	if c.sim == nil {
		return 0
	}
	return c.sim.Kind
}

// sendable panics for a receive-only channel, simulated or real.
func (c Chan[T]) sendable(op string) {
	if c.kind()&recvOnly != 0 || (c.rw == nil && c.ro != nil) {
		panic("dst: " + op + " a receive-only channel")
	}
}

// MakeChan is make(chan T, size).
func MakeChan[T any](w *World, size int) Chan[T] {
	if w.s != nil {
		return Chan[T]{sim: sched.NewChan[T](w.s, size)}
	}
	c := make(chan T, size)
	return Chan[T]{rw: c, ro: c}
}

// RecvOnly adapts a real receive-only channel (from a library) for the
// real World. A simulated World can't wait on it: a Select with a case on
// it fails the run ([native-select-fails]), and a Recv that has to wait
// is reported as blocked outside the World.
func RecvOnly[T any](c <-chan T) Chan[T] { return Chan[T]{ro: c} }

// Raw returns the native channel behind c in the real World, for APIs
// that hand out a <-chan T and callers that select on it with other
// native channels. In a simulated World there is no native channel: Raw
// panics, and simulated callers use c itself.
func (c Chan[T]) Raw() <-chan T {
	if c.sim != nil {
		panic("dst: Raw on a simulated channel: a simulated World waits on the dst.Chan itself")
	}
	return c.ro
}

func (c Chan[T]) isNil() bool { return c.sim == nil && c.ro == nil }

// Send is c <- v.
func (c Chan[T]) Send(v T) {
	switch {
	case c.sim != nil:
		c.sendable("send on")
		raceReadWord(c.sim.RaceAddr()) // race detection: chansend's read of the channel ([race-chan-close-send])
		c.sim.Send(v)
	case c.rw != nil:
		c.rw <- v
	case c.ro != nil:
		panic("dst: send on a receive-only channel")
	default:
		blockForever("send on nil channel")
	}
}

// Recv is v, ok := <-c.
func (c Chan[T]) Recv() (T, bool) {
	switch {
	case c.sim != nil:
		return c.sim.Recv()
	case c.ro != nil:
		v, ok := <-c.ro
		return v, ok
	default:
		blockForever("receive from nil channel")
		panic("unreachable")
	}
}

// Close is close(c).
func (c Chan[T]) Close() {
	switch {
	case c.sim != nil:
		c.sendable("close of")
		raceWriteWord(c.sim.RaceAddr()) // race detection: closechan's write of the channel ([race-chan-close-send])
		c.sim.Close()
	case c.rw != nil:
		close(c.rw)
	case c.ro != nil:
		panic("dst: close of a receive-only channel")
	default:
		panic(sched.RuntimeError("close of nil channel")) // a runtime.Error, as Go's
	}
}

// TrySend sends if it can without waiting, like a select with a default
// case, and reports whether it did.
func (c Chan[T]) TrySend(v T) bool {
	switch {
	case c.sim != nil:
		c.sendable("send on")
		if !c.sim.Sched().YieldOn("chan", c.sim.ObjID()) {
			return false // a goroutine of no run ([foreign-caller-survives])
		}
		raceReadWord(c.sim.RaceAddr())
		return c.sim.TrySend(v)
	case c.rw != nil:
		select {
		case c.rw <- v:
			return true
		default:
			return false
		}
	case c.ro != nil:
		panic("dst: send on a receive-only channel")
	default:
		return false
	}
}

// TryRecv receives if it can without waiting. received reports whether it
// did; ok is false if the channel is closed and drained.
func (c Chan[T]) TryRecv() (v T, ok, received bool) {
	switch {
	case c.sim != nil:
		if !c.sim.Sched().YieldOn("chan", c.sim.ObjID()) {
			return v, false, false // a goroutine of no run ([foreign-caller-survives])
		}
		return c.sim.TryRecv()
	case c.ro != nil:
		select {
		case v, ok = <-c.ro:
			return v, ok, true
		default:
			return v, false, false
		}
	default:
		return v, false, false
	}
}

// All receives until the channel is closed: `for v := range c.All()` is
// `for v := range c`.
func (c Chan[T]) All() iter.Seq[T] {
	return func(yield func(T) bool) {
		for {
			v, ok := c.Recv()
			if !ok || !yield(v) {
				return
			}
		}
	}
}

// Len is len(c).
func (c Chan[T]) Len() int {
	switch {
	case c.kind()&timerChan != 0:
		return 0 // Go 1.23's timer channels are synchronous
	case c.sim != nil:
		return c.sim.Len()
	case c.ro != nil:
		return len(c.ro)
	}
	return 0
}

// Cap is cap(c).
func (c Chan[T]) Cap() int {
	switch {
	case c.kind()&timerChan != 0:
		return 0
	case c.sim != nil:
		return c.sim.Cap()
	case c.ro != nil:
		return cap(c.ro)
	}
	return 0
}

// blockForever is a nil-channel operation: it parks a simulated goroutine
// (so a deadlock is reported) and blocks a real one.
func blockForever(why string) {
	if t := sched.CurrentTask(); t != nil {
		t.Sched().Park(why)
		panic("unreachable")
	}
	select {}
}
