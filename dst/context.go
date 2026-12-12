package dst

import (
	"context"
	"fmt"
	"time"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/worldhook"
)

// WithCancel is context.WithCancel for a World.
//
// In a simulated World, derive contexts only with WithCancel, WithTimeout
// and WithDeadline. context.WithValue on top of them is fine everywhere.
// A context.WithCancel (or WithCancelCause) child of one may be made and
// passed along, and is canceled with it, but a simulated goroutine can't
// wait on it (Done, OnDone, AfterDone) or derive a dst context from it:
// those panic, naming the type, since only its parent's cancellation
// goes through the World. context.WithTimeout and context.AfterFunc are
// not fine: they use real timers or goroutines.
//
// Verified:
//   - [real-done-is-ctx-done] In the real World, Done, OnDone and
//     AfterDone ask a context for its Done (and register context.AfterFunc)
//     and nothing more: no Value lookup down its chain, while no
//     simulation runs.
//   - [foreign-ctx-fails] In a simulation, a goroutine started with a raw
//     go statement that calls Done or Err on a simulated context (or on a
//     context.WithValue of one) fails the run with an EscapeError naming
//     the method. Standard children (context.WithCancel, WithValue),
//     dst.AfterDone, the World's own goroutines waiting on Done, and a
//     read of the context after the run don't (tested in dsttest).
func WithCancel(w *World, parent context.Context) (context.Context, context.CancelFunc) {
	if w.s == nil {
		ctx, cancel := context.WithCancel(parent)
		if sched.Active() { // no Value walk in production
			ctx = realClaim(w, parent, ctx, "WithCancel")
		}
		return ctx, cancel
	}
	c := newSimCtx(w, parent, "WithCancel")
	return c, func() { c.cancel(context.Canceled, nil) }
}

// WithCancelCause is context.WithCancelCause for a World: cancel records
// its cause, which context.Cause returns (Canceled for a nil cause).
func WithCancelCause(w *World, parent context.Context) (context.Context, context.CancelCauseFunc) {
	if w.s == nil {
		ctx, cancel := context.WithCancelCause(parent)
		if sched.Active() {
			ctx = realClaim(w, parent, ctx, "WithCancelCause")
		}
		return ctx, cancel
	}
	c := newSimCtx(w, parent, "WithCancelCause")
	return c, func(cause error) { c.cancel(context.Canceled, cause) }
}

// WithTimeout is context.WithTimeout for a World: the deadline follows the
// World's clock.
func WithTimeout(w *World, parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if w.s == nil {
		ctx, cancel := context.WithTimeout(parent, d)
		if sched.Active() {
			ctx = realClaim(w, parent, ctx, "WithTimeout")
		}
		return ctx, cancel
	}
	return withDeadline(w, parent, w.after(d), nil, "WithTimeout")
}

// WithTimeoutCause is context.WithTimeoutCause for a World: when the
// timeout expires, context.Cause returns cause.
func WithTimeoutCause(w *World, parent context.Context, d time.Duration, cause error) (context.Context, context.CancelFunc) {
	if w.s == nil {
		ctx, cancel := context.WithTimeoutCause(parent, d, cause)
		if sched.Active() {
			ctx = realClaim(w, parent, ctx, "WithTimeoutCause")
		}
		return ctx, cancel
	}
	return withDeadline(w, parent, w.after(d), cause, "WithTimeoutCause")
}

// WithDeadline is context.WithDeadline for a World.
func WithDeadline(w *World, parent context.Context, deadline time.Time) (context.Context, context.CancelFunc) {
	if w.s == nil {
		ctx, cancel := context.WithDeadline(parent, deadline)
		if sched.Active() {
			ctx = realClaim(w, parent, ctx, "WithDeadline")
		}
		return ctx, cancel
	}
	return withDeadline(w, parent, deadline, nil, "WithDeadline")
}

// WithDeadlineCause is context.WithDeadlineCause for a World: when the
// deadline passes, context.Cause returns cause.
func WithDeadlineCause(w *World, parent context.Context, deadline time.Time, cause error) (context.Context, context.CancelFunc) {
	if w.s == nil {
		ctx, cancel := context.WithDeadlineCause(parent, deadline, cause)
		if sched.Active() {
			ctx = realClaim(w, parent, ctx, "WithDeadlineCause")
		}
		return ctx, cancel
	}
	return withDeadline(w, parent, deadline, cause, "WithDeadlineCause")
}

// after is the deadline WithTimeout(d) passes to withDeadline. It can't
// be w.Now().Add(d): Add overflows the wall clock for a huge d (a
// keepalive's "never"), making the deadline look past. The local clock
// reading saturates instead ([huge-durations-saturate]). The wall time is
// simNow's, with the saturated reading: for a duration that doesn't
// saturate it is exactly Now().Add(d), era and steps included.
func (w *World) after(d time.Duration) time.Time {
	local := sched.SatAdd(w.m.LocalNow(), d)
	if e := w.m.Era(); e.Loc != nil {
		return w.epoch.Add(local + e.Steps).In(e.Loc)
	}
	return w.epoch.Add(local)
}

// withDeadline is a simulated WithDeadlineCause (a nil cause: the
// deadline's own error).
func withDeadline(w *World, parent context.Context, deadline time.Time, cause error, api string) (context.Context, context.CancelFunc) {
	c := newSimCtx(w, parent, api)
	cancel := func() { c.cancel(context.Canceled, nil) }
	if pd, ok := parent.Deadline(); ok && w.local(pd) <= w.local(deadline) {
		return c, cancel // the parent's earlier deadline cancels us
	}
	c.deadline, c.hasDeadline = deadline, true
	if w.Until(deadline) <= 0 {
		c.cancel(context.DeadlineExceeded, cause)
	} else if c.err == nil {
		// The deadline is in this host's local time.
		// A deadline of an incarnation that died never fires
		// ([dead-runs-nothing]). Its cancel runs the context package's
		// code (the inner context's mutex): under race detection on a
		// goroutine of its own, after this arming, as Go's timer runs
		// it, never on the loop ([race-loop-no-task-clock]).
		c.timer = w.s.AtGo(w.m.Inc(), w.m.TrueAt(w.local(deadline)), func() { c.cancel(context.DeadlineExceeded, cause) })
	}
	return c, cancel
}

// Done returns a channel that is closed when ctx is done, for waiting on a
// context in a World (Select with OnDone, or Done(ctx).Recv()).
func Done(ctx context.Context) Chan[struct{}] {
	if c, ok := ctx.(*simCtx); ok {
		return Chan[struct{}]{sim: c.sig}
	}
	d := ctx.Done()
	if d == nil {
		return Chan[struct{}]{} // never done
	}
	if sched.Active() { // no Value walk in production ([real-done-is-ctx-done])
		if c, ok := ctx.Value(simCtxKey{}).(*simCtx); ok && c.inner.Done() == d {
			return Chan[struct{}]{sim: c.sig}
		}
		if sched.CurrentTask() != nil {
			panic(fmt.Sprintf("dst: a simulated World can't wait on a %T; derive contexts with dst.WithCancel, WithTimeout or WithDeadline", ctx))
		}
	}
	return RecvOnly(d)
}

type simCtxKey struct{}

// simCtx is a context whose cancellation goes through the simulator: no
// real timers, no goroutines.
//
// It is backed by a standard cancel context (inner): its Done channel is
// inner's, and Value exposes inner to the context package, so standard
// children (context.WithCancel, even below context.WithValue wrappers)
// register with inner and are cancelled synchronously when we cancel it,
// instead of being watched by a goroutine. One deviation: such a standard
// child of a context that hit its deadline reports Err() == Canceled
// (with Cause DeadlineExceeded), since only a real timer can make a
// standard context report DeadlineExceeded.
type simCtx struct {
	parent      context.Context
	w           *World
	deadline    time.Time
	hasDeadline bool
	inner       context.Context
	innerCancel context.CancelCauseFunc
	sig         *sched.Chan[struct{}] // closed on cancel, what the World waits on
	err, cause  error
	children    map[int]func()
	nextChild   int
	timer       sched.Timer
	unlink      func() bool
}

func newSimCtx(w *World, parent context.Context, api string) *simCtx {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	claimCheck(w, parent, api) // the new context carries w ([ctx-helper-world-wins])
	c := &simCtx{parent: parent, w: w, sig: sched.NewChan[struct{}](w.s, 0)}
	c.sig.Kind = recvOnly // Done hands it out receive-only
	c.inner, c.innerCancel = context.WithCancelCause(context.Background())
	c.link()
	return c
}

// link arranges for the parent's cancellation to cancel c.
func (c *simCtx) link() {
	p := c.parent
	if p.Done() == nil {
		return
	}
	if err := p.Err(); err != nil {
		c.cancel(err, context.Cause(p))
		return
	}
	if sc, ok := p.Value(simCtxKey{}).(*simCtx); ok && sc.inner.Done() == p.Done() {
		c.unlink = sc.AfterFunc(func() { c.cancel(p.Err(), context.Cause(p)) })
		return
	}
	panic(fmt.Sprintf("dst: in a simulated World, a context can't be derived from a %T; derive contexts with dst.WithCancel, WithTimeout or WithDeadline", p))
}

// foreign fails the run if a goroutine started outside the World asks c
// anything that waits or decides ([foreign-ctx-fails]): its wake-up would
// come from the simulator's cancel at a real moment no seed controls,
// and it would run beside the simulation's goroutines. A
// database/sql or pgx cancel watcher (go func() { <-ctx.Done(); ... })
// is the usual one; dst.AfterDone is the World's way. Value isn't
// checked: reading an immutable value decides nothing.
func (c *simCtx) foreign(method string) bool {
	if !sched.Foreign() {
		return false
	}
	c.w.s.Escape("a goroutine started outside the World (a raw go statement: a library's cancel watcher?) called " + method + " on a simulated context; it would wake at a real moment, beside the simulation. Use dst.AfterDone, or start it with dst.Go")
	return true // the run has failed; the goroutine goes on ([foreign-caller-survives])
}

func (c *simCtx) Deadline() (time.Time, bool) {
	c.foreign("Deadline")
	if c.hasDeadline {
		return c.deadline, true
	}
	return c.parent.Deadline()
}

func (c *simCtx) Done() <-chan struct{} { c.foreign("Done"); return c.inner.Done() }

// Err and cancel are go:norace (race detection): c.err stands for
// context's atomic err, and its order is the explicit edge (RaceRelease
// in cancel, RaceAcquire here).
//
//go:norace
func (c *simCtx) Err() error {
	if c.foreign("Err") {
		return c.inner.Err() // synchronized, unlike err, which the run's goroutines write
	}
	sched.RaceAcquire(unsafe.Pointer(&c.err)) // race detection: the cancel happens before
	return c.err
}

func (c *simCtx) Value(key any) any {
	switch key {
	case simCtxKey{}:
		return c
	case worldKey{}:
		return c.w // its World, whatever its parent carries ([ctx-carries-world])
	}
	if v := c.inner.Value(key); v != nil {
		return v // the context package's own lookup of its cancel context
	}
	return c.parent.Value(key)
}

func (c *simCtx) String() string { return fmt.Sprintf("dst.WithCancel(%v)", c.parent) }

// AfterFunc runs f (synchronously, in whoever cancels c) once c is done.
// The standard context package uses it to propagate cancellation to
// children without starting goroutines.
func (c *simCtx) AfterFunc(f func()) (stop func() bool) {
	if c.err != nil {
		f()
		return func() bool { return false }
	}
	c.nextChild++
	id := c.nextChild
	if c.children == nil {
		c.children = map[int]func(){} // most contexts never get one
	}
	c.children[id] = f
	return func() bool {
		_, ok := c.children[id]
		delete(c.children, id)
		return ok
	}
}

//go:norace
func (c *simCtx) cancel(err, cause error) {
	if c.err != nil {
		return
	}
	if cause == nil {
		cause = err
	}
	c.err, c.cause = err, cause
	sched.RaceRelease(unsafe.Pointer(&c.err)) // race detection: for Err (context's err is an atomic: cancel happens before an Err that sees it)
	c.innerCancel(cause)                      // closes Done and cancels standard children, synchronously
	c.sig.CloseNow()
	c.timer.Stop()
	if c.unlink != nil {
		c.unlink()
	}
	for len(c.children) > 0 {
		// Cancel children in creation order, for determinism.
		min := -1
		for id := range c.children {
			if min < 0 || id < min {
				min = id
			}
		}
		f := c.children[min]
		delete(c.children, min)
		f()
	}
}

// AfterDone is context.AfterFunc for a World: once ctx is done, f runs
// in its own goroutine (a goroutine of the context's World, for a
// simulated context), and stop cancels that, reporting whether it
// stopped f from being run. If ctx is already done, f starts at once.
func AfterDone(ctx context.Context, f func()) (stop func() bool) {
	if !sched.Active() { // production: context.AfterFunc itself ([real-done-is-ctx-done])
		if _, ok := ctx.(*simCtx); !ok {
			return context.AfterFunc(ctx, f)
		}
	}
	if c := simCtxOf(ctx); c != nil {
		nilFunc(f == nil, "AfterDone")
		if sched.RaceSim() {
			return afterDoneRace(c, f)
		}
		inc := c.w.m.Inc()
		return c.AfterFunc(func() {
			// A dead incarnation's goroutine never starts ([dead-runs-nothing]).
			c.w.s.SpawnFor(inc, "AfterDone "+funcName(f), f)
		})
	}
	return afterDoneStd(ctx, f)
}

// afterDoneRace is AfterDone's simulated path under race detection. f's
// name is read on the registering task, not the canceller's (the kit never
// reads the program's closure from another task), and f is ordered as Go
// orders it ([race-afterdone-edge]): Go's context.AfterFunc registers
// under the parent's mutex, and the cancel takes that mutex and, holding
// it, starts go f() ($GOROOT/src/context/context.go: AfterFunc,
// propagateCancel, cancelCtx.cancel). So f happens after every
// registration made before the cancel and after the canceller up to the
// cancel, and after nothing the canceller or anyone else does later (a
// registration after the cancel included: Go's would take the mutex after
// f's go statement). Here the context's token (the address of its
// children map, a sync address only) stands for the mutex: a registration
// acquires and release-merges it (Lock, Unlock), and the cancel, on the
// canceller's goroutine, acquires it before it spawns f and release-merges
// it after; f gets the canceller's clock of that moment by the spawn's own
// edge (raceSpawned), acquiring nothing later.
func afterDoneRace(c *simCtx, f func()) (stop func() bool) {
	inc := c.w.m.Inc()
	name := funcName(f)
	f = devGoBody(c.w, f)
	tok := unsafe.Pointer(&c.children)
	sched.RaceAcquire(tok)
	sched.RaceReleaseMerge(tok)
	return c.AfterFunc(func() {
		sched.RaceAcquire(tok) // the cancel's Lock
		// A dead incarnation's goroutine never starts ([dead-runs-nothing]).
		c.w.s.SpawnFor(inc, "AfterDone "+name, f)
		sched.RaceReleaseMerge(tok) // and Unlock
	})
}

// afterDoneSync is AfterDone with f run synchronously, inside whatever
// ends a simulated context (worldhook.AfterDoneSync).
func afterDoneSync(ctx context.Context, f func()) (stop func() bool) {
	if c := simCtxOf(ctx); c != nil {
		return c.AfterFunc(f)
	}
	return afterDoneStd(ctx, f)
}

func init() { worldhook.AfterDoneSync = afterDoneSync }

// simCtxOf is the simulated context that decides when ctx is done: ctx
// itself, or one below context.WithValue wrappers; nil if there is none
// (a context that is never done, or a standard one).
func simCtxOf(ctx context.Context) *simCtx {
	d := ctx.Done()
	if d == nil {
		return nil
	}
	if c, ok := ctx.(*simCtx); ok {
		return c
	}
	if c, ok := ctx.Value(simCtxKey{}).(*simCtx); ok && c.inner.Done() == d {
		return c
	}
	return nil
}

func afterDoneStd(ctx context.Context, f func()) (stop func() bool) {
	if ctx.Done() == nil {
		// Never done: context.AfterFunc never runs f, so it's fine in a
		// simulation too, and its stop is std's (true, then false).
		return context.AfterFunc(ctx, f)
	}
	if sched.CurrentTask() != nil {
		panic(fmt.Sprintf("dst: a simulated World can't watch a %T; derive contexts with dst.WithCancel, WithTimeout or WithDeadline", ctx))
	}
	return context.AfterFunc(ctx, f)
}
