package dst

// Design BD (the race POC): a simulated select's kit work (the yield, the
// seeded pick, the ready checks, the commit or the waits and the park) is
// one kit request, run on the task's executor; the chosen case's function
// then runs on the caller's goroutine. Each arm's channel side is copied
// off the caller's stack (selArm): an executor must never reach memory on
// a task's stack, which may move while the task waits; and the copy hides
// the case's function from escape analysis, so the real World's Select2
// and Select3 still don't allocate for their cases.

import (
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// selArm is a case's channel side, on the heap.
type selArm interface {
	readyK() bool
	commitK()
	enqueueK(sel *sched.SelState, idx int) any
	completeK(waiter any)
}

type opArm[T any] struct {
	c    *sched.Chan[T]
	send bool
	v    T    // the value to send, or the one received
	ok   bool // a receive's ok
}

// kitArm is o's channel side (nil for a nil channel's case), read through
// pointers escape analysis doesn't follow: o stays the caller's.
//
//go:norace
func (o Op[T]) kitArm() selArm {
	p := (*Op[T])(noescapeOp(unsafe.Pointer(&o)))
	if p.c.sim == nil {
		return nil
	}
	a := &opArm[T]{c: p.c.sim, send: p.send}
	if p.send {
		a.v = p.v
	}
	return a
}

//go:nosplit
func noescapeOp(p unsafe.Pointer) unsafe.Pointer {
	x := uintptr(p)
	return unsafe.Pointer(x ^ 0)
}

//go:norace
func (a *opArm[T]) readyK() bool {
	if a.send {
		return a.c.SendReady()
	}
	return a.c.RecvReady()
}

//go:norace
func (a *opArm[T]) commitK() {
	if a.send {
		a.c.TrySend(a.v)
		a.ok = true
		return
	}
	a.v, a.ok, _ = a.c.TryRecv()
}

//go:norace
func (a *opArm[T]) enqueueK(sel *sched.SelState, idx int) any {
	if a.send {
		return a.c.EnqueueSend(sel, idx, a.v)
	}
	return a.c.EnqueueRecv(sel, idx)
}

//go:norace
func (a *opArm[T]) completeK(waiter any) {
	w := waiter.(*sched.Waiter[T])
	a.c.RaceWoke(w, !a.send) // the race spike: what completed this arm
	if a.send {
		if w.ClosedPanic {
			panic(sched.RuntimeError("send on closed channel")) // a runtime.Error, as Go's ([chan-panics-match-go])
		}
		a.ok = true
		return
	}
	a.v, a.ok = w.Val, w.OK
}

// fireArm runs o's function with what its arm did (on the caller).
func (o Op[T]) fireArm(a selArm) {
	x := a.(*opArm[T])
	if o.send {
		o.fire(o.v, true)
		return
	}
	o.fire(x.v, x.ok)
}

// selectKit is a select's kit work over arms (nil: a nil channel's case;
// def: a Default's index, or -1). It returns the case that ran (-1: none,
// a goroutine of no run). The order of the yield, the draw and every
// channel operation is the one Select, select2Sim and select3Sim had.
//
//go:norace
func selectKit(s *sched.Scheduler, arms []selArm, defs []bool) (chosen int) {
	chosen = -1
	s.Kit(func() {
		if !s.Yield() {
			return // a goroutine of no run: no case runs ([foreign-caller-survives])
		}
		def := -1
		for _, i := range s.Perm(len(arms)) {
			switch {
			case defs != nil && defs[i]:
				def = i
			case arms[i] == nil:
			case arms[i].readyK():
				arms[i].commitK()
				chosen = i
				return
			}
		}
		if def >= 0 {
			chosen = def
			return
		}
		sel := &sched.SelState{}
		waiters := make([]any, len(arms))
		n := 0
		for i, a := range arms {
			if a != nil {
				waiters[i] = a.enqueueK(sel, i)
				n++
			}
		}
		if n == 0 {
			s.Park("select with no cases that can proceed (nil channels)")
			panic("unreachable")
		}
		s.Park("select")
		arms[sel.Index].completeK(waiters[sel.Index])
		chosen = sel.Index
	})
	return chosen
}
