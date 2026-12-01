package dsttest

import (
	"math/rand/v2"
	"slices"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// strikePoll bounds how soon after a fork that strikes its fault comes
// (uniform in [0, strikePoll)).
const strikePoll = 10 * time.Millisecond

// A nemesis turn: a scheduled fault's next injection, an Undo, a strike,
// or a triggered fault's.
type nemTurn struct {
	at     time.Duration // from the fault phase's start
	sf     *nemFault     // a fault's turn (nil: see fn)
	fn     func()        // an Undo's, a strike's
	strike bool          // a strike's: not made once the phase is over
	ord    int           // ties go in the order turns were planned
}

// nemFault is one scheduled fault that is on this run.
type nemFault struct {
	name   string
	marker string // "fault: NAME"
	inj    fault.Injector
	loop   *rand.Rand // Wait's draws, and each injection's stream's seed
	turns  uint64
}

// nemesis injects the scheduled faults until the fault phase ends, then
// ends every injection still lasting. Each fault draws from streams of
// its own: Wait from Rand("fault/NAME"), and each injection (Choose,
// Inject) from a stream seeded by one draw of it, so what one injection
// draws never moves another's, nor another fault's ([drop-keeps-draws]).
func (h *Harness) nemesis(w *dst.World) {
	s := h.sim.S
	h.faultStart = s.Now()
	phase := h.opts.FaultPhase
	elapsed := func() time.Duration { return s.Now() - h.faultStart }
	sys := system{h: h}
	var turns []nemTurn
	ord := 0
	plan := func(t nemTurn) {
		t.ord = ord
		ord++
		turns = append(turns, t)
	}
	drops := map[int]bool{}
	for _, n := range h.path.Drop {
		drops[n] = true
	}
	// number numbers a fault event (a fault's turn, a strike), as
	// Path.Drop counts them, and says whether it is dropped.
	number := func(what string) (int, bool) {
		h.faultsFired++
		n := h.faultsFired
		if drops[n] {
			h.Logf("nemesis: fault event %d at %v: %s, dropped", n, elapsed(), what)
			return n, true
		}
		h.Logf("nemesis: fault event %d at %v: %s", n, elapsed(), what)
		return n, false
	}
	// An Undo, and what it does next, act for the injection's cause.
	var undo func(c cause, u fault.Undo)
	undo = func(c cause, u fault.Undo) {
		if u.Do == nil && u.Next == nil {
			return
		}
		at := min(elapsed()+max(u.After, 0), phase)
		plan(nemTurn{at: at, fn: func() {
			h.cause = &c
			defer func() { h.cause = nil }()
			if u.Do != nil {
				h.Logf("nemesis: %s ends", c.fault)
				u.Do()
			}
			if u.Next != nil {
				undo(c, u.Next())
			}
		}})
	}
	// inject does one injection of f, from stream r, on what Choose picks;
	// a dropped one still chooses (its draws are made) but injects
	// nothing. It reports whether anything was injected.
	injectIn := func(sys system, f *nemFault, r *rand.Rand, drop bool, class string) bool {
		on := f.inj.Choose(sys, r)
		if drop || len(on) == 0 {
			return false
		}
		c := cause{fault: f.name, n: h.faultsFired}
		// An injection inside another (a boot during a test's own reboot
		// action) has its own outcome: the outer one's acted, refused and
		// cause resume after it.
		prevCause, prevActed, prevRefused, prevBy := h.cause, h.acted, h.refused, h.refusedBy
		defer func() { h.acted, h.refused, h.refusedBy = prevActed, prevRefused, prevBy }()
		h.acted, h.refused, h.refusedBy, h.cause = false, false, "", &c
		u := f.inj.Inject(on, r)
		h.cause = prevCause
		if h.refused && !h.acted {
			if h.refusedBy != "" {
				h.Logf("nemesis: %s: skipped (%s)", f.name, h.refusedBy)
			} else {
				h.Logf("nemesis: %s: nothing to do (skipped)", f.name)
			}
			return false
		}
		h.faultsDone = append(h.faultsDone, FaultEvent{N: h.faultsFired, Class: class, At: elapsed()})
		in := injection{n: c.n, fault: f.name, at: s.Now()}
		for _, t := range on {
			h.noteHit(f.name, t)
			in.targets = append(in.targets, t.Name())
			if _, ok := t.(devT); ok {
				h.cause = &c
				h.tag(t.Name()) // what the device began now is this injection's (device.Period)
				h.cause = nil
			}
		}
		h.injections = append(h.injections, in)
		h.Sometimes(f.marker)
		undo(c, u)
		return true
	}
	inject := func(f *nemFault, r *rand.Rand, drop bool, class string) bool {
		return injectIn(sys, f, r, drop, class)
	}
	stream := func(f *nemFault) *rand.Rand {
		f.turns++
		return rand.New(rand.NewPCG(f.loop.Uint64(), f.turns))
	}
	var scheduled []*nemFault
	for _, e := range h.faults.Entries {
		if e.Inj == nil {
			continue
		}
		if _, ok := fault.Capability[fault.CallInjector](e.Inj); ok {
			continue // asked by the devices
		}
		f := &nemFault{name: e.Fault.Name(), marker: "fault: " + e.Fault.Name(), inj: e.Inj, loop: s.Rand("fault/" + e.Fault.Name())}
		if tr, ok := fault.Capability[fault.Triggered](e.Inj); ok {
			h.triggers = append(h.triggers, trigger{f, tr.Trigger()})
			continue
		}
		scheduled = append(scheduled, f)
		if d, ok := f.inj.Wait(f.loop); ok {
			plan(nemTurn{at: d, sf: f})
		}
	}
	// A triggered fault's event (a marker) wakes the nemesis, which
	// injects it at once. A boot injects its AtBoot faults then and there,
	// in the restart, before the machine's own code runs, on that machine
	// alone ([boot-faults-first]).
	me := s.Current()
	h.nemTask = me
	h.bootInject = func(m *Host) {
		for _, t := range h.triggers {
			if t.ev.Boot {
				_, drop := number(t.f.name)
				injectIn(system{h: h, only: m}, t.f, stream(t.f), drop, t.f.name)
			}
		}
	}
	defer func() { h.nemTask, h.bootInject = nil, nil }()
	// A strike (Fork.Strike): one injection of a scheduled fault that is
	// on, just after the fork, from the strike stream. A fork that strikes
	// wakes the nemesis (Interrupt); until then it does exactly what it
	// does without strikes, so a strike fork's prefix is its parent's run
	// ([fork-strike-prefix]). The nemesis then sleeps through the recovery
	// phase in the runner's task: a strike fork applied after the fault
	// phase must not wake it.
	var rs *rand.Rand
	strike := func() {
		_, drop := number("strike")
		if rs == nil {
			rs = s.Rand("strike")
		}
		order := rs.Perm(len(scheduled))
		r := rand.New(rand.NewPCG(rs.Uint64(), 0))
		for _, i := range order {
			f := scheduled[i]
			if inject(f, r, drop, "strike") {
				h.Logf("nemesis: a strike: %s", f.name)
				h.Sometimes("a fork struck")
				return
			}
			if drop {
				return
			}
		}
	}
	woke := false
	if slices.ContainsFunc(h.path.Forks, func(f Fork) bool { return f.Strike }) {
		s.OnFork = func(n int) {
			if h.path.Forks[n-1].Strike {
				woke = true
				s.Interrupt(me)
			}
		}
		defer func() { s.OnFork = nil }()
	}
	struck := 0 // forks applied that the nemesis has handled
	for {
		next, i := phase, -1
		for j, t := range turns {
			if t.at < next || t.at == next && i >= 0 && t.ord < turns[i].ord {
				next, i = t.at, j
			}
		}
		if d := next - elapsed(); d > 0 && !woke && len(h.fired) == 0 {
			w.Sleep(d)
		}
		if woke {
			woke = false
			if rs == nil {
				rs = s.Rand("strike")
			}
			for n := s.ForksApplied(); struck < n; struck++ {
				if h.path.Forks[struck].Strike {
					plan(nemTurn{at: elapsed() + time.Duration(rs.Int64N(int64(strikePoll))), fn: strike, strike: true})
				}
			}
			continue
		}
		if len(h.fired) > 0 {
			t := h.fired[0]
			h.fired = h.fired[1:]
			_, drop := number(t.f.name)
			inject(t.f, stream(t.f), drop, t.f.name)
			continue
		}
		if elapsed() < next {
			continue // woken early, by nothing that needs a turn
		}
		if i < 0 {
			break
		}
		t := turns[i]
		turns = slices.Delete(turns, i, i+1)
		if t.fn != nil {
			t.fn()
			continue
		}
		f := t.sf
		_, drop := number(f.name)
		inject(f, stream(f), drop, f.name)
		if d, ok := f.inj.Wait(f.loop); ok {
			plan(nemTurn{at: t.at + d, sf: f})
		}
	}
	// The fault phase is over: every injection still lasting ends now, in
	// the order planned, each Next too ([faults-in-phase]).
	h.triggers, h.bootInject = nil, nil
	for len(turns) > 0 {
		slices.SortStableFunc(turns, func(a, b nemTurn) int {
			if a.at != b.at {
				return int(a.at - b.at)
			}
			return a.ord - b.ord
		})
		t := turns[0]
		turns = turns[1:]
		if t.fn != nil && !t.strike {
			t.fn()
		}
	}
}

// trigger is a Triggered fault's event.
type trigger struct {
	f  *nemFault
	ev fault.Event
}

// fireTriggers queues the triggered faults the marker matches and wakes
// the nemesis (in the fault phase only).
func (h *Harness) fireTriggers(marker string) {
	if h.nemTask == nil || len(h.triggers) == 0 {
		return
	}
	for _, t := range h.triggers {
		if marker != "" && t.ev.Marker == marker {
			h.fired = append(h.fired, t)
		}
	}
	if len(h.fired) > 0 {
		h.sim.S.Interrupt(h.nemTask)
	}
}

// noteHit records that fault name hit target's machine (Machine.Faulted).
func (h *Harness) noteHit(name string, t fault.Target) {
	var m *Host
	switch x := t.(type) {
	case hostT:
		m = x.m
	case procT:
		m = x.p.host
	case devT:
		m = x.m
	case compT:
		m = x.m
	default:
		return
	}
	if h.hit == nil {
		h.hit = map[string]map[string]bool{}
	}
	if h.hit[name] == nil {
		h.hit[name] = map[string]bool{}
	}
	h.hit[name][m.Name()] = true
}
