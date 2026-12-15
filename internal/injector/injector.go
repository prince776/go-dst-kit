// Package injector is a run's faults: the Mix resolved into a run
// (Faults: each fault's Injector, the per-call rates and properties the
// devices ask), and the loop (Loop) that runs the scheduled and triggered
// faults: in the
// fault phase it gives each fault its turns, numbers each fault event (as
// Path.Drop counts them), makes a fork's strikes, fires the triggered
// faults on their events, and ends every lasting injection by the phase's
// end. It keeps each injection's outcome (did it act, was it refused, and
// why) and the cause the targets' actions are done for.
//
// The runner (dsttest) gives it the system the faults see and is told of
// every injection that acted (Env); the targets report into the current
// injection (Acted, Refused).
//
// With race detection on, every Injector method the kit calls (Wait,
// Choose, Inject, an Undo's Do and Next, and dsttest's Summary and
// Settings) runs as device code (devmark): a fault is the kit's
// machinery, built-in or the test's own, and may read a device's state.
// A fake service's op on dst.Call's serve goroutine stays the program's.
//
// Verified:
//   - [race-kit-callbacks] With race detection on, a test's own fault,
//     next to a built-in one, whose methods share state or read a user
//     device's state while the program uses it, is never reported as a
//     race with a side that isn't device code; the program reading the
//     fault's state unsynced is reported; a fake service's ops on
//     dst.Call's serve goroutines are reported when they race and not
//     when a dst.Mutex orders them (the request and the reply order a
//     caller and its op).
//
// Depends on: fault, internal/devmark, internal/sched
package injector

import (
	"cmp"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// strikePoll bounds how soon after a fork that strikes its fault comes
// (uniform in [0, strikePoll)).
const strikePoll = 10 * time.Millisecond

// Cause is what a fault action is done for: the fault and its event's
// number (0: a per-call fault's).
type Cause struct {
	Fault string
	N     int
	Call  int // a call fault's number, in its own sequence (Faults.Fired); 0 for a fault event
}

// Injection is one injection that acted.
type Injection struct {
	Cause
	Class   string        // the fault's name, or "strike"
	At      time.Duration // true time
	Elapsed time.Duration // since the fault phase started
	On      []fault.Target
}

// Env is the runner's side.
type Env interface {
	Logf(format string, args ...any)
	// Mark records a coverage marker ("fault: NAME").
	Mark(marker string)
	// System is what the faults see; boot, when not nil, narrows the
	// hosts to the one booting (its AtBoot faults).
	System(boot fault.Host) fault.System
	// Injected is told of each injection that acted, before its Undo is
	// planned.
	Injected(in Injection)
}

// Config is the run's.
type Config struct {
	Phase   time.Duration // the fault phase's length
	Drop    []int         // the fault events to drop (Path.Drop)
	Strikes []bool        // whether each fork, by number - 1, strikes (Fork.Strike)
}

// A turn: a scheduled fault's next injection, an Undo, a strike.
type turn struct {
	at     time.Duration // from the fault phase's start
	f      *scheduled    // a fault's turn (nil: see fn)
	fn     func()        // an Undo's, a strike's
	strike bool          // a strike's: not made once the phase is over
	ord    int           // ties go in the order turns were planned
}

// scheduled is one fault that is on this run (a triggered one too).
type scheduled struct {
	name   string
	marker string // "fault: NAME"
	inj    fault.Injector
	loop   *rand.Rand // Wait's draws, and each injection's stream's seed
	turns  uint64
}

// trigger is a Triggered fault's event.
type trigger struct {
	f  *scheduled
	ev fault.Event
}

// outcome is one injection's: whether a target acted, or refused (and
// why).
type outcome struct {
	acted, refused bool
	by             string
}

// Loop is a run's injector.
type Loop struct {
	s       *sched.Scheduler
	env     Env
	cfg     Config
	entries []Entry

	start    time.Duration // the fault phase's, true time
	task     *sched.Task   // the loop's, while it runs
	triggers []trigger     // set while the loop runs
	fired    []trigger     // triggered by a marker, to inject
	events   int           // fault events numbered so far
	drops    map[int]bool
	cause    *Cause   // what the targets' actions are done for now
	out      *outcome // the current injection's (a scratch one outside)
	turns    []turn
	ord      int
	running  bool
}

// NewLoop is a run's injector over its faults' entries.
func NewLoop(s *sched.Scheduler, env Env, cfg Config, entries []Entry) *Loop {
	l := &Loop{s: s, env: env, cfg: cfg, entries: entries, drops: map[int]bool{}, out: &outcome{}}
	for _, n := range cfg.Drop {
		l.drops[n] = true
	}
	return l
}

// Start is when the fault phase started (true time).
func (l *Loop) Start() time.Duration { return l.start }

// Elapsed is the time since the fault phase started.
func (l *Loop) Elapsed() time.Duration { return l.s.Now() - l.start }

// Events is how many fault events were numbered.
func (l *Loop) Events() int { return l.events }

// Running reports whether the fault phase's loop runs.
func (l *Loop) Running() bool { return l.running }

// Acted records that the current injection changed something.
func (l *Loop) Acted() { l.out.acted = true }

// Refused records that a target refused the current injection's action;
// a reason (a limit, a Skip's) is kept if none was given before.
func (l *Loop) Refused(reason string) {
	l.out.refused = true
	if l.out.by == "" {
		l.out.by = reason
	}
}

// Cause is what the targets' actions are done for now, if anything (a
// fault's injection or Undo; not the test's own).
func (l *Loop) Cause() (Cause, bool) {
	if l.cause == nil {
		return Cause{}, false
	}
	return *l.cause, true
}

// As runs fn with c as the cause (a per-call fault's power loss, a
// termination's end), then restores the one before.
func (l *Loop) As(c Cause, fn func()) {
	prev := l.cause
	l.cause = &c
	defer func() { l.cause = prev }()
	fn()
}

func (l *Loop) plan(t turn) {
	t.ord = l.ord
	l.ord++
	l.turns = append(l.turns, t)
}

// number numbers a fault event (a fault's turn, a strike), as Path.Drop
// counts them, and says whether it is dropped. A refused injection keeps
// its number.
func (l *Loop) number(what string) bool {
	l.events++
	n := l.events
	if l.drops[n] {
		l.env.Logf("inject: fault event %d at %v: %s, dropped", n, l.Elapsed(), what)
		return true
	}
	l.env.Logf("inject: fault event %d at %v: %s", n, l.Elapsed(), what)
	return false
}

// undo plans u for c: Do After it (by the phase's end at the latest),
// then what Next returns, the same way.
func (l *Loop) undo(c Cause, u fault.Undo) {
	if u.Do == nil && u.Next == nil {
		return
	}
	at := min(l.Elapsed()+max(u.After, 0), l.cfg.Phase)
	l.plan(turn{at: at, fn: func() {
		l.As(c, func() {
			if u.Do != nil {
				l.env.Logf("inject: %s ends", c.Fault)
				if sched.RaceSim() {
					devmark.Call(l.s, u.Do) // race detection: a fault acts as device code
				} else {
					u.Do()
				}
			}
			if u.Next != nil {
				if sched.RaceSim() {
					l.undo(c, devmark.Ret0(l.s, u.Next))
				} else {
					l.undo(c, u.Next())
				}
			}
		})
	}})
}

// inject does one injection of f, from stream r, on what Choose picks in
// sys; a dropped one still chooses (its draws are made) but injects
// nothing. An injection inside another (a boot during an injection's
// power-on) has its own outcome and cause; the outer one's resume after
// it ([nested-injection]). It reports whether anything was injected.
func (l *Loop) inject(sys fault.System, f *scheduled, r *rand.Rand, drop bool, class string) bool {
	var on []fault.Target
	if sched.RaceSim() {
		on = devmark.Ret2(l.s, f.inj.Choose, sys, r) // race detection: a fault acts as device code
	} else {
		on = f.inj.Choose(sys, r)
	}
	if drop || len(on) == 0 {
		return false
	}
	c := Cause{Fault: f.name, N: l.events}
	out := &outcome{}
	prevOut := l.out
	l.out = out
	var u fault.Undo
	l.As(c, func() {
		if sched.RaceSim() {
			u = devmark.Ret2(l.s, f.inj.Inject, on, r)
		} else {
			u = f.inj.Inject(on, r)
		}
	})
	l.out = prevOut
	if out.refused && !out.acted {
		if out.by != "" {
			l.env.Logf("inject: %s: skipped (%s)", f.name, out.by)
		} else {
			l.env.Logf("inject: %s: nothing to do (skipped)", f.name)
		}
		return false
	}
	l.As(c, func() {
		l.env.Injected(Injection{Cause: c, Class: class, At: l.s.Now(), Elapsed: l.Elapsed(), On: on})
	})
	l.env.Mark(f.marker)
	l.undo(c, u)
	return true
}

func (l *Loop) stream(f *scheduled) *rand.Rand {
	f.turns++
	return rand.New(rand.NewPCG(f.loop.Uint64(), f.turns))
}

// Boot injects the AtBoot faults on h, which is booting: then and there,
// before its own code runs, on it alone ([boot-faults-first]). Only
// while the loop runs.
func (l *Loop) Boot(h fault.Host) {
	if !l.running {
		return
	}
	for _, t := range l.triggers {
		if t.ev.Boot {
			drop := l.number(t.f.name)
			l.inject(l.env.System(h), t.f, l.stream(t.f), drop, t.f.name)
		}
	}
}

// Marker queues the triggered faults the marker matches and wakes the
// loop (in the fault phase only).
func (l *Loop) Marker(marker string) {
	if !l.running || marker == "" {
		return
	}
	n := len(l.fired)
	for _, t := range l.triggers {
		if t.ev.Marker == marker {
			l.fired = append(l.fired, t)
		}
	}
	if len(l.fired) > n {
		l.s.Interrupt(l.task)
	}
}

// Run injects the scheduled faults until the fault phase ends, then ends
// every injection still lasting, in the order planned, each Next too
// ([faults-in-phase]). It runs in a task of its own, which sleep puts to
// sleep. Each fault draws from streams of its own: Wait from
// Rand("fault/NAME"), and each injection (Choose, Inject) from a stream
// seeded by one draw of it, so what one injection draws never moves
// another's, nor another fault's ([drop-keeps-draws]).
func (l *Loop) Run(sleep func(time.Duration)) {
	s := l.s
	l.start = s.Now()
	phase := l.cfg.Phase
	sys := l.env.System(nil)
	var all []*scheduled
	for _, e := range l.entries {
		if e.Inj == nil {
			continue
		}
		if _, ok := fault.Capability[fault.CallInjector](e.Inj); ok {
			continue // asked by the devices
		}
		f := &scheduled{name: e.Fault.Name(), marker: "fault: " + e.Fault.Name(), inj: e.Inj, loop: s.Rand("fault/" + e.Fault.Name())}
		if tr, ok := fault.Capability[fault.Triggered](e.Inj); ok {
			l.triggers = append(l.triggers, trigger{f, tr.Trigger()})
			continue
		}
		all = append(all, f)
		var d time.Duration
		var ok bool
		if sched.RaceSim() {
			// Race detection: a fault's Wait is device code, as its Choose
			// and Inject are (it may read a device's state, as they may:
			// a built-in fault and a test's own judged alike).
			d, ok = devmark.Ret1x2(l.s, f.inj.Wait, f.loop)
		} else {
			d, ok = f.inj.Wait(f.loop)
		}
		if ok {
			l.plan(turn{at: d, f: f})
		}
	}
	l.task, l.running = s.Current(), true
	defer func() { l.task, l.running, l.triggers, l.fired = nil, false, nil, nil }()
	// A strike (Fork.Strike): one injection of a scheduled fault that is
	// on, just after the fork, from the strike stream. A fork that strikes
	// wakes the loop (Interrupt); until then it does exactly what it does
	// without strikes, so a strike fork's prefix is its parent's run
	// ([fork-strike-prefix]). The loop then sleeps through the recovery
	// phase in the runner's task: a strike fork applied after the fault
	// phase must not wake it.
	var rs *rand.Rand
	strike := func() {
		drop := l.number("strike")
		if rs == nil {
			rs = s.Rand("strike")
		}
		order := rs.Perm(len(all))
		r := rand.New(rand.NewPCG(rs.Uint64(), 0))
		for _, i := range order {
			f := all[i]
			if l.inject(sys, f, r, drop, "strike") {
				l.env.Logf("inject: a strike: %s", f.name)
				l.env.Mark("a fork struck")
				return
			}
			if drop {
				return
			}
		}
	}
	woke := false
	if slices.Contains(l.cfg.Strikes, true) {
		s.OnFork = func(n int) {
			if l.cfg.Strikes[n-1] {
				woke = true
				s.Interrupt(l.task)
			}
		}
		defer func() { s.OnFork = nil }()
	}
	struck := 0 // forks applied that the loop has handled
	for {
		next, i := phase, -1
		for j, t := range l.turns {
			if t.at < next || t.at == next && i >= 0 && t.ord < l.turns[i].ord {
				next, i = t.at, j
			}
		}
		if d := next - l.Elapsed(); d > 0 && !woke && len(l.fired) == 0 {
			sleep(d)
		}
		if woke {
			woke = false
			if rs == nil {
				rs = s.Rand("strike")
			}
			for n := s.ForksApplied(); struck < n; struck++ {
				if l.cfg.Strikes[struck] {
					l.plan(turn{at: l.Elapsed() + time.Duration(rs.Int64N(int64(strikePoll))), fn: strike, strike: true})
				}
			}
			continue
		}
		if len(l.fired) > 0 {
			t := l.fired[0]
			l.fired = l.fired[1:]
			drop := l.number(t.f.name)
			l.inject(sys, t.f, l.stream(t.f), drop, t.f.name)
			continue
		}
		if l.Elapsed() < next {
			continue // woken early, by nothing that needs a turn
		}
		if i < 0 {
			break
		}
		t := l.turns[i]
		l.turns = slices.Delete(l.turns, i, i+1)
		if t.fn != nil {
			t.fn()
			continue
		}
		f := t.f
		drop := l.number(f.name)
		l.inject(sys, f, l.stream(f), drop, f.name)
		var d time.Duration
		var ok bool
		if sched.RaceSim() {
			d, ok = devmark.Ret1x2(l.s, f.inj.Wait, f.loop) // race detection: device code
		} else {
			d, ok = f.inj.Wait(f.loop)
		}
		if ok {
			l.plan(turn{at: t.at + d, f: f})
		}
	}
	// The fault phase is over: every injection still lasting ends now, in
	// the order planned, each Next too ([faults-in-phase]).
	l.running, l.triggers, l.fired = false, nil, nil
	for len(l.turns) > 0 {
		slices.SortStableFunc(l.turns, planned)
		t := l.turns[0]
		l.turns = l.turns[1:]
		if t.fn != nil && !t.strike {
			t.fn()
		}
	}
}

// planned orders turns by time, then in the order they were planned. It
// compares, never subtracts: a difference of times past int's range (over
// about 2.1s where int is 32 bits) would flip its sign.
func planned(a, b turn) int {
	if c := cmp.Compare(a.at, b.at); c != 0 {
		return c
	}
	return cmp.Compare(a.ord, b.ord)
}
