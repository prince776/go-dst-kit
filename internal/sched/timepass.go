package sched

import (
	"container/heap"
	"fmt"
	"math"
	"math/rand/v2"
	"time"
)

// timepass.go: how the clock moves. It never goes back, and never passes
// a pending event. It moves
//
//   - when no goroutine of a running machine can run: to the next event
//     (loop);
//   - while goroutines can run: a little, now and then, as if one had
//     been preempted (Options.WorkChance), and by stepTime a step once
//     something could run for busySteps steps on end (longTime after
//     longSteps);
//   - while all that could run only poll (an atomic, World.Yield): by a
//     little more each round (creep);
//   - by readTime a read, within a step that read the clock clockReads
//     times.
//
// What is due fires before the next step or a few steps later, and
// what is due together fires in an order the seed picks.

const (
	// busySteps is how many steps may pass, something always able to run,
	// before each further one takes stepTime, about what one takes in
	// production: a loop waiting for time to pass ends
	// ([busy-loop-takes-time]), and a burst of work loses little. After
	// longSteps, which no burst should reach, each takes longTime.
	busySteps = 100_000
	stepTime  = 100 * time.Nanosecond
	longSteps = 1_000_000
	longTime  = time.Microsecond
	// clockReads is how often a task may read the clock within one step
	// before each further read takes readTime ([clock-poll-progresses]):
	// about what one takes in production, so a loop that stamps entries
	// loses little by it. A read is no scheduling point, unless the clock
	// can't move, for clockStuck further reads: an event is due, or the
	// runner's goroutine waits (KeepExact), and only they could end the
	// loop. From then on the task is known to poll, until it does
	// anything else: pollStuck reads are enough.
	clockReads = 100_000
	readTime   = 100 * time.Nanosecond
	clockStuck = 200_000
	pollStuck  = 1000
	// creepTime is what the first round of polling takes, creepDouble the
	// rounds of polling atomics (spinReads reads each) after which one
	// takes twice as long. A loop that polls once an item and does its
	// work takes 6ms for 100,000 items; one that waits an hour gets there
	// in some 11,000 rounds.
	creepTime   = time.Microsecond
	creepDouble = 512
	// yieldDouble is the same for World.Yield, which says that it waits: an
	// hour takes some 450 rounds.
	yieldDouble = 16
)

// timePass is the loop's state of it.
type timePass struct {
	rng *rand.Rand
	due float64 // the chance, at each step, that an event due fires first

	quiet time.Duration // the last instant nothing could run: WorkMax counts from it
	move  bool          // AtomicPoint drew a move: the loop makes it
	fire  bool          // ClockRead waits for what is due: it fires next

	exact  *Task  // KeepExact's
	parked uint64 // the step in which it parked last
	idle   uint64 // the steps taken when nothing could run last
}

func (s *Scheduler) initTime() {
	s.pass.rng = s.Rand("time")
	// From firing at once to letting goroutines go first for some 64
	// steps: in some seeds what one timer woke is well under way when the
	// next fires, in others hardly begun.
	s.pass.due = math.Pow(2, -6*s.ConfigRand("time").Float64())
}

// KeepExact holds the clock while the current task can run: what it does
// at a time it slept until happens at that time (the runner's faults and
// phases).
func (s *Scheduler) KeepExact() { s.pass.exact = s.Current() }

// StopWork ends the moves Options.WorkChance makes (the runner's recovery
// phase: a quiet period to finish in).
func (s *Scheduler) StopWork() { s.opts.WorkChance = 0 }

// NewLine numbers a line of events: those armed with AtLine under one
// number that are due together fire in the order they were armed.
func (s *Scheduler) NewLine() uint64 { s.lines++; return s.lines }

// tie places an event among those due at the same instant. A line's get
// one place, where seq orders them.
//
//go:norace
func (s *Scheduler) tie(line uint64, at time.Duration, seq uint64) uint64 {
	if line != 0 {
		return mix64(mix64(s.opts.Seed^line*0x9e3779b97f4a7c15) ^ uint64(at))
	}
	return mix64(s.curSeed ^ mix64(seq))
}

// mix64 is splitmix64's finalizer.
func mix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
	x = (x ^ x>>27) * 0x94d049bb133111eb
	return x ^ x>>31
}

// head is the next event, those stopped or of a dead incarnation dropped
// ([dead-runs-nothing]); nil if there is none.
//
//go:norace
func (s *Scheduler) head() *event {
	for len(s.events) > 0 {
		e := s.events[0]
		if (e.fn != nil || e.f != nil) && e.owner.Alive() {
			return e
		}
		heap.Pop(&s.events)
	}
	return nil
}

// busy reports whether a goroutine can run. One of a paused machine
// can't, though it is runnable.
//
//go:norace
func (s *Scheduler) busy() bool {
	if s.pausedN == 0 {
		return len(s.runnable) > 0
	}
	for _, t := range s.runnable {
		if !t.Machine.paused {
			return true
		}
	}
	return false
}

// eventFirst reports, before a step, whether an event fires first. It
// moves the clock for the work the goroutines do, to the next event at
// most.
//
//go:norace
func (s *Scheduler) eventFirst() bool {
	if !s.busy() {
		return false // the loop goes to the event
	}
	e := s.head()
	if e == nil || e.at > s.now {
		s.work(e)
	}
	fire := s.pass.fire
	s.pass.fire = false
	return e != nil && e.at <= s.now && (fire || s.pass.rng.Float64() < s.pass.due)
}

// work moves the clock while goroutines can run, next being the next
// event (nil: none).
//
//go:norace
func (s *Scheduler) work(next *event) {
	p := &s.pass
	exact := s.exactWaits()
	var d time.Duration
	if (p.move || s.drawWork()) && !exact {
		d = s.drawMove(s.workLeft())
	}
	p.move = false
	// The exact task's own loop takes time as any other's: it took the last
	// step, and didn't sleep since.
	if n := s.steps - p.idle; d <= 0 && n >= busySteps && (!exact || s.lastStepper == p.exact && p.parked != s.steps) {
		d = stepTime
		if n >= longSteps {
			d = longTime
		}
	}
	if d > 0 {
		s.moveTo(SatAdd(s.now, d), next)
	}
}

// exactWaits reports whether the exact task (KeepExact) waits for its
// step, which it takes at the time it woke.
//
//go:norace
func (s *Scheduler) exactWaits() bool { return s.pass.exact != nil && s.pass.exact.state == runnable }

// drawWork draws whether the clock moves before this step.
//
//go:norace
func (s *Scheduler) drawWork() bool {
	return s.opts.WorkChance > 0 && s.workLeft() > 0 && s.pass.rng.Float64() < s.opts.WorkChance
}

// drawMove draws a move of at most left, about log-uniformly over four
// decades: most are far smaller than what is left, so one doesn't use it
// up. In integers, as every time drawn in the loop: math.Pow's last bit
// differs between platforms, and a seed must not.
//
//go:norace
func (s *Scheduler) drawMove(left time.Duration) time.Duration {
	top := left >> s.pass.rng.IntN(13)
	return top - time.Duration(s.pass.rng.Int64N(int64(top/2)+1))
}

// workLeft is how much further the goroutines' work may move the clock
// before nothing can run.
//
//go:norace
func (s *Scheduler) workLeft() time.Duration {
	return SatSub(SatAdd(s.pass.quiet, s.opts.WorkMax), s.now)
}

// moveTo moves the clock to t, or to next's time if that comes first.
//
//go:norace
func (s *Scheduler) moveTo(t time.Duration, next *event) {
	if next != nil && next.at < t {
		t = next.at
	}
	if t <= s.now {
		return
	}
	s.now = t
	s.Trace(uint64(t))
}

// interrupts reports whether something may come before the next operation
// of a task that is alone: an event that is due, or a move of the clock.
//
//go:norace
func (s *Scheduler) interrupts() bool {
	if e := s.head(); e != nil && e.at <= s.now {
		return true
	}
	if !s.pass.move && s.drawWork() {
		s.pass.move = true
	}
	return s.pass.move
}

// ClockRead tells the scheduler that its caller, which Reads let through,
// read the clock ([clock-poll-progresses]).
//
//go:norace
func (s *Scheduler) ClockRead() {
	t := s.running.Load()
	if t == nil || s.hooking {
		return // a callback's, an invariant's; a crash hook's
	}
	if t.readStep != s.steps {
		t.readStep, t.reads, t.polls = s.steps, 0, false
	}
	if t.reads++; t.reads <= clockReads {
		return
	}
	next := s.head()
	if (next == nil || next.at > s.now) && !s.exactWaits() {
		s.moveTo(SatAdd(s.now, readTime), next)
		t.reads = clockReads
		return
	}
	stuck := int32(clockStuck)
	if t.polls {
		stuck = pollStuck
	}
	if t.reads > clockReads+stuck {
		s.pass.fire = next != nil && next.at <= s.now
		s.Yield()
		t.readStep, t.reads, t.polls = s.steps, clockReads, true
	}
}

// spin parks t, which is polling atomics, until something else happens or
// the clock has crept on.
//
//go:norace
func (s *Scheduler) spin(t *Task) {
	s.atomicStep = true
	t.state = parked
	t.softSpin = true
	t.blocked = "spinning on an atomic (waiting for another goroutine to act, or for time to pass)"
	s.spinners = append(s.spinners, t)
	s.spinStep = true
	s.noteSite(t)
	s.handOff(t)
	t.awaitBaton()
	t.blocked = ""
	if t.killed {
		t.end()
	}
}

// creep moves the clock on by one round of polling and lets the pollers
// look again, when nothing else can run, next being the next event (nil:
// none). It reports false when no one polls, or the round reaches next.
//
//go:norace
func (s *Scheduler) creep(next *event) bool {
	atomics := false
	d := time.Duration(-1) // the least of any one's
	for _, t := range s.spinners {
		n := creepBy(t.yields, yieldDouble)
		if t.softSpin {
			n, atomics = creepBy(t.rounds, creepDouble), true
		}
		if d < 0 || n < d {
			d = n
		}
	}
	if d < 0 || next == nil && !atomics {
		return false // with nothing pending, a Yield's spin is a deadlock
	}
	if next != nil && next.at <= SatAdd(s.now, d) {
		return false
	}
	if next == nil {
		if s.fruitless++; s.fruitless > spinLimit {
			s.Fail(&LimitError{fmt.Sprintf("goroutines spun on atomics %d times until t=%v with nothing else able to happen: no other goroutine runnable and no timer pending (%s)", spinLimit, s.now, s.busiest())})
			return true
		}
	}
	s.moveTo(SatAdd(s.now, d), nil)
	if s.opts.MaxTime > 0 && s.now > s.opts.MaxTime {
		s.Fail(s.timeLimit())
		return true
	}
	for _, t := range s.spinners {
		if t.softSpin {
			t.rounds++
		} else {
			t.yields++
		}
	}
	s.wakeSpinners()
	return true
}

// creepBy is how long the given round of polling takes: creepTime, twice
// that after double rounds, and so on, evenly in between.
func creepBy(rounds, double int32) time.Duration {
	rounds = min(rounds, 32*double) // over an hour a round
	d := creepTime << (rounds / double)
	return d + d*time.Duration(rounds%double)/time.Duration(double)
}

func (s *Scheduler) timeLimit() error {
	return &LimitError{fmt.Sprintf("the run didn't finish within %v of simulated time; busiest: %s", s.opts.MaxTime, s.busiest())}
}
