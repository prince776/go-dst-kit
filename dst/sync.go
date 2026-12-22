// Once.Do is adapted from Go's sync/once.go: Copyright 2009 The Go
// Authors, under the BSD-style license in NOTICE.

package dst

import (
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// Mutex is sync.Mutex for code that runs in a World. The zero value is an
// unlocked mutex. In the real World it is a sync.Mutex; in a simulated
// World a contended Lock waits through the scheduler instead of blocking
// the baton.
//
// In a simulated World, Lock (like RWMutex's Lock and RLock) is a
// scheduling point: another goroutine may run before it acquires, as in
// real Go, so races between separate critical sections are explored.
//
// A Mutex (like every dst primitive) belongs to one World: don't share
// one between simulations running in parallel, or between a simulation
// and real code (a package-level mutex in code under test would be).
//
// Verified:
//   - [lock-is-a-scheduling-point] Another goroutine may run before Lock
//     or TryLock (of a Mutex or an RWMutex) acquires. So a lost update
//     across two locked sections is found.
//   - [try-may-find-it-held] In a simulation, TryLock or TryRLock may
//     fail when the lock is free, if a goroutine held it (for TryRLock,
//     to write) at any moment since the caller came to the call: in Go it
//     may have looked then. So a Try finds the lock held by a section that
//     does nothing else others could see, too.
//   - [sync-matches-go] A small program of Mutexes, RWMutexes, a
//     WaitGroup, a Cond, a Once and atomics has in a simulation, over
//     the seeds, only outcomes that Go's rules allow it, and every one
//     that some order of its goroutines' steps gives: a step is an
//     operation with the plain code and the releases after it
//     (internal/outcomes).
//   - [no-touch-after-release] Outside a simulation, an Unlock or RUnlock
//     (of a Mutex or RWMutex) and a WaitGroup's Done don't touch their
//     primitive once they have released it, as sync's don't: whoever goes
//     next (the next holder, the returning Wait) may reset or recycle the
//     struct that holds it at once, and -race stays quiet.
//   - [in-step-wakes] In a simulation, an Unlock (of a Mutex or RWMutex)
//     or a WaitGroup's Done made within a step but not by a goroutine (a
//     callback the scheduler runs between steps: a timer, a context's
//     deadline) releasing what a goroutine took wakes the simulated
//     waiters, as Cond's Signal does ([cond-wakes-within-step]). Such a
//     callback (an invariant reading state under a lock) takes a free
//     lock at once, with no scheduling point, and its own Unlock wakes
//     no one, so it changes no schedule; a Lock of a held lock or a Wait
//     there, which would wait, fails the run as misuse.
//   - [double-unlock-panics] In a simulation, Unlock of an unlocked Mutex
//     (or RWMutex) panics in the caller, a panic the run reports with its
//     seed, where sync's fatal error would end the whole test process.
//   - [dead-holder-reported] In a simulation, a goroutine about to wait
//     for a Mutex (or an RWMutex's write lock) that a killed goroutine
//     holds fails the run as misuse naming the holder: the lock is state
//     shared with a dead process ([globals-outlive-processes]), which
//     would otherwise hang as a deadlock. (Read locks a killed goroutine
//     holds aren't tracked.)
//   - [shared-lock-is-misuse] In a simulation, a run that deadlocks while
//     one of its goroutines waits for a Mutex (or an RWMutex's write lock)
//     that a goroutine of another simulation holds fails as misuse naming
//     the sharing, not as a deadlock: the lock is shared between
//     simulations (a package-level lock and parallel seeds). The checks
//     made as a goroutine begins to wait can miss such a holder, as a
//     lock knows the simulation that used it last, not the one holding
//     it; the run's end can't. (A lock held by real code, or read locks,
//     aren't tracked: that stays a deadlock naming the lock.)
type Mutex struct {
	obj     sched.ObjID // its number in a run recording its steps
	lock    sched.LockID
	last    sched.Mark // when a simulated goroutine last took or released it
	mu      sync.Mutex
	waiters atomic.Int32 // simulated goroutines parked on this mutex
	s       atomic.Pointer[sched.Scheduler]
	holder  atomic.Pointer[sched.Task] // a simulated holder ([dead-holder-reported]); nil for a callback
}

// loopLock is a lock a callback between steps takes ([in-step-wakes]):
// no goroutine runs beside it, so a free lock is taken at once, and a
// held one would wait forever, which is misuse.
func loopLock(s *sched.Scheduler, what string, ok bool, holder *sched.Task) {
	if ok {
		return
	}
	by := "a goroutine"
	if holder != nil {
		by = "goroutine " + holder.String()
	}
	s.Misuse("a callback run between steps (an invariant, a timer) would wait for a " + what + " that " + by +
		" holds: a callback may only read state, and nothing runs while it waits")
}

// Lock is (*sync.Mutex).Lock.
func (m *Mutex) Lock() {
	if sched.Active() { // inlined: the real World's whole cost
		sched.RaceOff() // race detection: the bookkeeping's sync hidden, the lock's own seen
		prev := m.s.Load()
		if s := simSchedSlow(&m.s, "dst.Mutex"); s != nil {
			if s.OnLoop() {
				loopLock(s, "dst.Mutex", m.mu.TryLock(), m.holder.Load())
				m.loopAcquired(s)
				m.holder.Store(nil)
				sched.RaceOn()
				return
			}
			s.YieldOn("dst.Mutex", &m.obj) // another goroutine may get here first, as in real Go
			for !m.tryLockSeen() {
				checkShared(s, "dst.Mutex", true, prev, m.s.Load())
				checkHolder(s, "dst.Mutex", m.holder.Load())
				m.waiters.Add(1)
				s.ParkOnLock(m, "lock", mutexHeldElsewhere)
				m.waiters.Add(-1)
			}
			m.holder.Store(s.Running())
			m.last.Set(s)
			s.ObserveLock(&m.lock, sched.LockPlain, false) // lock-order detection: bookkeeping, no schedule change
			sched.RaceOn()
			return
		}
		sched.RaceOn()
	}
	m.mu.Lock()
}

// tryLockSeen is m.mu.TryLock with its sync seen, from a hidden region
// (race detection).
func (m *Mutex) tryLockSeen() bool {
	sched.RaceOn()
	ok := m.mu.TryLock()
	sched.RaceOff()
	return ok
}

// checkShared is called by a goroutine of s about to wait on a primitive
// that the schedulers in seen were (also) used under. If one of them is
// another simulation that is still running, the primitive is shared
// between simulations running at once: their goroutines can't wake each
// other, so the wait might never end, and the seeds depend on each other.
// For a lock (every simulated goroutine taking it records its run), any
// other run, even one that has ended, means the holder isn't of this
// run: one that ended holding it (a package-level lock left locked).
// Either way the run fails as misuse naming the primitive, not as a
// deadlock later.
func checkShared(s *sched.Scheduler, what string, lock bool, seen ...*sched.Scheduler) {
	for _, o := range seen {
		if msg := sharedMsg(s, what, lock, o); msg != "" {
			s.Misuse(msg)
		}
	}
}

// sharedMsg is checkShared's verdict on one scheduler o: the misuse, or
// "" if o is s (or none).
func sharedMsg(s *sched.Scheduler, what string, lock bool, o *sched.Scheduler) string {
	switch {
	case o == nil || o == s:
	case o.Live():
		return what + " shared between simulations running at once (a package-level variable?): " +
			"one simulation can't wake another's goroutines, and the seeds would depend on each other. " +
			"Make it per instance (a field of the system under test), or run the seeds one at a time (Parallel: 1)"
	case lock:
		return what + " held by a goroutine of another simulation, which has ended (a package-level variable " +
			"shared between simulations?): no goroutine of this one can release it. " +
			"Make it per instance (a field of the system under test)"
	}
	return ""
}

// mutexHeldElsewhere and rwHeldElsewhere tell a run that has deadlocked
// with a goroutine waiting for the lock (key) whether a goroutine of
// another simulation holds it ([shared-lock-is-misuse]).
func mutexHeldElsewhere(key any, s *sched.Scheduler) string {
	return heldElsewhere(s, "dst.Mutex", key.(*Mutex).holder.Load())
}

func rwHeldElsewhere(key any, s *sched.Scheduler) string {
	return heldElsewhere(s, "dst.RWMutex", key.(*RWMutex).writer.Load())
}

func heldElsewhere(s *sched.Scheduler, what string, holder *sched.Task) string {
	if holder == nil {
		return "" // free, held by real code, or a callback's: not known
	}
	return sharedMsg(s, what, true, holder.Sched())
}

// checkHolder is called by a goroutine of s about to wait for a lock that
// holder (nil: unknown) holds: a killed holder never releases it, and
// only state shared with a dead process can be in that state
// ([dead-holder-reported]).
func checkHolder(s *sched.Scheduler, what string, holder *sched.Task) {
	if holder != nil && holder.Sched() == s && holder.Killed() {
		s.Misuse(what + " is held by goroutine " + holder.String() + ", which was killed with its process: a lock that outlives " +
			"the process holding it is state shared with a dead process (a package-level variable, which every simulated " +
			"process shares [globals-outlive-processes], or a device's state locked on the process's goroutine). " +
			"A real process's locks die with it: make the state per process (built in its start function)")
	}
}

// simSched returns the scheduler of the simulated goroutine calling, or
// nil in the real World (one inlined atomic load outside any simulation).
// A primitive caches the scheduler it was used under: while the caller
// is that scheduler's running task, it is used without the costly
// goroutine lookup, which happens once per primitive (and again only
// when other goroutines, of another simulation or the real World, use
// it).
//
// Callers write `if sched.Active()` around it so the real World's check
// stays inlined.
func simSchedSlow(cache *atomic.Pointer[sched.Scheduler], what string) *sched.Scheduler {
	if s := cache.Load(); s != nil && s.HeldByCaller() {
		return s
	}
	if t := sched.CurrentTask(); t != nil {
		s := t.Sched()
		if prev := cache.Swap(s); prev != nil && prev != s && prev.Live() {
			// Goroutines of another simulation, still running, use it too.
			checkShared(s, what, false, prev)
		}
		return s
	}
	if s := cache.Load(); s != nil && s.OnLoop() {
		return s // a callback of the run whose goroutines use it ([in-step-wakes])
	}
	return nil
}

// TryLock is (*sync.Mutex).TryLock. In a simulated World it is a
// scheduling point, as Lock is ([lock-is-a-scheduling-point]), and it
// records the run it was taken under, as Lock does.
func (m *Mutex) TryLock() bool {
	if sched.Active() {
		sched.RaceOff()
		if s := simSchedSlow(&m.s, "dst.Mutex"); s != nil {
			loop := s.OnLoop()
			if !loop { // a callback between steps takes no scheduling point
				came := s.Steps()
				s.YieldOn("dst.Mutex", &m.obj)
				if m.last.After(s, came) && s.OneIn(2) { // [try-may-find-it-held]
					s.Logf("a Try finds the lock held, as it was since %s came to it", s.Running())
					sched.RaceOn()
					return false
				}
			}
			if loop {
				if !m.mu.TryLock() { // hidden: the loop's acquire is loopAcquired's
					sched.RaceOn()
					return false
				}
				m.loopAcquired(s)
			} else if !m.tryLockSeen() {
				sched.RaceOn()
				return false
			}
			m.holder.Store(s.Running())
			if !loop {
				m.last.Set(s)
				s.ObserveLock(&m.lock, sched.LockPlain, true) // no edge into it: it could not have blocked
			}
			sched.RaceOn()
			return true
		}
		sched.RaceOn()
	}
	return m.mu.TryLock()
}

// Unlock is (*sync.Mutex).Unlock.
//
// Like every unlock and Done here, it reads the primitive only before
// releasing it: once released, another goroutine may take it and reset
// or recycle the struct that holds it (a pooled object), as
// sync.Mutex allows.
func (m *Mutex) Unlock() {
	var s *sched.Scheduler
	quiet := false // a callback's own lock: waking would change the schedule
	wake := false
	if sched.Active() {
		sched.RaceOff()
		if s = simSchedSlow(&m.s, "dst.Mutex"); s != nil {
			if m.mu.TryLock() { // it wasn't locked ([double-unlock-panics])
				m.mu.Unlock()
				sched.RaceOn()
				panic("sync: unlock of unlocked mutex")
			}
			quiet = m.holder.Load() == nil && s.OnLoop()
			m.holder.Store(nil)
			m.last.Set(s)
			if !quiet {
				// A callback releasing what a goroutine took is reported
				// ([in-step-wakes]); a callback's own lock never was taken
				// to the detector, and a release reported for it would
				// clear a goroutine's hold of the lock ([lockdep-callback-releases]).
				s.ObserveUnlock(&m.lock)
			}
			wake = !quiet && m.waiters.Load() > 0 // the real World reads nothing here
		}
		sched.RaceOn()
	}
	m.mu.Unlock()
	if wake {
		s.WakeOne(m) // m as a key only
	}
}

// Race detection on a primitive's loop path (DESIGN-RACE §4.2, rule L).
// A callback between steps takes a lock's loop path (Scheduler.OnLoop).
// Under race detection every callback that runs the program's code (an
// AfterStep check, a device's timer, a context's deadline) runs on a fire
// goroutine, which passes for the loop for scheduling only (§4.7), never
// on the run's loop ([race-loop-no-task-clock]). A fire goroutine's sync
// is Go's: after the hidden try-lock it acquires the lock, as Go's Lock
// does (internal/sync/mutex.go: race.Acquire(unsafe.Pointer(m)) in Lock,
// TryLock, lockSlow), and its Unlock is Go's.
//
// The run's loop itself taking a program's lock under race detection is a
// bug of the kit's (sched.RaceLoop): it would either acquire a task's
// clock or, hidden, let its Unlock's release STORE erase the previous
// holder's release (internal/sync/mutex.go: Unlock's race.Release;
// $GOROOT/src/runtime/race.go, RaceRelease: "equivalent to
// atomic_store(memory_order_release)"). It fails the run (loopRaceBug).
//
// The address is the sync.Mutex's: its first field is internal/sync's
// Mutex (after a zero-size noCopy), whose methods annotate their own
// address, so &m.mu is the address Go's runtime uses.

// loopAcquired is the acquire of a lock taken on the loop path (hidden):
// Go's on a fire goroutine; on the run's loop under race detection, a
// kit bug. Called with the caller's sync hidden.
func (m *Mutex) loopAcquired(s *sched.Scheduler) {
	loopRaceBug(s, "dst.Mutex")
	sched.RaceAcquire(unsafe.Pointer(&m.mu))
}

// loopRaceBug fails the run if the run's loop itself (not a fire
// goroutine) takes a program's lock under race detection
// ([race-loop-locks]): every callback that runs the program's code runs on
// a fire goroutine, so only a bug of the kit's gets here.
func loopRaceBug(s *sched.Scheduler, what string) {
	if sched.RaceLoop() {
		s.KitBug("under race detection the run's loop took a " + what + ": every callback that runs the program's code must run on a fire goroutine (sched.AtGo; [race-loop-no-task-clock]), or the loop carries one goroutine's history to every other")
	}
}

// RWMutex is sync.RWMutex for code that runs in a World. As in Go, once a
// writer waits for the readers to leave, new readers wait too, and an
// Unlock lets in the readers that waited before the next writer.
//
// Verified:
//   - [rw-readers-then-writer] In a simulation, as in sync.RWMutex: every
//     reader waiting when a writer unlocks gets the lock before any other
//     writer (so a stream of writers can't starve a reader); a reader that
//     comes while a writer waits for the readers to leave waits for that
//     writer; and TryLock and TryRLock fail exactly when sync's do. A
//     waiting goroutine that is killed loses its place, and holds up no
//     one.
type RWMutex struct {
	obj         sched.ObjID // its number in a run recording its steps
	lock        sched.LockID
	last        sched.Mark // when a simulated goroutine last took or released it
	lastWrite   sched.Mark // and to write
	mu          sync.RWMutex
	waiters     atomic.Int32
	wstate      atomic.Int32 // what writer is (rwPending), and rwLoop
	s           atomic.Pointer[sched.Scheduler]
	writer      atomic.Pointer[sched.Task] // a simulated writer ([dead-holder-reported]); nil for a callback
	loopReaders atomic.Int32               // read locks callbacks between steps hold ([in-step-wakes])
}

// A simulated RWMutex goes through sync.RWMutex's states ($GOROOT/src/
// sync/rwmutex.go). A writer first takes the writers' half (sync's w),
// which one writer has at a time, and then waits for the readers to
// leave: it is pending, and new readers wait. Its Unlock lets in the
// readers that waited (sched.RWAdmit), who hold the lock from then on,
// before any writer can become pending.
const (
	rwPending = 1 << iota // writer waits for the readers to leave: it doesn't hold the lock yet
	rwLoop                // a callback between steps holds the write lock
)

// pending reports whether a writer waits for the readers to leave. One
// that was killed, or whose run ended, waits no more.
func (m *RWMutex) pending(s *sched.Scheduler) bool {
	if m.wstate.Load()&rwPending == 0 {
		return false
	}
	if w := m.writer.Load(); w != nil {
		if o := w.Sched(); o == s && !w.Killed() || o != nil && o != s && o.Live() {
			return true
		}
	}
	m.writer.Store(nil)
	m.wstate.And(^rwPending)
	return false
}

// holder is the simulated goroutine that holds the write lock, nil if it
// isn't known (or only waits for the lock).
func (m *RWMutex) holder(s *sched.Scheduler) *sched.Task {
	if m.pending(s) {
		return nil
	}
	return m.writer.Load()
}

// writeLocked reports whether the lock is held for writing.
func (m *RWMutex) writeLocked() bool {
	if m.mu.TryRLock() {
		m.mu.RUnlock()
		return false
	}
	return true
}

// Lock is (*sync.RWMutex).Lock.
func (m *RWMutex) Lock() {
	if sched.Active() { // inlined: the real World's whole cost
		sched.RaceOff()
		prev := m.s.Load()
		if s := simSchedSlow(&m.s, "dst.RWMutex"); s != nil {
			if s.OnLoop() {
				loopLock(s, "dst.RWMutex", m.mu.TryLock(), m.holder(s))
				m.loopAcquired(s, true)
				if !m.pending(s) { // a waiting writer keeps its place
					m.writer.Store(nil)
				}
				m.wstate.Or(rwLoop)
				sched.RaceOn()
				return
			}
			s.YieldOn("dst.RWMutex", &m.obj)
			wait := func() {
				checkShared(s, "dst.RWMutex", true, prev, m.s.Load())
				checkHolder(s, "dst.RWMutex", m.holder(s))
				m.waiters.Add(1)
				s.ParkOnLock(m, "lock (write)", rwHeldElsewhere)
				m.waiters.Add(-1)
			}
			for m.pending(s) || m.writeLocked() { // another writer's half
				wait()
			}
			m.writer.Store(s.Running())
			m.wstate.Or(rwPending)
			for s.RWOwed(m) || !m.seen(m.mu.TryLock) { // readers inside
				wait()
			}
			m.wstate.And(^rwPending)
			m.last.Set(s)
			m.lastWrite.Set(s)
			s.ObserveLock(&m.lock, sched.LockWrite, false) // lock-order detection: bookkeeping, no schedule change
			sched.RaceOn()
			return
		}
		sched.RaceOn()
	}
	m.mu.Lock()
}

// seen runs a lock operation with its sync seen, from a hidden region
// (race detection).
func (m *RWMutex) seen(op func() bool) bool {
	sched.RaceOn()
	ok := op()
	sched.RaceOff()
	return ok
}

// The loop path's race detection for an RWMutex, as for a Mutex
// (Mutex.loopAcquired), on the addresses Go's
// sync.RWMutex annotates ($GOROOT/src/sync/rwmutex.go: Unlock releases
// (a store) readerSem; RUnlock release-merges writerSem; Lock acquires
// readerSem and writerSem; RLock acquires readerSem).

// rwLayout mirrors sync.RWMutex's fields ($GOROOT/src/sync/rwmutex.go,
// type RWMutex) for the addresses of its semaphores. Its size is pinned
// against sync's in TestRWMutexRaceLayout, and the loop-path race test
// (TestRaceLoopLocks) fails if an address is wrong.
type rwLayout struct {
	w           sync.Mutex
	writerSem   uint32
	readerSem   uint32
	readerCount atomic.Int32
	readerWait  atomic.Int32
}

func (m *RWMutex) sems() (readerSem, writerSem unsafe.Pointer) {
	l := (*rwLayout)(unsafe.Pointer(&m.mu))
	return unsafe.Pointer(&l.readerSem), unsafe.Pointer(&l.writerSem)
}

// loopAcquired is the acquire of a lock (write: Lock) or read lock taken
// on the loop path, hidden: Go's on a fire goroutine; on the run's loop
// under race detection, a kit bug.
func (m *RWMutex) loopAcquired(s *sched.Scheduler, write bool) {
	loopRaceBug(s, "dst.RWMutex")
	r, w := m.sems()
	sched.RaceAcquire(r)
	if write {
		sched.RaceAcquire(w)
	}
}

// tryOnLoop is a try-lock: seen off the loop path; on it, hidden with
// loopAcquired's acquire.
func (m *RWMutex) tryOnLoop(s *sched.Scheduler, loop bool, op func() bool, write bool) bool {
	if !loop {
		return m.seen(op)
	}
	if !op() {
		return false
	}
	m.loopAcquired(s, write)
	return true
}

// Unlock is (*sync.RWMutex).Unlock.
func (m *RWMutex) Unlock() {
	s, wake := m.beforeRelease()
	if s != nil {
		sched.RaceOff()
		if m.mu.TryLock() { // it wasn't locked ([double-unlock-panics])
			m.mu.Unlock()
			sched.RaceOn()
			panic("sync: Unlock of unlocked RWMutex")
		}
		own := s.OnLoop() && (m.writer.Load() == nil || m.wstate.Load()&rwLoop != 0)
		if own {
			wake = false // a callback's own lock
			m.last.Set(s)
			m.lastWrite.Set(s)
			m.wstate.And(^rwLoop)
		} else {
			m.writer.Store(nil)
			m.last.Set(s)
			m.lastWrite.Set(s)
			// A callback releasing what a goroutine took is reported
			// ([in-step-wakes]); a callback's own lock never was taken to
			// the detector, and a release reported for it would clear a
			// goroutine's hold of the lock ([lockdep-callback-releases]).
			s.ObserveUnlock(&m.lock)
		}
		sched.RaceOn()
	}
	m.mu.Unlock()
	if wake {
		s.RWAdmit(m)
		s.WakeAll(m) // m as a key only
	}
}

// RLock is (*sync.RWMutex).RLock.
func (m *RWMutex) RLock() {
	if sched.Active() { // inlined: the real World's whole cost
		sched.RaceOff()
		prev := m.s.Load()
		if s := simSchedSlow(&m.s, "dst.RWMutex"); s != nil {
			if s.OnLoop() {
				loopLock(s, "dst.RWMutex", m.mu.TryRLock(), m.holder(s))
				m.loopAcquired(s, false)
				m.loopReaders.Add(1)
				sched.RaceOn()
				return
			}
			s.YieldOn("dst.RWMutex", &m.obj)
			waited := false
			for !s.RWAdmitted(m) && m.pending(s) || !m.seen(m.mu.TryRLock) {
				checkShared(s, "dst.RWMutex", true, prev, m.s.Load())
				checkHolder(s, "dst.RWMutex", m.holder(s))
				waited = true
				s.RWWait(m)
				m.waiters.Add(1)
				s.ParkOnLock(m, "lock (read)", rwHeldElsewhere)
				m.waiters.Add(-1)
			}
			if waited {
				s.RWTook(m)
			}
			m.last.Set(s)
			s.ObserveLock(&m.lock, sched.LockRead, false) // a read lock counts as a lock: read-read cycles can deadlock once a writer queues
			sched.RaceOn()
			return
		}
		sched.RaceOn()
	}
	m.mu.RLock()
}

// RUnlock is (*sync.RWMutex).RUnlock.
func (m *RWMutex) RUnlock() {
	s, wake := m.beforeRelease()
	if s != nil {
		sched.RaceOff()
		if m.mu.TryLock() { // nobody held it ([double-unlock-panics])
			m.mu.Unlock()
			sched.RaceOn()
			panic("sync: RUnlock of unlocked RWMutex")
		}
		own := false
		if m.loopReaders.Load() > 0 && s.OnLoop() {
			m.loopReaders.Add(-1)
			wake = false // a callback's own read lock
			m.last.Set(s)
			own = true
		}
		if !own {
			m.last.Set(s)
			// A callback releasing what a goroutine took is reported
			// ([in-step-wakes]); a callback's own read lock never was taken to
			// the detector, and a release reported for it would clear a
			// goroutine's hold -- a check that read-locks and unlocks would
			// hide the goroutines' real cycles ([lockdep-callback-releases]).
			s.ObserveUnlock(&m.lock)
		}
		sched.RaceOn()
	}
	m.mu.RUnlock()
	if wake {
		s.WakeAll(m) // m as a key only
	}
}

// TryLock is (*sync.RWMutex).TryLock: it fails while anyone holds the
// lock or a writer waits for it. In a simulated World it is a scheduling
// point, as Lock is.
func (m *RWMutex) TryLock() bool {
	if sched.Active() {
		sched.RaceOff()
		if s := simSchedSlow(&m.s, "dst.RWMutex"); s != nil {
			loop := s.OnLoop()
			if !loop { // a callback between steps takes no scheduling point
				came := s.Steps()
				s.YieldOn("dst.RWMutex", &m.obj)
				if m.last.After(s, came) && s.OneIn(2) { // [try-may-find-it-held]
					s.Logf("a Try finds the lock held, as it was since %s came to it", s.Running())
					sched.RaceOn()
					return false
				}
			}
			if m.pending(s) || s.RWOwed(m) {
				sched.RaceOn()
				return false // a waiting writer, or a reader the last Unlock let in
			}
			if !m.tryOnLoop(s, loop, m.mu.TryLock, true) {
				sched.RaceOn()
				return false
			}
			m.writer.Store(s.Running())
			if !loop {
				m.last.Set(s)
				m.lastWrite.Set(s)
				s.ObserveLock(&m.lock, sched.LockWrite, true) // no edge into it: it could not have blocked
			}
			sched.RaceOn()
			return true
		}
		sched.RaceOn()
	}
	return m.mu.TryLock()
}

// TryRLock is (*sync.RWMutex).TryRLock: it fails while a writer holds the
// lock or waits for it. In a simulated World it is a scheduling point, as
// RLock is.
func (m *RWMutex) TryRLock() bool {
	if sched.Active() {
		sched.RaceOff()
		if s := simSchedSlow(&m.s, "dst.RWMutex"); s != nil {
			loop := s.OnLoop()
			if !loop { // a callback between steps takes no scheduling point
				came := s.Steps()
				s.YieldOn("dst.RWMutex", &m.obj)
				if m.lastWrite.After(s, came) && s.OneIn(2) { // [try-may-find-it-held]
					s.Logf("a Try finds the lock held, as it was since %s came to it", s.Running())
					sched.RaceOn()
					return false
				}
			}
			if m.pending(s) {
				sched.RaceOn()
				return false // a waiting writer, which sync's would see
			}
			if !m.tryOnLoop(s, loop, m.mu.TryRLock, false) {
				sched.RaceOn()
				return false
			}
			if loop {
				m.loopReaders.Add(1)
			} else {
				m.last.Set(s)
				s.ObserveLock(&m.lock, sched.LockRead, true) // no edge into it: it could not have blocked
			}
			sched.RaceOn()
			return true
		}
		sched.RaceOn()
	}
	return m.mu.TryRLock()
}

// RLocker is (*sync.RWMutex).RLocker: a Locker whose Lock and Unlock are
// m's RLock and RUnlock.
func (m *RWMutex) RLocker() sync.Locker { return (*rlocker)(m) }

type rlocker RWMutex

func (r *rlocker) Lock()   { (*RWMutex)(r).RLock() }
func (r *rlocker) Unlock() { (*RWMutex)(r).RUnlock() }

// beforeRelease reads what an unlock needs before it releases m (see
// Mutex.Unlock): the caller's scheduler, and whether simulated goroutines
// wait.
func (m *RWMutex) beforeRelease() (s *sched.Scheduler, wake bool) {
	if sched.Active() {
		sched.RaceOff()
		s = simSchedSlow(&m.s, "dst.RWMutex")
		wake = s != nil && m.waiters.Load() > 0
		sched.RaceOn()
	}
	return s, wake
}

// WaitGroup is sync.WaitGroup for code that runs in a World. Outside a
// simulation every method is the sync.WaitGroup's, plus one branch;
// simulated goroutines count and wait on a count of their own. A group
// belongs to one World: one a simulation used and real goroutines use
// after it ended is fine. Real and simulated goroutines sharing a group
// at once is reported: an Add or Done from a goroutine the simulation
// didn't start, while simulated goroutines wait on the group, fails the
// run as misuse (a check made only while a simulation runs).
//
// In a simulation a Wait that finds the count at zero returns at once and
// is no scheduling point. (As one, it made a Wait that comes before the
// Add it should have waited for, a common bug, a quarter rarer.)
//
// Verified:
//   - [wait-follows-done] Outside a simulation, Wait returns only after
//     every Done has returned, as sync.WaitGroup's does, so a group
//     reused straight after Wait (Pebble's batches) stays consistent.
//   - [wg-reuse-panics] In a simulation, an Add that comes after the
//     count reached zero and before a waiting Wait has returned makes
//     that Wait panic with sync.WaitGroup's own message ("sync:
//     WaitGroup is reused before previous Wait has returned"), a panic
//     the run reports with its seed, rather than wait again; an Add
//     after Wait returned is ordinary reuse.
type WaitGroup struct {
	wg      sync.WaitGroup                  // the real World's
	n       atomic.Int64                    // a simulation's count
	waiters atomic.Int32                    // simulated goroutines parked in Wait
	s       atomic.Pointer[sched.Scheduler] // theirs (set by a simulated Wait)
}

// Add is (*sync.WaitGroup).Add.
func (g *WaitGroup) Add(delta int) {
	if sched.Active() {
		sched.RaceOff() // race detection: the bookkeeping's sync hidden
		if s := g.simSched(); s != nil {
			if delta < 0 {
				sched.RaceReleaseMerge(unsafe.Pointer(g)) // Done happens before Wait returns
			}
			n := g.n.Add(int64(delta))
			if n < 0 {
				sched.RaceOn()
				panic("sync: negative WaitGroup counter")
			}
			if n == 0 && g.waiters.Load() > 0 {
				s.WakeAll(g) // g as a key only
			}
			sched.RaceOn()
			if sched.RaceSim() && delta > 0 && n == int64(delta) {
				// Race detection: the first Add from 0 reads the sema word,
				// as sync's does ([race-wg-add-wait]).
				raceReadWord(g.semaWord())
			}
			return
		}
		if g.waiters.Load() > 0 {
			if s := g.s.Load(); s != nil {
				// Simulated goroutines wait on g, and this goroutine isn't
				// one of theirs: their wake-up would be lost. Current
				// reports the misuse; to a goroutine of no run it returns,
				// and the Done is dropped ([foreign-caller-survives]).
				if s.Current() == nil {
					sched.RaceOn()
					return
				}
			}
		}
		sched.RaceOn()
	}
	g.wg.Add(delta)
}

// simSched is the scheduler of a simulated caller of g: a goroutine's,
// recorded in g.s, or the loop's of the run whose goroutines last used g,
// for a callback between steps ([in-step-wakes]); nil otherwise.
func (g *WaitGroup) simSched() *sched.Scheduler {
	if t := sched.CurrentTask(); t != nil {
		s := t.Sched()
		if g.s.Load() != s {
			g.s.Store(s)
		}
		return s
	}
	if s := g.s.Load(); s != nil && s.OnLoop() {
		return s
	}
	return nil
}

// Done is (*sync.WaitGroup).Done.
func (g *WaitGroup) Done() { g.Add(-1) }

// Go is (*sync.WaitGroup).Go: it runs fn in a new goroutine of w and
// counts it. It takes the World, which sync's doesn't, because the
// goroutine must be the World's (w.Go) for a simulation to run it.
func (g *WaitGroup) Go(w *World, fn func()) {
	if w.s == nil {
		g.wg.Go(fn)
		return
	}
	nilFunc(fn == nil, "WaitGroup.Go")
	g.Add(1)
	w.GoNamed(funcName(fn), func() {
		defer g.Done()
		fn()
	})
}

// Wait is (*sync.WaitGroup).Wait.
func (g *WaitGroup) Wait() {
	if sched.Active() {
		sched.RaceOff()
		if s := g.s.Load(); s != nil && s.OnLoop() {
			if g.n.Load() == 0 {
				sched.RaceAcquire(unsafe.Pointer(g)) // none on the run's loop (rule L); Go's on a fire goroutine
				sched.RaceOn()
				return // nothing to wait for
			}
			s.Current() // a callback can't wait: misuse ([in-step-wakes])
		}
		if t := sched.CurrentTask(); t != nil {
			s := t.Sched()
			prev := g.s.Swap(s)
			for g.n.Load() != 0 {
				checkShared(s, "dst.WaitGroup", false, prev, g.s.Load())
				if sched.RaceSim() && g.waiters.Load() == 0 {
					// Race detection: the first waiter to block writes the
					// sema word, as sync's Wait does ([race-wg-add-wait]).
					sched.RaceOn()
					raceWriteWord(g.semaWord())
					sched.RaceOff()
				}
				g.park(s)
				if g.n.Load() != 0 {
					// Woken at zero, and an Add came before this Wait
					// returned: sync.WaitGroup's panic ([wg-reuse-panics]).
					sched.RaceOn()
					panic("sync: WaitGroup is reused before previous Wait has returned")
				}
			}
			sched.RaceAcquire(unsafe.Pointer(g))
			sched.RaceOn()
			return
		}
		sched.RaceOn()
	}
	g.wg.Wait()
}

// semaWord is the word race detection records sync.WaitGroup's sema
// accesses on: g.wg's, which a simulation never touches otherwise.
func (g *WaitGroup) semaWord() unsafe.Pointer { return unsafe.Pointer(&g.wg) }

// park waits for a wake-up, counted as a waiter until it returns. A
// killed goroutine stays parked for good and counted (it runs no defers).
func (g *WaitGroup) park(s *sched.Scheduler) {
	g.waiters.Add(1)
	defer g.waiters.Add(-1)
	s.ParkOn(g, "WaitGroup.Wait")
}

// Once is sync.Once for code that runs in a World: a second caller waits
// (through the World) while the first runs f.
type Once struct {
	m    Mutex
	done atomic.Bool
}

// Do is (*sync.Once).Do: sync.Once's algorithm, its fast path inlined
// as sync.Once's is.
func (o *Once) Do(f func()) {
	// The nil check is in doSlow, where f would run (as sync.Once's panic
	// is): here it would push Do over the inlining budget, and a done Once
	// costs a call.
	if !o.done.Load() {
		o.doSlow(f)
	}
}

func (o *Once) doSlow(f func()) {
	if t := sched.CurrentTask(); t != nil {
		t.Sched().NameObj(&o.m, "dst.Once") // the waits on it show as the Once's (steps recorded)
	}
	o.m.Lock()
	defer o.m.Unlock()
	if !o.done.Load() {
		defer o.done.Store(true)
		nilFunc(f == nil, "Once.Do")
		f()
	}
}
