package dst

import (
	"context"
	"reflect"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// Case is one arm of a Select: OnRecv, OnSend, OnDone or Default.
type Case interface {
	isNil() bool
	isDefault() bool
	// simulated World
	isNative() bool // on a native Go channel, which no simulated wait sees
	ready() bool
	commit()
	// enqueue waits on the case, as arm idx of sel, and returns its
	// waiter; complete runs the case once the select woke for it.
	enqueue(sel *sched.SelState, idx int) (waiter any)
	complete(waiter any)
	// real World
	realCase() reflect.SelectCase
	realDone(v reflect.Value, ok bool)
}

// Op is a Case on a channel of T: what OnRecv, OnSend and OnDone return,
// and what Select2 and Select3 take. It is a small value; Select2 and
// Select3 don't allocate for it.
type Op[T any] struct {
	c    Chan[T]
	send bool
	v    T             // the value to send
	recv func(T, bool) // a receive's function
	sent func()        // a send's function (may be nil)
}

// OnRecv is `case v, ok := <-c: fn(v, ok)`. A nil fn is an empty body
// (`case <-c:`), as for every case ([nil-case-is-empty]).
func OnRecv[T any](c Chan[T], fn func(v T, ok bool)) Op[T] { return Op[T]{c: c, recv: fn} }

// OnSend is `case c <- v: fn()`. fn may be nil.
func OnSend[T any](c Chan[T], v T, fn func()) Op[T] {
	c.sendable("send on")
	return Op[T]{c: c, send: true, v: v, sent: fn}
}

// OnDone is `case <-ctx.Done(): fn()`. fn may be nil.
func OnDone(ctx context.Context, fn func()) Op[struct{}] {
	if fn == nil {
		return OnRecv[struct{}](Done(ctx), nil)
	}
	return OnRecv(Done(ctx), func(struct{}, bool) { fn() })
}

// Default is `default: fn()`. fn may be nil.
func Default(fn func()) Case { return defaultCase{fn} }

// Select is the select statement: it runs exactly one case's function. If
// some cases are ready it picks one at random (seeded in a simulated
// World); otherwise it runs Default if present, or waits until a case is
// ready. Cases on nil channels are never ready; with no cases it blocks
// forever.
//
// In a simulated World a case on a native Go channel (one wrapped by
// RecvOnly) fails the run with an EscapeError: the simulation can't wait
// on it, and a case that is quietly never ready would hide a bug.
//
// Verified:
//   - [native-select-fails] In a simulation, Select, Select2 and Select3
//     with a case on a native channel, in any position, with or without a
//     Default, ready or not, fail the run with an EscapeError naming the
//     select's line. A nil native channel stays a nil channel, and the
//     real World waits on a native one as before.
//
// In the real World it uses reflection (about 4x the cost of a native
// select); Select2 and Select3 are native for two or three cases.
func Select(w *World, cases ...Case) {
	if w.s == nil {
		realSelect(cases)
		return
	}
	s := w.s
	if !s.Yield() {
		return // a goroutine of no run: no case runs ([foreign-caller-survives])
	}
	for _, c := range cases {
		if c.isNative() {
			s.Escape(nativeInSelect)
		}
	}
	var def Case
	for _, i := range s.Perm(len(cases)) {
		c := cases[i]
		switch {
		case c.isDefault():
			def = c
		case c.isNil():
		case c.ready():
			c.commit()
			return
		}
	}
	if def != nil {
		def.commit()
		return
	}
	sel := &sched.SelState{}
	var buf [4]any // the waiters, on the stack for a select of up to 4 cases
	waiters := buf[:0]
	if len(cases) > len(buf) {
		waiters = make([]any, 0, len(cases))
	}
	n := 0
	for i, c := range cases {
		var w any
		if !c.isNil() {
			w = c.enqueue(sel, i)
			n++
		}
		waiters = append(waiters, w)
	}
	if n == 0 {
		s.Park("select with no cases that can proceed (nil channels)")
		panic("unreachable")
	}
	s.Park("select")
	cases[sel.Index].complete(waiters[sel.Index])
}

func realSelect(cases []Case) {
	rc := make([]reflect.SelectCase, len(cases))
	for i, c := range cases {
		rc[i] = c.realCase()
	}
	i, v, ok := reflect.Select(rc)
	cases[i].realDone(v, ok)
}

// fire runs the case's function: a receive's with (v, ok), a send's.
func (o Op[T]) fire(v T, ok bool) {
	if o.send {
		if o.sent != nil {
			o.sent()
		}
		return
	}
	if o.recv != nil {
		o.recv(v, ok)
	}
}

func (o Op[T]) isNil() bool     { return o.c.sim == nil }
func (o Op[T]) isDefault() bool { return false }
func (o Op[T]) isNative() bool  { return o.c.sim == nil && o.c.ro != nil }

const nativeInSelect = "a select has a case on a native Go channel (dst.RecvOnly wraps one, or a real World made it): a simulated World can't wait on it, so the case would never be ready. Make the channel with dst.MakeChan(w, n), or fake the library that hands it out"

// ready polls the case, as selectgo's first pass: for a send, with
// selectgo's read of the channel under race detection
// ([race-chan-close-send]).
func (o Op[T]) ready() bool {
	if o.send {
		raceReadWord(o.c.sim.RaceAddr())
		return o.c.sim.SendReady()
	}
	return o.c.sim.RecvReady()
}

func (o Op[T]) commit() {
	if o.send {
		o.c.sim.TrySend(o.v)
		o.fire(o.v, true)
		return
	}
	v, ok, _ := o.c.sim.TryRecv()
	o.fire(v, ok)
}

func (o Op[T]) enqueue(sel *sched.SelState, idx int) any {
	if o.send {
		return o.c.sim.EnqueueSend(sel, idx, o.v)
	}
	return o.c.sim.EnqueueRecv(sel, idx)
}

func (o Op[T]) complete(waiter any) {
	w := waiter.(*sched.Waiter[T])
	o.c.sim.RaceWoke(w, !o.send) // race detection: what completed this arm
	if o.send {
		if w.ClosedPanic {
			panic(sched.RuntimeError("send on closed channel")) // a runtime.Error, as Go's ([chan-panics-match-go])
		}
		o.fire(o.v, true)
		return
	}
	o.fire(w.Val, w.OK)
}

func (o Op[T]) realCase() reflect.SelectCase {
	r, s := realChans(o.c, o.send)
	if o.send {
		v := o.v // only this copy escapes (taking &o.v would move all of o)
		return reflect.SelectCase{Dir: reflect.SelectSend, Chan: reflect.ValueOf(s), Send: reflect.ValueOf(&v).Elem()}
	}
	return reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(r)}
}

func (o Op[T]) realDone(v reflect.Value, ok bool) {
	if ok && !o.send {
		var x T
		reflect.ValueOf(&x).Elem().Set(v)
		o.fire(x, true)
		return
	}
	var zero T
	o.fire(zero, ok)
}

type defaultCase struct{ fn func() }

func (d defaultCase) isNil() bool                      { return false }
func (d defaultCase) isDefault() bool                  { return true }
func (d defaultCase) isNative() bool                   { return false }
func (d defaultCase) ready() bool                      { return true }
func (d defaultCase) commit()                          { d.run() }
func (d defaultCase) enqueue(*sched.SelState, int) any { return nil }
func (d defaultCase) complete(any)                     {}
func (d defaultCase) realCase() reflect.SelectCase {
	return reflect.SelectCase{Dir: reflect.SelectDefault}
}
func (d defaultCase) realDone(reflect.Value, bool) { d.run() }
func (d defaultCase) run() {
	if d.fn != nil {
		d.fn()
	}
}
