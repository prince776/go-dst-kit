// Package resourcetrack is the bookkeeping behind the leak detectors
// (dsttest's Leaks and LeaksAtExit options): one Registry per run, fed
// by the wrappers around a simulated World's FS and Net (dst's tracking
// layer), holding one Entry per handle the World's code opened.
//
// An entry never refers to the handle itself: the wrapper the user holds
// is reachable only from the user's own variables, so its liveness is
// recorded as a closure over a weak pointer (Entry.Alive), and the entry
// carries what a report needs -- kind, name, the host and task that
// opened it, the incarnation, and the open site's PCs (captured at open,
// symbolized only when a report is rendered, as lockdep does). The
// registry holds no strong reference to any handle, so a collected
// wrapper's entry reads as unreachable.
//
// Entries come and go with the run's lives: a handle's Close removes it
// (Closed); a process incarnation's clean end (World.Exit, a termination
// that ran out) snapshots its still-open entries for the exit report
// (SnapshotExited); its unclean end (crash, kill, power loss) drops them
// (Discard) -- killed goroutines run no defers, so their closes never
// come. The first end-handling of an incarnation wins: a later one for
// the same incarnation is a no-op (a terminate's snapshot before its
// kill, whose crash hook would otherwise discard what the snapshot kept).
//
// Iteration order is not contractual; reports sort entries by ID
// (registration order).
//
// Verified:
//   - [leak-registered] Every handle a simulated World's filesystem or
//     network makes (a file, an advisory file lock, a connection, a
//     listener, a packet connection) is registered with its kind, the
//     name the user asked for, the host and task that opened it, the
//     machine's incarnation at open, and the open site's PCs --
//     built-in devices and user-written ones alike, through the one
//     wrapping at the World layer.
//   - [leak-unreachable-while-open] An entry's liveness is the handle
//     wrapper the user holds and nothing else: closing the handle
//     removes the entry from the open set, and dropping the last
//     reference to the wrapper (once the garbage collector has run)
//     makes the entry read as unreachable; a handle the user still holds
//     never reads as unreachable, however the device or the scheduler
//     treats it.
//   - [leak-judged-at-end] With JudgeEnds on, each incarnation's end
//     (clean or not), before its entries are snapshotted or dropped,
//     judges them after two garbage collections: those still open whose
//     handle is already unreachable are recorded as leaked (once, and
//     not again in the exit report); a handle still reachable at the end
//     (a killed goroutine's frame holds it) is not judged, so a handle
//     a crash dropped is not a leak. The recorded set is capped like the
//     others.
//   - [uac-recorded] With UAC on, a call that starts on a closed handle
//     is recorded with the kind, the operation, the handle's kind, and
//     the closing and using sites; a double Close likewise; same-
//     goroutine ones (the closing task is the using task) under their
//     own kinds. Equal events (same kind, operation, handle kind and
//     both sites) are one group with a count; the groups kept are
//     capped, the counts are not. Recording never fails a run.
//   - [leak-cap] The registry caps what it keeps (maxOpenHandles): the
//     open set, so that past the cap a handle is still made and works
//     like any other but goes unregistered, and the exited set, so that
//     a clean end still counts every entry it snapshots (Stats.Exited
//     is the true total) but keeps at most the cap's worth for the
//     report. Either way the run records that the cap was hit
//     (Stats.Capped) rather than growing without bound.
//   - [leak-crash-drops] A process incarnation's unclean end (crash,
//     kill, power loss) drops its own incarnation's open entries;
//     other machines' and other incarnations' entries are untouched
//     (a straggler of an ended incarnation stays, as for
//     [leak-at-exit]), and a restarted incarnation begins with a
//     clean set.
//   - [leak-at-exit] A process incarnation's clean end (World.Exit with
//     its code, a termination that exited) snapshots its own
//     incarnation's still-open entries -- kept for the end-of-run
//     report, marked with the exit code -- instead of dropping them. An
//     end-handling gives a verdict only to its own incarnation's
//     entries: one that appeared after the end was handled (a
//     straggler) stays open, never swept or dropped by a later
//     incarnation's end. The first end-handling of an incarnation
//     wins, and a second one for the same incarnation changes nothing.
//   - [leak-report-plain] A leak report's first line is one plain
//     sentence with its count's own grammar ("1 handle dropped while
//     open (nothing can close it)", "2 handles ... (nothing can close
//     them)", "N handles still open at a clean exit"), then the first
//     finding's kind and open function.
//   - [leak-user-device] Tracking sits at the World boundary every
//     device goes through: a user-written device's handles, made through
//     the World's FS and Net like the built-ins', register the same way,
//     with no hook or annotation inside the device that a user's device
//     would have to copy.
package resourcetrack

import (
	"runtime"
	"slices"
	"sync"
)

// The kinds of handle an entry tracks (the World's FS and Net make
// these; a device's own handles are not the World's).
const (
	KindFile       = "file"
	KindLock       = "lock"
	KindConn       = "conn"
	KindListener   = "listener"
	KindPacketConn = "packetconn"
)

// maxOpenHandles is a run's cap on what it keeps: the handles held open
// at once and the exited entries kept for the report ([leak-cap]). An
// entry costs its map slot, its strings and a few PCs (a few hundred
// bytes), so 8192 bound the registry near a few MB while leaving room
// for any ordinary run's working set. A var, so tests can run past a
// small cap (SetMaxOpenForTest).
var maxOpenHandles = 8192

// SetMaxOpenForTest sets the handle cap, returning the old one (lockdep's
// SetEdgeCapForTest's shape), so a test can watch the cap's behaviour at
// a small number. Call it before the run, not during.
func SetMaxOpenForTest(n int) int {
	old := maxOpenHandles
	maxOpenHandles = n
	return old
}

// Entry is one opened handle. The registry never refers to the handle
// itself: Alive is a closure over the wrapper's weak pointer (the
// wrapper is reachable only from the user's code), and the rest is what
// a report names. Reports treat an entry as read-only.
type Entry struct {
	ID   int    // unique within the registry, in registration order
	Kind string // one of the Kind* constants
	Name string // what the user asked for: a file's name, an address, a lock's name
	Host string // the opening process's host's name
	Task string // the task that opened it ("" outside a task)
	Inc  int    // the machine's incarnation at open
	M    any    // the *sched.Machine of the opening process (as any: the registry imports no scheduler)
	// PCs are the open site's program counters, captured at open and
	// symbolized only when a report is rendered.
	PCs []uintptr
	// Alive reports whether the handle the user holds is still
	// reachable: false once the wrapper has been collected ([leak-
	// unreachable-while-open]).
	Alive func() bool
	// Code is the process's exit code, set on the entries a clean end
	// snapshots ([leak-at-exit]); zero otherwise.
	Code int
	// SkipOwn: PCs start inside a fake or a user-written device that
	// registered the resource (dst.Opened), whose frames the open site
	// skips (SiteOwn); false for the World's own FS and Net handles.
	SkipOwn bool
	// Leaked is set on an entry judged unreachable while open at its
	// incarnation's end ([leak-judged-at-end]): reported as a leak
	// already, so the exit report doesn't list it again.
	Leaked bool
}

// Stats are a run's tracking numbers, for the end-of-seed summary.
type Stats struct {
	Open   int  // handles open now (not closed, not snapshotted)
	Closed int  // handles closed over the run
	Exited int  // handles snapshotted at clean ends -- the true total; ExitedEntries keeps at most the cap's worth
	Capped bool // the cap was hit: some handles went unregistered, or some exited entries were not kept
	Cap    int  // the cap in force (the open set's and the exited set's)
}

// Registry is one run's open-handle bookkeeping, safe for concurrent
// use. dst's wrappers feed it; the detectors read it after the run.
type Registry struct {
	mu          sync.Mutex
	open        map[int]*Entry // live handles, by ID
	exited      []*Entry       // clean ends' snapshotted entries kept for the report, at most maxOpenHandles, in ID order
	exitedTotal int            // every entry the clean ends snapshotted, kept or not (Stats.Exited)
	handled     map[any]int    // machine -> the incarnation whose end was handled, present once handled ([leak-at-exit])
	// UAC turns use-after-close recording on (set before the run; the
	// wrappers read it without a lock). RecordUAC and UAC are uac.go's.
	UAC        bool
	uacCounts  map[string]int
	uacGroups  map[uacKey]*uacGroup
	uacDropped int
	judge      bool     // judge each incarnation's end for leaks (JudgeEnds)
	leaked     []*Entry // entries judged unreachable while open at an incarnation's end, at most maxOpenHandles
	capped     bool     // Register refused at least one handle, or a snapshot left entries unkept
	closed     int
	nextID     int // IDs start at 1: a refused entry keeps 0, and never appears here
}

// New makes a run's registry.
func New() *Registry {
	return &Registry{open: map[int]*Entry{}, handled: map[any]int{}, nextID: 1}
}

// JudgeEnds turns on the leak judgement at every incarnation end: before
// SnapshotExited or Discard moves an incarnation's entries, the entries
// that are still open and already unreachable are recorded as leaked
// ([leak-judged-at-end]). Call it before the run.
func (r *Registry) JudgeEnds() {
	r.mu.Lock()
	r.judge = true
	r.mu.Unlock()
}

// judgeEnd records m's incarnation inc's open entries whose handle is
// already unreachable, after two garbage collections (a sync.Pool's
// victim cache survives one). Called with r.mu held, for an end not yet
// handled; no collection when the incarnation has nothing open. A handle
// still reachable (a killed goroutine's frame) is not judged: a crash
// dropped it.
func (r *Registry) judgeEnd(m any, inc int) {
	if !r.judge {
		return
	}
	var mine []*Entry
	for _, e := range r.open {
		if e.M == m && e.Inc == inc {
			mine = append(mine, e)
		}
	}
	if len(mine) == 0 {
		return
	}
	runtime.GC()
	runtime.GC()
	slices.SortFunc(mine, func(a, b *Entry) int { return a.ID - b.ID })
	for _, e := range mine {
		if e.Alive() {
			continue
		}
		e.Leaked = true
		if len(r.leaked) < maxOpenHandles {
			r.leaked = append(r.leaked, e)
		} else {
			r.capped = true
		}
	}
}

// LeakedEntries are the entries judged unreachable while open at an
// incarnation's end, in ID order.
func (r *Registry) LeakedEntries() []*Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := slices.Clone(r.leaked)
	slices.SortFunc(out, func(a, b *Entry) int { return a.ID - b.ID })
	return out
}

// Register adds e to the open set, reporting whether it took it: at the
// cap it refuses (Stats.Capped says so), leaving e.ID at 0 and the
// handle working but untracked ([leak-cap]).
func (r *Registry) Register(e *Entry) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.open) >= maxOpenHandles {
		r.capped = true
		return false
	}
	e.ID = r.nextID
	r.nextID++
	r.open[e.ID] = e
	return true
}

// Closed removes e from the open set and counts it: the handle's Close
// ran. An entry that was never registered (the cap refused it) or is
// already removed changes nothing.
func (r *Registry) Closed(e *Entry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.open[e.ID]; ok {
		delete(r.open, e.ID)
		r.closed++
	}
}

// SnapshotExited marks m's incarnation inc as cleanly ended with code,
// moving that incarnation's own still-open entries to the exited set
// with their Code set ([leak-at-exit]). Entries of other machines and
// other incarnations are untouched: an end gives a verdict only to its
// own incarnation's entries, so one that appeared after its
// incarnation's end was handled (a straggler) stays open, never swept
// by a later incarnation's end. An incarnation whose end was already
// handled (crash hook after a terminate's snapshot, a second Exit)
// changes nothing.
//
// The exited set is capped like the open set ([leak-cap]): every
// snapshotted entry counts in Stats.Exited, but at most maxOpenHandles
// are kept for the report -- the lowest IDs, so which entries survive
// never depends on map order -- and the run records that the cap was
// hit.
func (r *Registry) SnapshotExited(m any, inc, code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// The map's zero is not "handled": a machine's first incarnation is
	// incarnation 0, and its end must be handled like any other's.
	if last, ok := r.handled[m]; ok && last >= inc {
		return
	}
	r.handled[m] = inc
	r.judgeEnd(m, inc)
	var take []*Entry
	for id, e := range r.open {
		if e.M == m && e.Inc == inc {
			take = append(take, e)
			delete(r.open, id)
		}
	}
	slices.SortFunc(take, func(a, b *Entry) int { return a.ID - b.ID })
	r.exitedTotal += len(take)
	for _, e := range take {
		if len(r.exited) < maxOpenHandles {
			e.Code = code
			r.exited = append(r.exited, e)
		} else {
			r.capped = true
		}
	}
}

// Discard marks m's incarnation inc as ended uncleanly, dropping that
// incarnation's own still-open entries ([leak-crash-drops]): killed
// goroutines run no defers, so their closes never come, and the handles
// died with the process. A straggler (an entry that appeared after its
// incarnation's end was handled) stays: an end drops only its own
// incarnation's entries. An incarnation whose end was already handled
// changes nothing.
func (r *Registry) Discard(m any, inc int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if last, ok := r.handled[m]; ok && last >= inc { // as SnapshotExited: 0 is a real incarnation
		return
	}
	r.handled[m] = inc
	r.judgeEnd(m, inc)
	for id, e := range r.open {
		if e.M == m && e.Inc == inc {
			delete(r.open, id)
		}
	}
}

// Stats are the registry's numbers now.
func (r *Registry) Stats() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return Stats{Open: len(r.open), Closed: r.closed, Exited: r.exitedTotal, Capped: r.capped, Cap: maxOpenHandles}
}

// OpenEntries are the handles open now, sorted by ID.
func (r *Registry) OpenEntries() []*Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*Entry, 0, len(r.open))
	for _, e := range r.open {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b *Entry) int { return a.ID - b.ID })
	return out
}

// ExitedEntries are the handles cleanly-ended incarnations left open,
// sorted by ID (their Code is the exit code of the incarnation that
// ended). At most maxOpenHandles are kept ([leak-cap]): Stats.Exited
// counts every snapshotted entry, kept or not.
func (r *Registry) ExitedEntries() []*Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := slices.Clone(r.exited)
	slices.SortFunc(out, func(a, b *Entry) int { return a.ID - b.ID })
	return out
}
