package dst

import (
	"reflect"
	"sync"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// Tracker is a fake's, or a user-written device's, record that it handed
// out one resource. Keep it in the resource, call Use from the resource's
// methods and Close from its Close. The zero Tracker is valid and does
// nothing: it is what Opened returns when no leak detector is on and in
// the real World, so a resource can hold one unconditionally.
//
// Use it in test code (a fake, a test-side device), never in production
// code.
type Tracker struct{ c *trackClose }

// Opened registers a resource a fake or a user-written device hands to
// the program, for the leak detectors (dsttest's Leaks, LeaksAtExit and
// UseAfterClose options): exactly what a file or a connection from the
// World's FS or Net gets, through the same registry. The resource is
// judged unreachable-while-open by a weak pointer to v, so v is the
// pointer the program ends up holding (what the fake returns), not an
// interior field. kind names it in reports ("blob reader", "db tx", "lease");
// name is what the caller asked for (the key, the id), never something
// learned by a device call. The entry carries the host, the task and the
// incarnation of the process that receives the resource, and the open site
// is the program's call site: the first frame outside the kit, the fake's
// package and test files, falling back to less strict frames (the first
// not in a test file, when program and fake share a package).
//
// The owner is never w's machine. Outside a dst.Call it is the running
// goroutine's process; where no program task runs (a device's timer
// callback) it is w's machine, the device's own, reported under its host.
// Inside a dst.Call's operation the resource belongs to the goroutine that
// made the Call, whichever host runs the operation (a service host's fake
// runs on the service's machine; the program that gets the resource is the
// caller), and it is registered when the Call hands its result to the
// caller (an inner Call's resources move up to the outer Call's): a result
// the caller never gets (FailAfter, a stop at a Step, a caller that gave up
// or died) leaks nothing in the program. A value returned together with an
// error counts as delivered: by Go convention it is usually nil, and if it
// isn't, closing it is the caller's job. A file the fake opens through its
// own World is still the fake's process's.
//
// Opened must run in the operation or in a goroutine it started with
// World.Go: a long-lived server goroutine of the fake that answers
// requests over a channel has no Call to belong to, so what it registers
// belongs to its own machine and is registered at once (a limit). So does a
// goroutine an op started once that op's Call has delivered or discarded its
// result: a server loop a fake starts lazily in its first op serves later
// calls as its own.
//
// v must not be zero-size, nor pointer-free and under 16 bytes: Go
// allocates such values together with others, so one dropped would never
// read as unreachable. With tracking on, Opened fails the run with a
// misuse error for them. Keep the Tracker in the resource (it holds a
// pointer) or use a larger type.
//
// w is any World of the run, a device's (sim.Env.World()) included; a nil
// w is Or's (inside a simulation it is reported as a nil World). In the
// real World, with no detector on, and with a nil v, it returns the zero
// Tracker without allocating; pass cheap arguments. Apart from the misuse
// error it never waits, yields, fails the run or draws from the random
// stream.
//
// Verified:
//   - [opened-leak-reported] A resource a fake hands out that the program
//     drops open fails the seed like a dropped file: with the kind and
//     name the fake gave, the program's host and incarnation, and the
//     open site; one closed, or still held, does not.
//   - [opened-site] The open site is the program's call site: the first
//     frame outside the kit, the fake's package and test files, whichever
//     package the fake is in, with or without a service host; when no
//     such frame exists it is the nearest frame outside the kit, never
//     empty.
//   - [opened-owner] The resource belongs to the process that receives
//     it: inside a dst.Call, the caller's host, incarnation and task,
//     even when the operation runs on a service host's machine; the
//     service host's crash does not drop it.
//   - [opened-delivery] A resource opened inside a dst.Call whose result
//     the caller never received (FailAfter, a caller that gave up, a
//     caller that died) is not registered; neither is one opened in an
//     inner Call of an outer Call whose result is discarded, nor on a
//     goroutine the operation started.
//   - [opened-device-world] A device that registers through its own World
//     (sim.Env.World()) is tracked like one that uses a process's.
//   - [opened-tiny] With tracking on, a zero-size value, or a pointer-free
//     one under 16 bytes, is refused with a misuse error.
//   - [opened-at-exit] A resource still open when its process exits with
//     Exit(0) is reported under LeaksAtExit, as a file is.
//   - [opened-crash-drops] A crash or kill of the receiving process drops
//     its open resources; the restarted incarnation begins clean.
//   - [opened-uac] Use after Close and a second Close record the same
//     use-after-close events as a file's, attributing a program's own
//     goroutine as one goroutine across Calls.
//   - [opened-no-run-change] Tracking changes nothing in the run: same
//     seed, same fingerprint, steps and simulated time, on or off, with a
//     fake behind dst.Call with and without a service host.
//   - [opened-parity] The same scenario through a file and through Opened
//     gives reports of the same shape.
//   - [opened-race] With race detection on as well (a -race build), a
//     resource a service host's fake hands out behind dst.Call is
//     tracked as without it: dropped, a leak at the program's line and no
//     race reported; closed, nothing; a program race in the same seed is
//     reported beside the leak.
//   - [opened-off-free] In the real World and in a simulated World with
//     no leak detector on, Opened, Use and Close allocate nothing, and a
//     dst.Call allocates no more than it does without Opened.
func Opened[T any](w *World, kind, name string, v *T) Tracker {
	if w == nil {
		w = Or(w)
	}
	if v == nil || w.s == nil {
		return Tracker{}
	}
	if sched.RaceSim() {
		// A fake's resource, behind dst.Call: its methods are the fake's
		// (device) code to race detection ([race-device-package]).
		if t := sched.CurrentTask(); t != nil {
			if _, ok := t.Call().(*stepping); ok {
				w.s.RaceNoteDevice(v)
			}
		}
	}
	reg := w.registry()
	if reg == nil {
		return Tracker{}
	}
	sched.RaceOff() // trackSync: tinyTypes' sync.Map is the kit's bookkeeping
	tiny := tinyValue(v)
	sched.RaceOn()
	if tiny {
		w.s.Misuse("dst.Opened: " + reflect.TypeFor[T]().String() + " is too small to be tracked (zero size, or under 16 bytes with no pointers): Go allocates such values together with others, so one dropped never reads as unreachable. Keep the Tracker in the resource (it holds a pointer), or use a larger type")
		return Tracker{}
	}
	t := sched.CurrentTask()
	var trk *callTrack
	var o owner
	pcs := openPCs()
	switch {
	case t != nil:
		o = ownerOfTask(t)
		if c, _ := t.Call().(*stepping); c != nil {
			trk = c.trk
			if c.inherited && trk.top().state != callOpen {
				// A goroutine an op started, outliving that op's Call (a
				// fake's server loop started lazily by its first call):
				// the Call has delivered or discarded its result, so what
				// it opens now is its own, registered at once.
				trk = nil
			}
		}
	case w.m != nil:
		// No program task runs (a device's timer callback): the resource
		// belongs to w's machine, the device's own, reported under its
		// host.
		o = owner{m: w.m, inc: w.m.Incarnation, taskID: -1}
	default:
		return Tracker{}
	}
	if trk != nil {
		o = trk.origin
		pcs = append(pcs, trk.pcs...) // the caller's stack follows (the 16 frames above may not reach it)
	}
	tc := &trackClose{th: trackHandle{reg: reg, m: o.m}, viaCall: true, skipOwn: true}
	tc.entry = newEntry(o, kind, name, v, pcs, true)
	if trk != nil {
		trk.add(tc)
	} else {
		sched.RaceOff() // trackSync
		reg.Register(tc.entry)
		sched.RaceOn()
	}
	return Tracker{tc}
}

// tinyTypes caches, per type, whether it holds no pointers.
var tinyTypes sync.Map // reflect.Type -> bool (true: no pointers)

// tinyValue reports whether *v is a value Go's allocator may place beside
// others: zero size, or pointer-free and under 16 bytes. Such a value
// never reads as dropped (weak pointers to it stay non-nil while any
// neighbour lives).
func tinyValue[T any](v *T) bool {
	sz := unsafe.Sizeof(*v)
	if sz == 0 {
		return true
	}
	if sz >= 16 {
		return false
	}
	rt := reflect.TypeFor[T]()
	if p, ok := tinyTypes.Load(rt); ok {
		return p.(bool)
	}
	p := !hasPointers(rt)
	tinyTypes.Store(rt, p)
	return p
}

func hasPointers(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
		return false
	case reflect.Array:
		return t.Len() > 0 && hasPointers(t.Elem())
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			if hasPointers(t.Field(i).Type) {
				return true
			}
		}
		return false
	}
	return true // pointers, strings, slices, maps, chans, funcs, interfaces
}

// Use records a use of the resource: a Use after Close is a use-after-
// close event (dsttest's UseAfterClose), reported like a file's. op names
// the method ("Read").
func (t Tracker) Use(op string) {
	if t.c == nil {
		return
	}
	t.c.use(op)
}

// Close records that the resource was closed, once; a second Close is a
// double-close event. Call it where the resource's own Close does its
// work. It forwards nothing: the fake's Close goes on as before.
func (t Tracker) Close() {
	if t.c == nil {
		return
	}
	t.c.close()
}

// callTrack is what a dst.Call keeps while its operation runs, only when
// a leak detector is on: who called (the owner of what the operation
// hands out and the caller's stack, captured from the goroutine that made
// the Call) and the resources the operation opened, which are registered
// when the result is delivered.
type callTrack struct {
	origin  owner
	pcs     []uintptr // the caller's stack at the Call
	pending []*trackClose
	reg     *resourcetrack.Registry
	svc     bool // the operation runs for a service host: delivery is marked by its reply
	marked  bool
	state   int        // callOpen, callDelivered or callDiscarded
	up      *callTrack // the outer Call this one's entries moved up to (nested Calls)
}

const (
	callOpen = iota
	callDelivered
	callDiscarded
)

// newCallTrack is nil unless a detector is on: with none, a Call does
// nothing more than it did. The origin is the goroutine making the Call,
// never the Call's World's machine.
func newCallTrack(w *World) *callTrack {
	reg := w.registry()
	if reg == nil {
		return nil
	}
	t := w.s.Running()
	if t == nil {
		return nil
	}
	return &callTrack{origin: ownerOfTask(t), pcs: openPCs(), reg: reg}
}

// top is the Call whose delivery decides this one's entries.
func (k *callTrack) top() *callTrack {
	for k.up != nil {
		k = k.up
	}
	return k
}

// add parks tc on the call (or registers it, if the call already
// delivered its result; drops it if the result was discarded).
func (k *callTrack) add(tc *trackClose) {
	top := k.top()
	if top != k {
		tc.reown(top)
	}
	switch top.state {
	case callOpen:
		top.pending = append(top.pending, tc)
	case callDelivered:
		tc.register(top)
	}
}

// stackPCs is the running goroutine's capture with the caller's stack
// after it, when the running goroutine is not the caller's.
func (k *callTrack) stackPCs() []uintptr {
	return append(openPCs(), k.pcs...)
}

// markDelivered is the service side saying its reply carries a result.
func (k *callTrack) markDelivered() {
	if k != nil {
		k.marked = true
	}
}

// discard is the call's result never reaching the caller (FailAfter, a
// stop, a caller that gave up or died): what the operation opened is not
// the program's.
func (k *callTrack) discard() {
	if k == nil || k.state != callOpen {
		return
	}
	k.state = callDiscarded
	k.pending = nil
}

// deliver hands what the operation opened to the caller, in the caller's
// goroutine as the Call returns its result. Inside another Call's
// operation (nested), the entries move up to that Call and are registered
// when its result is delivered; at the outermost level they are registered
// now. A result the service never marked delivered registers nothing.
func (k *callTrack) deliver() {
	if k == nil || k.state != callOpen || (k.svc && !k.marked) {
		return
	}
	pending := k.pending
	k.pending = nil
	if outer := currentCallTrack(); outer != nil && outer.top() != k {
		k.up = outer.top()
		for _, tc := range pending {
			tc.reown(k.up) // the outer Call's caller is the owner
			k.up.add(tc)
		}
		return
	}
	k.state = callDelivered
	for _, tc := range pending {
		tc.register(k)
	}
}

// register puts a delivered resource in the registry, unless it was
// closed meanwhile or the process it was delivered to has ended.
func (t *trackClose) register(k *callTrack) {
	sched.RaceOff() // trackSync
	defer sched.RaceOn()
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed || !k.origin.m.Inc().Alive() || k.origin.m.Incarnation != k.origin.inc {
		return
	}
	t.th.reg.Register(t.entry)
}

// reown makes the call's caller the owner: a resource that moved up from a
// nested Call belongs to the outer Call's caller.
func (t *trackClose) reown(k *callTrack) {
	o, e := k.origin, t.entry
	e.M, e.Host, e.Inc, e.Task = o.m, hostName(o.m), o.inc, o.taskName
	t.th.m = o.m
	e.PCs = append(e.PCs[:len(e.PCs):len(e.PCs)], k.pcs...)
}

// currentCallTrack is the running task's Call state, nil outside a Call
// or with no detector on; the Call that decides its entries.
func currentCallTrack() *callTrack {
	if t := sched.CurrentTask(); t != nil {
		if c, _ := t.Call().(*stepping); c != nil && c.trk != nil {
			return c.trk.top()
		}
	}
	return nil
}

// inheritCall gives a goroutine an op started the op's Call state (the
// resources it opens are the op's, with the same owner), nothing else:
// no stops, no steps.
func inheritCall(w *World, child *sched.Task) {
	if cur := w.s.Running(); cur != nil {
		if c, _ := cur.Call().(*stepping); c != nil && c.trk != nil && c.trk.top().state == callOpen {
			child.SetCall(&stepping{point: c.point, trk: c.trk, inherited: true})
		}
	}
}
