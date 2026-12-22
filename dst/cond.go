package dst

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/prince776/go-dst-kit/internal/sched"
)

// Cond is sync.Cond for code that runs in a World: a rendezvous point for
// goroutines waiting for an event. Set L (usually a *Mutex or *RWMutex)
// before use, or make it with NewCond. As with sync.Cond, a Cond must not
// be copied after first use, Signal and Broadcast may be called with or
// without L held, and a Signal or Broadcast with no waiters is lost.
//
// In the real World it is a sync.Cond, held in the Cond itself (no
// allocation of its own). In a simulated World waiters park on the
// scheduler.
type Cond struct {
	L sync.Locker

	real    sync.Cond                       // the real World's; its L is set once, from L
	ready   atomic.Uint32                   // real.L is set
	init    sync.Mutex                      // guards setting it (a Cond made as a literal)
	waiters atomic.Int32                    // simulated goroutines parked in Wait
	s       atomic.Pointer[sched.Scheduler] // the last waiters' (checkShared)

	// The last wait's: whose, L's mark once it was released, and the time
	// (missable).
	waitBy   atomic.Pointer[sched.Task]
	waitMark atomic.Uint64
	waitAt   atomic.Int64
}

// NewCond returns a Cond with locker l. Its real-World half is set up
// here, so outside a simulation every method is sync.Cond's plus one
// branch; a Cond made as a literal (Cond{L: l}) sets it up on first use.
func NewCond(l sync.Locker) *Cond {
	c := &Cond{L: l}
	c.real.L = l
	c.ready.Store(1)
	return c
}

// Wait atomically unlocks c.L and suspends the caller until Signal or
// Broadcast wakes it, then locks c.L again before returning. As with
// sync.Cond, the caller should wait in a loop that rechecks its
// condition.
func (c *Cond) Wait() { c.WaitAs("Cond.Wait") }

// WaitAs is Wait, with why shown for the waiting goroutine in a
// simulation's reports (Host.Waiting, deadlock and hang reports):
// "read from db1:5432" says more than "Cond.Wait". In the real World it
// is Wait. A device waits this way (package sim).
func (c *Cond) WaitAs(why string) {
	if t := sched.CurrentTask(); t != nil { // nil at once outside a simulation
		// Unlock and park can't be separated: no other simulated goroutine
		// runs until this one parks.
		s := t.Sched()
		sched.RaceOff() // race detection: the bookkeeping's sync hidden, the user's lock's seen
		prev := c.s.Swap(s)
		sched.RaceOn()
		c.L.Unlock()
		// After the Unlock: a goroutine failed for sharing doesn't keep
		// the lock from the other simulation's goroutines.
		sched.RaceOff()
		checkShared(s, "dst.Cond", false, prev)
		c.waitBy.Store(t)
		c.waitMark.Store(lockMark(c.L))
		c.waitAt.Store(int64(s.Now()))
		c.waiters.Add(1)
		s.ParkOn(c, why)
		c.waiters.Add(-1)
		sched.RaceOn()
		c.L.Lock()
		return
	}
	if sched.Active() {
		if s := c.s.Load(); s != nil && s.OnLoop() {
			s.Current() // a callback between steps can't wait: misuse
		}
	}
	c.realCond().Wait()
}

// WaitAsFor is WaitAs that also returns once d has passed, by the
// caller's clock (as w.Sleep(d) would), woken or not: the caller rechecks
// its condition and the time, as after any Wait. A component waits for a
// deadline this way (package sim). In the real World a timer broadcasts
// c after d, so other waiters may wake early too, as a Cond allows.
//
// Verified:
//   - [wait-for-returns] WaitAsFor returns once d has passed, however
//     short d is and whatever L is (an RWMutex's RLocker too), with no
//     Signal or Broadcast by anyone else.
func (c *Cond) WaitAsFor(why string, d time.Duration) {
	if d >= 1<<62 { // never, as far as a run goes (and no overflow)
		c.WaitAs(why)
		return
	}
	if t := sched.CurrentTask(); t != nil {
		s := t.Sched()
		ev := s.AtFor(t.Machine.Inc(), t.Machine.TrueAfter(max(d, 0)), func() { s.WakeAll(c) })
		c.WaitAs(why)
		ev.Stop()
		return
	}
	// The timer may fire before this goroutine is on c's list of waiters,
	// and that Broadcast is lost. So it goes on, less and less often,
	// until the wait is over. (Taking c.L before the Broadcast would do
	// for a Mutex, but a read lock keeps no one out.)
	var over atomic.Bool
	tm := time.AfterFunc(d, func() {
		for wait := 20 * time.Microsecond; !over.Load(); wait *= 2 {
			c.Broadcast()
			time.Sleep(wait)
		}
	})
	c.Wait()
	over.Store(true)
	tm.Stop()
}

// Signal wakes one goroutine waiting on c, if there is any. Called without
// c.L, it can come just before a goroutine that has checked its condition
// begins to wait, and be lost, in a simulation too
// ([unlocked-signal-may-miss]).
func (c *Cond) Signal() {
	if sched.Active() && c.simWake(false) { // inlined: the real World's cost is the flag
		return
	}
	c.realCond().Signal()
}

// Broadcast wakes all goroutines waiting on c.
func (c *Cond) Broadcast() {
	if sched.Active() && c.simWake(true) {
		return
	}
	c.realCond().Broadcast()
}

// simWake wakes c's simulated waiters (one, or all) if some wait and the
// caller is a simulated goroutine (a task, its deferred end included) or
// a callback of their scheduler's loop, reporting whether it did.
func (c *Cond) simWake(all bool) bool {
	sched.RaceOff() // race detection: the bookkeeping's sync hidden
	if c.waiters.Load() == 0 {
		sched.RaceOn()
		return false
	}
	var s *sched.Scheduler
	if t := sched.CurrentTask(); t != nil {
		s = t.Sched()
	} else if s = c.s.Load(); s == nil || !s.OnLoop() {
		sched.RaceOn()
		return false
	} // else the waiters' scheduler, running a callback between steps
	if n, last := s.Waiting(c); c.missable(s, last) {
		s.Logf("a Signal or Broadcast without the lock comes before %s waits: it is missed", last)
		for ; n > 1; n-- {
			s.WakeOne(c)
			if !all {
				break
			}
		}
		sched.RaceOn()
		return true
	}
	if all {
		s.WakeAll(c)
	} else {
		s.WakeOne(c)
	}
	sched.RaceOn()
	return true
}

// missable reports whether a Signal or Broadcast by the running goroutine
// misses last, the last goroutine in c's queue. In Go that one may still be
// between its check of the condition and its Wait, holding c.L, until
// someone else takes c.L: so while no one has (nor asked who waits), and at
// the instant it began to wait, a quarter of the signals miss it.
func (c *Cond) missable(s *sched.Scheduler, last *sched.Task) bool {
	mark := lockMark(c.L)
	return mark != 0 && mark == c.waitMark.Load() && last != nil && last == c.waitBy.Load() &&
		int64(s.Now()) == c.waitAt.Load() && !s.LookedSince(mark) &&
		s.InTask() && !s.Hooking() && s.OneIn(4)
}

// lockMark is when l was last taken or released, 0 if l isn't a lock that
// says so.
func lockMark(l sync.Locker) uint64 {
	switch l := l.(type) {
	case *Mutex:
		if l != nil {
			return l.last.Value()
		}
	case *RWMutex:
		if l != nil {
			return l.last.Value()
		}
	}
	return 0
}

// realCond is the real World's sync.Cond, set up on first use for a Cond
// made as a literal.
func (c *Cond) realCond() *sync.Cond {
	if c.ready.Load() == 0 {
		c.initReal()
	}
	return &c.real
}

func (c *Cond) initReal() {
	c.init.Lock()
	defer c.init.Unlock()
	if c.ready.Load() == 0 {
		c.real.L = c.L
		c.ready.Store(1)
	}
}
