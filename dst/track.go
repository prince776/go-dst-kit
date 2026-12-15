package dst

import (
	"runtime"
	"strconv"
	"sync"
	"weak"

	"github.com/prince776/go-dst-kit/internal/links"
	"github.com/prince776/go-dst-kit/internal/resourcetrack"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// This file, trackfs.go, tracknet.go and the generated trackvar.go are
// the tracking layer: the wrappers around a simulated World's FS and Net
// that feed internal/resourcetrack (the registry's laws,
// [leak-registered] on). The wrappers forward everything they don't
// intercept verbatim, hold no state the scheduler notices, and never
// wait or yield: tracking doesn't schedule ([leak-no-schedule-change],
// dsttest's). They are made only for a simulated World with a registry
// (newWorld); the real World's FS and Net stay the os and net packages'
// exactly ([real-is-std]).
//
// The same layer is race detection's World-layer boundary (DESIGN-RACE
// §4.4, trackrace.go): with race detection on, a simulated World's FS
// and Net are wrapped whether or not tracking is on, and every method
// takes the race path -- the device call inside devmark.Call, the
// caller's buffer accesses and ioSync recorded as syscalls record them.
// One wrapper, two features: each method does the registry's accounting
// when tracking is on and the race path when race detection is on; with
// both off no wrapper is made at all (main's path).
//
// trackvar.go holds the handle wrappers' variants -- one type per
// membership combination over each kind's optional-interface list --
// generated from the tables in internal/genvariants. After editing a
// table, regenerate:

//go:generate go run ./internal/genvariants/cmd

// trackHandle is what the wrappers hold in common: the run's registry
// (nil with tracking off: the layer is there for race detection alone),
// the machine of the process whose World they wrap, and, with race
// detection on, the run's scheduler (trackrace.go).
type trackHandle struct {
	reg *resourcetrack.Registry
	m   *sched.Machine
	s   *sched.Scheduler // set only with race detection on (newWorld)
	lg  *links.Log       // the run's I/O link log; nil unless the run keeps links (links.go)
}

// race is the run's scheduler when the wrapper takes race detection's
// path (trackrace.go), nil when it forwards as tracking alone does.
// Without -race it is a constant nil, and the race path compiles away.
func (th *trackHandle) race() *sched.Scheduler {
	if !sched.RaceSim() {
		return nil
	}
	return th.s
}

// noteDevice records a handle a device handed out (the wrapper's inner)
// as one of the run's device values, with race detection on: its type's
// methods, reached through dst.As past the wrapper with no marker, are
// device code ([race-device-package]). Nothing otherwise.
func (th *trackHandle) noteDevice(v any) {
	if s := th.race(); s != nil {
		s.RaceNoteDevice(v)
	}
}

// owner is who a handle belongs to: the process incarnation and the task
// that holds it.
type owner struct {
	m        *sched.Machine
	inc      int
	taskID   int
	taskName string
}

// ownerOfTask is the task t, on its machine.
func ownerOfTask(t *sched.Task) owner {
	return owner{m: t.Machine, inc: t.Machine.Incarnation, taskID: t.ID, taskName: t.Name}
}

// hostName is what a report calls m's host: the process's own name, or,
// for a device's internal machine, its host's.
func hostName(m *sched.Machine) string {
	if m.Internal && m.Host() != nil {
		return m.Host().Name
	}
	return m.Name
}

// ownerHere is the running task on machine m.
func ownerHere(m *sched.Machine) owner {
	return owner{m: m, inc: m.Incarnation, taskID: currentTaskID(), taskName: currentTaskName()}
}

// newEntry builds the entry for a handle the user holds in holder: its
// liveness is holder's, weakly -- when holder is unreachable the handle
// is gone from the user's view, whatever the device or the scheduler
// still pins ([leak-unreachable-while-open]). It does not register it:
// the one registration path is the registry's Register, called by
// newTracked (the FS and Net wrappers) and by Opened (a fake's or a
// device's own resources) alike. skipOwn marks pcs as starting inside a
// fake, whose frames the open site skips (Opened).
func newEntry[H any](o owner, kind, name string, holder *H, pcs []uintptr, skipOwn bool) *resourcetrack.Entry {
	e := &resourcetrack.Entry{
		Kind:    kind,
		Name:    name,
		Host:    hostName(o.m),
		Task:    o.taskName,
		Inc:     o.inc,
		M:       o.m,
		PCs:     pcs,
		SkipOwn: skipOwn,
	}
	wp := weak.Make(holder)
	e.Alive = func() bool { return wp.Value() != nil }
	return e
}

// newTracked registers a handle the user holds in holder. It returns the
// entry whether or not the registry took it: at the cap the handle works
// like any other but stays unregistered ([leak-cap]). With tracking off
// (the layer there for race detection alone) there is no entry: nil.
func newTracked[H any](th trackHandle, kind, name string, holder *H) *resourcetrack.Entry {
	if th.reg == nil {
		return nil
	}
	e := newEntry(ownerHere(th.m), kind, name, holder, openPCs(), false)
	sched.RaceOff() // race detection: the bookkeeping's sync hidden (trackSync)
	th.reg.Register(e)
	sched.RaceOn()
	return e
}

// trackSync: the registry's and trackClose's mutexes are the kit's
// bookkeeping, taken by whichever task opens, uses or closes a handle.
// With race detection on, their sync is hidden (sched.RaceOff, as
// lockdep's bookkeeping in sync.go): seen, a Close in one task and an
// open in another would be ordered by the registry's lock, an edge real
// I/O doesn't have, hiding the program's races between the two (the
// device contract's rule 4, which the kit's own layer keeps too). Their
// memory is the kit's: what race detection reports on it is the
// filter's to drop.

// acceptName is the name of an accepted conn's entry: the listener's
// recorded address and the accept's ordinal, 1-based. The name comes
// from the user's arguments only ([leak-registered], "the name the user
// asked for"): the peer's address would be a device call the user never
// made (the conn's RemoteAddr), and it is not even a name the user
// asked for.
func acceptName(addr string, ordinal int) string {
	return addr + "#" + strconv.Itoa(ordinal)
}

// currentTaskName is the running task's name ("" outside a task).
func currentTaskName() string {
	if t := sched.CurrentTask(); t != nil {
		return t.Name
	}
	return ""
}

// openPCs is the open site's PCs, captured now and symbolized only when
// a report is rendered (lockdep's capture-cheap, symbolize-late rule).
func openPCs() []uintptr {
	pcs := make([]uintptr, 16)
	n := runtime.Callers(2, pcs)
	return pcs[:n]
}

// trackClose is the Close interception the handles share: unregister
// once, then let the Close forwarded by the embedding wrapper run
// verbatim (a second Close reports what the wrapped handle reports). With
// the registry's UAC on it also remembers who closed the handle first,
// for use-after-close reporting.
type trackClose struct {
	th     trackHandle
	entry  *resourcetrack.Entry
	mu     sync.Mutex
	closed bool
	closer *closeInfo // who closed first, with UAC on
	// viaCall and skipOwn are set by Opened: the handle is a fake's, so
	// "the task" and "the site" of a close or use are the program's (the
	// Call's caller, when the fake runs for a service host), and the
	// fake's own frames are skipped in the site.
	viaCall, skipOwn bool
	// The link layer's state for the handle (links.go): nil, and a nil
	// check per hooked call, unless the run keeps its links.
	cl *connLink
	pl *pcLink
	fl *fileLink
	ll *listenLink
}

// who is the task and the capture a close or use is attributed to.
func (t *trackClose) who() (id int, name string, pcs []uintptr) {
	if t.viaCall {
		if tk := currentCallTrack(); tk != nil {
			return tk.origin.taskID, tk.origin.taskName, tk.stackPCs()
		}
	}
	return currentTaskID(), currentTaskName(), openPCs()
}

// closeInfo is the first Close's task and site, kept for use-after-close.
type closeInfo struct {
	task int // the closing task's ID, -1 outside a task
	name string
	pcs  []uintptr
}

func currentTaskID() int {
	if t := sched.CurrentTask(); t != nil {
		return t.ID
	}
	return -1
}

// close unregisters the entry, once. The mutex is never held across a
// forwarded call (a Close that reaches the device must not carry kit
// state into it). With UAC on, a second Close is recorded as a double
// close and the first one's task and site are kept.
func (t *trackClose) close() {
	if t.th.reg == nil {
		return // tracking off: the layer is race detection's alone
	}
	sched.RaceOff() // trackSync
	defer sched.RaceOn()
	uac := t.th.reg.UAC
	var first *closeInfo
	t.mu.Lock()
	if !t.closed {
		t.closed = true
		if uac {
			id, name, pcs := t.who()
			t.closer = &closeInfo{task: id, name: name, pcs: pcs}
		}
		t.th.reg.Closed(t.entry)
	} else if uac {
		first = t.closer
	}
	t.mu.Unlock()
	if first != nil {
		t.recordUAC(first, "Close", resourcetrack.UACDoubleOther, resourcetrack.UACDoubleSame)
	}
}

// use is the hook every forwarding method calls first: a call that
// starts on a handle already closed is recorded (use-after-close,
// reporting only). It reads one bool when UAC is off; it never waits,
// yields or calls the device, and a call already blocked inside the
// handle when Close ran never passes through it again (the shutdown
// idiom stays quiet). With tracking off it reads one pointer.
func (t *trackClose) use(op string) {
	if r := t.th.reg; r == nil || !r.UAC {
		return
	}
	t.useSlow(op)
}

func (t *trackClose) useSlow(op string) {
	sched.RaceOff() // trackSync
	defer sched.RaceOn()
	t.mu.Lock()
	first := t.closer
	t.mu.Unlock()
	if first != nil {
		t.recordUAC(first, op, resourcetrack.UACOther, resourcetrack.UACSame)
	}
}

// recordUAC records a use (or second Close) of a closed handle, as
// "same" when the closing task is the current one.
func (t *trackClose) recordUAC(first *closeInfo, op, other, same string) {
	id, name, pcs := t.who()
	kind := other
	if first.task == id {
		kind = same
	}
	e := t.entry
	t.th.reg.RecordUAC(resourcetrack.UACEvent{Kind: kind, Op: op, HandleKind: e.Kind, Name: e.Name, Host: e.Host, Inc: e.Inc,
		ClosePCs: first.pcs, UsePCs: pcs, CloseTask: first.name, UseTask: name, SkipOwn: t.skipOwn})
}
