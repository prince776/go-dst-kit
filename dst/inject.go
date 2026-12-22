package dst

import (
	"context"
	"errors"
	"time"

	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/points"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// Decision is what a fault point decided for one call.
type Decision int

const (
	// None: proceed normally.
	None Decision = iota
	// Fail: the operation must not happen, and the caller sees an error
	// (an unavailable service, a rejected request).
	Fail
	// FailAfter: the operation happens, but the caller sees an error
	// anyway (a timeout or lost reply after the service acted).
	FailAfter
)

func (f Decision) String() string {
	switch f {
	case Fail:
		return "Fail"
	case FailAfter:
		return "FailAfter"
	}
	return "None"
}

// ErrInjected is the error Do returns for an injected fault. Fakes that
// use Inject directly can wrap it, or return their own service's errors.
var ErrInjected = errors.New("dst: injected fault")

// Inject is a fault point: put it in a fake of a service (an object store,
// a database client, a queue), so a simulation can make the service fail,
// fail after acting, or be slow. name identifies the point, as
// "service.operation": a service outage fails every point of the service
// at once, and test options select points by prefix.
//
// In the real World it always returns None and costs one comparison. In a
// simulation the runner decides, per seed and only during the fault phase
// (see fault.Points); a slow call's latency is slept here, before
// Inject returns, without watching any context. A quiet Inject doesn't
// change the schedule: adding one leaves every other decision of the seed
// as it was.
//
// Most fakes don't call Inject: they stay plain, and a wrapper adds faults
// with one Call per method. Inject is for a fake that handles faults
// itself:
//
//	func (b *FakeBucket) Put(key string, data []byte) error {
//		f := dst.Inject(b.w, "objstore.put")
//		if f == dst.Fail {
//			return errUnavailable
//		}
//		b.store(key, data)
//		if f == dst.FailAfter {
//			return errTimeout
//		}
//		return nil
//	}
func Inject(w *World, name string) Decision {
	f, lat := decide(w, name)
	if lat > 0 {
		w.Sleep(lat)
	}
	return f
}

// decide asks the runner for one call's decision and latency.
func decide(w *World, name string) (Decision, time.Duration) {
	if w.s == nil || w.s.Points == nil || !w.s.InRun() { // a goroutine of no run: the run fails ([foreign-reads-fail])
		return None, 0
	}
	k, lat := w.s.Points.Inject(name)
	return Decision(k), lat
}

// Errors are what a fault point's caller sees, as the real client would
// report it: Before when the request was refused (Fail: nothing happened),
// After when the reply was lost (FailAfter: it happened). A nil function
// returns ErrInjected. Map the two to different errors only if the real
// client can tell them apart.
type Errors struct {
	Before func() error
	After  func() error
}

func (e Errors) before() error {
	if e.Before == nil {
		return ErrInjected
	}
	return e.Before()
}

func (e Errors) after() error {
	if e.After == nil {
		return ErrInjected
	}
	return e.After()
}

// Call runs op, a call to a service you don't run, behind the fault point
// name: the building block of a fault-injecting wrapper around a fake.
//
//   - None: op runs; Call returns its result.
//   - Fail: op doesn't run; Call returns errs.Before().
//   - FailAfter: op runs (its effects stay); Call returns errs.After(),
//     discarding op's result.
//   - Stop (an op that takes Steps): op runs up to a Step that stops it;
//     Call returns errs.Before() though the steps before took effect, or
//     errs.After() if no Step stopped it. See Step.
//
// Injected latency is waited first, and is cut short if ctx is done: Call
// then returns ctx.Err(), and op still runs unless the decision was Fail
// (a slow request the service received still takes effect, though the
// caller gave up on it). So op stands for the service acting: it
// shouldn't give up because ctx is done. A ctx already done when Call
// starts means the request is never sent: op doesn't run.
//
// Services you run as hosts. When the service (name's part before the first ".":
// "azuretable" for "azuretable.put") is a host of the simulation
// (dsttest's Harness.Service), the call also crosses the network to it and
// back: a request arriving at a service host that is off (service.outage)
// or whose process is dead is refused (errs.Before(), op not run); a cut
// link or a paused service
// holds the request (op not yet run) or the reply (op ran) until it can
// cross, or ctx is done (ctx.Err()); a slow link slows each way
// ([call-crosses-to-services]). The service's side of the call -- the
// decision, the latency, op and its Steps, the reply's crossing -- then
// runs as a goroutine of the service host's process, and op is handed a
// context of its own: it carries the service host's World (so
// dst.FromContext and dst.Step in op belong to the service's machine) and
// no cancellation from the caller -- a request the service received is
// finished even if the caller gives up -- with the caller's other values
// kept. Use op's ctx, not the captured caller's: a fake should act like a
// server that received the request, on the machine that received it. The
// caller waits for the reply or its own ctx: a ctx ending while the
// service works ends the call with the context's error, the work carrying
// on on the service host (its effect lands after the caller gave up), or
// dying with the service host -- a crash, power loss or kill of the
// service host ends the in-flight work (the effect never lands; the
// caller's ctx ends the call, or, for a ctx that is never done, as Do's,
// the death itself does, with errs.Before()), while a crash of the
// caller's host doesn't (the reply is dropped, the effect still lands). For a call with no
// service host (callSim), op gets the caller's ctx.
//
// Race detection (dsttest's Options.Race) treats a fake as a device: op
// is device code, with the same rules as a device's call, wherever it
// runs (the caller's goroutine, or a service host's), and goroutines and
// timers op starts are device goroutines. A fake that keeps a caller's
// slice is the fake's own semantics, as a device that doesn't copy.
//
// In the real World Call just returns op(ctx).
//
// Verified:
//   - [race-fake-is-device] With race detection on, a fake's op run by
//     Call, with or without a service host, is device code: two calls'
//     ops racing on the fake's own state are a device pair (the filter
//     drops it, as a device's internals), the program reading the fake's
//     state unsynchronised is reported against the op, and the caller's
//     writes before the call and reads after it are ordered with the op
//     (the request and the reply); the same logic as a fake and as a
//     user-written device gets the same verdicts (internal/racecorpus).
func Call[T any](w *World, ctx context.Context, name string, errs Errors, op func(ctx context.Context) (T, error)) (T, error) {
	if w.s == nil { // the real World: small enough to inline, so op(ctx) is the call
		return op(ctx)
	}
	return callSim(ctx, w, name, errs, op)
}

func callSim[T any](ctx context.Context, w *World, name string, errs Errors, op func(ctx context.Context) (T, error)) (T, error) {
	var zero T
	if !w.s.InRun() { // a goroutine of no run: the run fails, op doesn't run ([foreign-reads-fail])
		return zero, errs.before()
	}
	if err := ctx.Err(); err != nil {
		return zero, err // never sent ([call-done-ctx-never-runs])
	}
	if w.s.Points != nil {
		if g := w.s.Points.Gate; g != nil {
			if gate := g(w.m.Host().Name, points.Service(name)); gate != nil {
				return callService(ctx, w, name, errs, op, gate)
			}
		}
	}
	trk := newCallTrack(w) // nil unless a leak detector is on
	f, lat := decide(w, name)
	if lat > 0 && !waitOrDone(ctx, w, lat) {
		if f != Fail {
			runOp(w, ctx, &stepping{point: name, trk: trk}, op)
		}
		trk.discard()
		return zero, ctx.Err()
	}
	switch f {
	case Fail:
		return zero, errs.before()
	case FailAfter:
		runOp(w, ctx, &stepping{point: name, trk: trk}, op)
		trk.discard()
		return zero, errs.after()
	}
	c := chooseStop(w, name)
	c.trk = trk
	res, err := runOp(w, ctx, c, op)
	switch {
	case c.stopped: // no service host to crash: a stop either way
		trk.discard()
		return zero, errs.before()
	case c.stop: // no Step stopped it: it all happened
		trk.discard()
		return zero, errs.after()
	}
	trk.deliver() // the result reaches the caller: what the op handed out is registered
	return res, err
}

// chooseStop is a call's stepping state: whether it stops at a Step
// (and crashes the service there).
func chooseStop(w *World, name string) *stepping {
	c := &stepping{point: name}
	if w.s.Points != nil {
		c.stop, c.crash = w.s.Points.StopCall(name)
	}
	return c
}

// callService is Call to a service host (Harness.Service): the request
// crosses the path to it and the reply comes back over the path from it,
// each held while it can't cross (a cut, a paused service) and slowed by
// a slow link; a request arriving at a service that is off or dead is
// refused. The fault
// point's own decision applies too, as Call's does.
//
// Once the request has arrived, the service's side of the call -- the
// decision, the latency, op and its Steps, the reply's crossing -- runs
// as a detached goroutine of the service host's process (detached: no
// task's child, so leftover work is the run's to report, not the
// caller's), on the service host's machine and clock, and op is handed a
// context carrying the service host's World with no cancellation from the
// caller. The caller waits for the reply or its context: a ctx ending
// while the service works ends the call with the context's error, and the
// work carries on -- its effect lands after the caller gave up, or dies
// with the service host -- as a real service finishes a request whose
// client gave up, and dies with its machine. Without a service host there
// is no process to hand the work to, so callSim waits the latency inline,
// watching the context, and runs op in the caller's goroutine with the
// caller's ctx.
func callService[T any](ctx context.Context, w *World, name string, errs Errors, op func(ctx context.Context) (T, error), gate points.Gate) (T, error) {
	var zero T
	cross := func(back bool) bool { // false: ctx was done first
		if d := gate.Delay(back); d > 0 && !waitOrDone(ctx, w, d) {
			return false
		}
		for gate.Held(back) {
			if !waitOrDone(ctx, w, serviceRetry) {
				return false
			}
		}
		return true
	}
	if !cross(false) {
		return zero, ctx.Err() // the request never arrived: nothing happened
	}
	if gate.Refused() { // it arrived at a service that is off, or dead
		w.Gosched()
		return zero, errs.before()
	}
	// What the op hands out is the caller's, registered when the reply
	// arrives (opened.go); nil with no detector on.
	trk := newCallTrack(w)
	if trk != nil {
		trk.svc = true
	}
	// The service host's main process's World: the work runs on its
	// machine, and op's context carries it.
	sw, _ := gate.ServeWorld().(*World)
	type reply struct {
		res T
		err error
	}
	ch := MakeChan[reply](w, 1) // buffered: a reply to a caller that gave up is dropped, not held
	sw.s.SpawnRoot(sw.m, "serve "+name, func() {
		f, lat := decide(sw, name)
		if lat > 0 {
			sw.Sleep(lat) // the service working: it finishes even if the caller gives up
		}
		if f == Fail {
			trk.discard()
			ch.Send(reply{err: errs.before()})
			return
		}
		c := &stepping{point: name}
		if f != FailAfter {
			c = chooseStop(sw, name)
		}
		c.trk = trk
		res, err := runOp(sw, newServiceCtx(ctx, sw), c, op)
		switch {
		case c.stopped && c.crash: // the service died there: no reply comes
			trk.discard()
			gate.Crash()
		case c.stopped:
			trk.discard()
			ch.Send(reply{err: errs.before()})
		case f == FailAfter || c.stop:
			trk.discard()
			ch.Send(reply{err: errs.after()})
		default:
			trk.markDelivered()
			// The reply crosses back: a cut holds it until the path
			// clears, the service keeping on trying (the caller may have
			// given up by then; the send never blocks).
			if d := gate.Delay(true); d > 0 {
				sw.Sleep(d)
			}
			for gate.Held(true) {
				sw.Sleep(serviceRetry)
			}
			ch.Send(reply{res: res, err: err})
		}
	})
	if ctx.Done() == nil {
		// A ctx that never ends (Do's): nothing but the reply would end the
		// wait, and a service host that dies sends none. It looks now and
		// then, and a death ends the call as a refusal does.
		inc := sw.m.Inc()
		for {
			var got reply
			replied := false
			t := w.NewTimer(serviceRetry)
			Select2(w, OnRecv(ch, func(r reply, ok bool) { got, replied = r, ok }), OnRecv(t.C, func(time.Time, bool) {}))
			t.Stop()
			if replied {
				trk.deliver()
				return got.res, got.err
			}
			if !inc.Alive() {
				trk.discard()
				return zero, errs.before() // the service host died: no reply comes
			}
		}
	}
	var got reply
	slept := false
	Select2(w, OnRecv(ch, func(r reply, ok bool) { got, slept = r, ok }), OnDone(ctx, func() {}))
	if !slept {
		trk.discard()
		return zero, ctx.Err() // the caller gave up: the service's work carries on
	}
	trk.deliver()
	return got.res, got.err
}

// serviceRetry is how often a request held on a path to a service host
// looks again.
const serviceRetry = 5 * time.Millisecond

// waitOrDone waits d, reporting false if ctx was done first.
func waitOrDone(ctx context.Context, w *World, d time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	t := w.NewTimer(d) // (a context that is never done is a nil arm: never ready)
	defer t.Stop()
	slept := false
	Select2(w, OnRecv(t.C, func(time.Time, bool) { slept = true }), OnDone(ctx, func() {}))
	return slept
}

// ErrStopped is what Step returns where a call stops partway: the
// operation must return at once (returning the error), as the service
// would have stopped there. Call then reports the stop to its caller
// (Errors.Before), not this error.
var ErrStopped = errors.New("dst: the call stopped at this step")

// Step marks a point inside a Call's operation where the service could
// stop partway: a request half-applied when the service fails (written
// to one table, not the other; debited, not credited). Put one in the
// fake's method, between its effects, and return at once if it returns
// an error. The test-side wrapper's Call runs that method as its
// operation:
//
//	// The fake (test code).
//	func (b *FakeBank) Transfer(ctx context.Context, from, to string, n int) error {
//		b.debit(from, n)
//		if err := dst.Step(dst.FromContext(ctx), "debited"); err != nil {
//			return err // stopped here: the credit never happens
//		}
//		b.credit(to, n)
//		return nil
//	}
//
//	// Its fault wrapper (test code), which the program gets in place of
//	// the real client. The operation takes the context Call hands it: its
//	// World is the service's, so the fake's Steps belong to the service.
//	func (f faultyBank) Transfer(ctx context.Context, from, to string, n int) error {
//		_, err := dst.Call(dst.FromContext(ctx), ctx, "bank.transfer", errs, func(ctx context.Context) (struct{}, error) {
//			return struct{}{}, f.inner.Transfer(ctx, from, to, n)
//		})
//		return err
//	}
//
// In a simulation, a call of a point whose calls take Steps may be
// chosen to stop (Point.Stop: drawn per seed, during the fault phase):
// each of its Steps then stops it with chance 1/2, returning ErrStopped,
// and Call returns errs.Before() though the steps before took effect;
// if none stops it, it ends as FailAfter (all of it took effect, the
// caller sees errs.After()). A stop may also crash the service host
// (Point.StopCrash, Harness.Service): its process dies there, and the
// caller sees no reply (ctx.Err(), once ctx is done).
//
// The stop is cooperative: an operation that ignores Step's error runs
// on, and its later effects happen though the call stopped
// ([steps-stop-there] holds only for an operation that returns). Step
// outside a Call's operation, and a Step of a call not chosen to stop,
// returns nil and draws nothing ([step-quiet]). In the real World it
// returns nil ([step-real]).
func Step(w *World, name string) error {
	if w.s == nil {
		return nil
	}
	return stepSim(w, name)
}

// stepping is a Call's state while its operation runs, for Step.
type stepping struct {
	point       string
	stop, crash bool // chosen to stop, and to crash the service there
	stopped     bool // a Step stopped it
	where       string
	trk         *callTrack // what the op hands out (opened.go); nil with no detector on
	inherited   bool       // a goroutine an op started: carries trk only, no stops, no steps
}

func stepSim(w *World, name string) error {
	if !w.s.InRun() { // a goroutine of no run ([foreign-reads-fail])
		return nil
	}
	t := w.s.Running()
	if t == nil || w.s.Points == nil {
		return nil
	}
	c, _ := t.Call().(*stepping)
	if c == nil || c.inherited {
		return nil // not inside a Call's operation
	}
	w.s.Points.Stepped(c.point)
	if !c.stop {
		return nil
	}
	if c.stopped {
		return ErrStopped // an operation that ran on past its stop
	}
	if !w.s.Points.StepStops(c.point) {
		return nil
	}
	c.stopped, c.where = true, name
	w.s.Logf("point %s: stopped at step %s", c.point, name)
	return ErrStopped
}

// runOp runs a Call's operation with its stepping state on the task, so
// its Steps find it: chosen to stop or not, the point learns it steps. The
// op is handed opCtx: the caller's ctx for a call with no service host, or
// the service's context (serviceCtx) for one that crossed to a host.
func runOp[T any](w *World, opCtx context.Context, c *stepping, op func(ctx context.Context) (T, error)) (T, error) {
	t := w.s.Running()
	if t == nil {
		return op(opCtx)
	}
	prev := t.SetCall(c)
	defer t.SetCall(prev)
	if sched.RaceSim() {
		// Race detection: a fake is a device (DESIGN-RACE §13). The op runs
		// as device code, inside the device marker with the task's device
		// depth counted (so goroutines and timers it starts are device
		// goroutines), on the caller's goroutine or, behind a service host,
		// the serve goroutine; the fault decision, the latency and Call's
		// bookkeeping around it stay the kit's.
		return devmark.Ret1x2(w.s, op, opCtx)
	}
	return op(opCtx)
}

// serviceCtx is the context a Call's operation is handed when the call
// crossed to a service host: the caller's ctx with no cancellation (a
// request the service received is finished even if the caller gives up),
// every other value kept, and the World rebound to the service host's, so
// dst.FromContext and dst.Step in the operation belong to the service's
// machine ([ctx-world-is-the-callers]).
type serviceCtx struct {
	context.Context
	svc *World
}

// newServiceCtx returns the caller's ctx as the service sees it: detached
// from the caller's cancellation, carrying the service host's World.
func newServiceCtx(ctx context.Context, svc *World) serviceCtx {
	return serviceCtx{context.WithoutCancel(ctx), svc}
}

func (c serviceCtx) Value(key any) any {
	if _, ok := key.(worldKey); ok {
		return c.svc
	}
	return c.Context.Value(key)
}

// Do is Call for an operation that returns only an error, with no
// context and ErrInjected for both faults. With no context to end the
// wait, a service host that dies while it works ends the call with
// ErrInjected, as a refused request does.
func Do(w *World, name string, op func() error) error {
	if w.s == nil {
		return op()
	}
	_, err := Call(w, context.Background(), name, Errors{}, func(context.Context) (struct{}, error) { return struct{}{}, op() })
	return err
}

// Buggify reports whether the named BUGGIFY point fires (after
// FoundationDB): code may then take a legal but unusual path (a tiny
// buffer, an early timeout, a reordered retry) that is hard to reach
// otherwise. It is always false in the real World. In a simulation, each
// point is active in about a quarter of seeds and then fires on about a
// quarter of calls, only during the fault phase.
func Buggify(w *World, name string) bool {
	if w.s == nil || w.s.Points == nil || !w.s.InRun() { // a goroutine of no run: the run fails ([foreign-reads-fail])
		return false
	}
	return w.s.Points.Buggify(name)
}

// Work marks a stretch of work that takes noticeable time in production,
// such as sorting a run, compressing a block or merging two files, and
// says how long that typically is: in a simulation code takes next to no
// time, so nothing would ever happen during it. In the real World it does
// nothing, and costs one comparison.
//
// In a simulation the goroutine is busy for about that long. It holds the
// locks it holds, the other goroutines run, messages arrive, timers and
// deadlines pass, and the host may crash or be paused, which stops the
// work until it resumes. During the fault phase each name has a speed of
// its own in every seed, from an eighth of typical to eight times it, and
// each call takes within half of that; before and after the fault phase,
// and with dsttest's Options.ExactTime, it takes typical.
//
// Compute typical from the size of the work. The code around the call
// still runs in an instant, so put it after the work has read its inputs
// and before it publishes the result:
//
//	run := merge(tables)
//	dst.Work(w, "merge", time.Duration(run.Bytes)*3*time.Nanosecond)
//	t.install(run) // are the tables it read still the current ones?
//
// Each call is counted as "work NAME", which Harness.Sometimes can
// require. It is no synchronization between goroutines, and with typical
// zero or negative it does nothing.
func Work(w *World, name string, typical time.Duration) {
	if w.s == nil {
		return
	}
	workSim(w, name, typical)
}

func workSim(w *World, name string, typical time.Duration) {
	if typical <= 0 {
		return
	}
	if w.s.Current() == nil {
		return // a goroutine of no run: the run fails ([foreign-caller-survives])
	}
	w.deadUse("work")
	if w.s.Points != nil {
		typical = w.s.Points.Work(name, typical)
	}
	w.s.Logf("work %s: %v", name, typical)
	w.s.Work(name, typical)
}
