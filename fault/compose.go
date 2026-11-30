package fault

import (
	"math/rand/v2"
	"strings"
	"time"
)

// Together is a fault that, at each turn of when, injects every part at
// once (each choosing its own targets): a zone cut and its hosts powered
// off. The parts end together, when the last would. The parts' own
// schedules are unused; a part the run turns off is left out.
func Together(name string, when Schedule, parts ...Fault) Fault {
	return &together{name: name, p: params{sched: &when}, parts: parts}
}

type together struct {
	name  string
	p     params
	parts []Fault
}

func (t *together) Name() string { return t.name }

func (t *together) With(p ...Param) Fault {
	g := *t
	g.p = t.p.with(p)
	return &g
}

func (t *together) ForRun(settings *rand.Rand, run Run) Injector {
	if t.p.offRun(settings) {
		return nil
	}
	in := &togetherRun{sched: t.p.sched.forRun(settings, run)}
	for i, f := range t.parts {
		sub := rand.New(rand.NewPCG(settings.Uint64(), uint64(i)))
		if pi := f.ForRun(sub, run); pi != nil {
			in.parts, in.names = append(in.parts, pi), append(in.names, f.Name())
		}
	}
	if len(in.parts) == 0 {
		return nil
	}
	return in
}

type togetherRun struct {
	sched *Schedule
	parts []Injector
	names []string
	n     []int // targets per part, from the last Choose
}

func (t *togetherRun) Wait(r *rand.Rand) (time.Duration, bool) { return t.sched.next(r) }

func (t *togetherRun) Choose(sys System, r *rand.Rand) []Target {
	var out []Target
	t.n = t.n[:0]
	for _, p := range t.parts {
		got := p.Choose(sys, r)
		t.n = append(t.n, len(got))
		out = append(out, got...)
	}
	return out
}

func (t *togetherRun) Inject(on []Target, r *rand.Rand) Undo {
	var undos []Undo
	for i, p := range t.parts {
		k := 0
		if i < len(t.n) {
			k = min(t.n[i], len(on))
		}
		part := on[:k]
		on = on[k:]
		if len(part) == 0 {
			continue
		}
		if u := p.Inject(part, r); u.Do != nil || u.Next != nil {
			undos = append(undos, u)
		}
	}
	return joinUndos(undos)
}

func (t *togetherRun) Summary() string {
	var parts []string
	for i, p := range t.parts {
		parts = append(parts, t.names[i]+" ("+p.Summary()+")")
	}
	return t.sched.describe() + ", together: " + strings.Join(parts, "; ")
}

// Then is a fault that, at each turn of first's schedule, injects first,
// and after the delay injects then on the same targets (terminate, wait
// out the grace period, cut the power). It ends when then's injection
// does; first's Undo runs on its own if it ends before then starts, else
// with then's. If the run turns then off, it is first alone.
func Then(name string, first Fault, after time.Duration, then Fault) Fault {
	return &thenFault{name: name, first: first, after: after, then: then}
}

type thenFault struct {
	name        string
	first, then Fault
	after       time.Duration
}

func (t *thenFault) Name() string { return t.name }

func (t *thenFault) ForRun(settings *rand.Rand, run Run) Injector {
	a := t.first.ForRun(rand.New(rand.NewPCG(settings.Uint64(), 0)), run)
	b := t.then.ForRun(rand.New(rand.NewPCG(settings.Uint64(), 1)), run)
	if a == nil {
		return nil
	}
	return &thenRun{first: a, then: b, after: t.after, names: [2]string{t.first.Name(), t.then.Name()}}
}

type thenRun struct {
	first, then Injector
	after       time.Duration
	names       [2]string
}

func (t *thenRun) Wait(r *rand.Rand) (time.Duration, bool) { return t.first.Wait(r) }
func (t *thenRun) Choose(sys System, r *rand.Rand) []Target {
	return t.first.Choose(sys, r)
}

func (t *thenRun) Inject(on []Target, r *rand.Rand) Undo {
	u1 := t.first.Inject(on, r)
	if t.then == nil {
		return u1
	}
	var u2 Undo
	inject := func() { u2 = t.then.Inject(on, r) }
	if (u1.Do != nil || u1.Next != nil) && u1.After <= t.after {
		// first ends on its own, then then starts.
		return Undo{After: u1.After, Do: u1.Do, Next: func() Undo {
			next := Undo{}
			if u1.Next != nil {
				next = u1.Next()
			}
			return joinUndos([]Undo{next, {After: t.after - u1.After, Do: inject, Next: func() Undo { return u2 }}})
		}}
	}
	return Undo{After: t.after, Do: inject, Next: func() Undo {
		if u1.Do == nil && u1.Next == nil {
			return u2
		}
		u1.After = u2.After // first's Undo runs with then's
		return joinUndos([]Undo{u2, u1})
	}}
}

func (t *thenRun) Summary() string {
	s := t.names[0] + " (" + t.first.Summary() + ")"
	if t.then != nil {
		s += ", then after " + short(t.after) + " " + t.names[1] + " (" + t.then.Summary() + ")"
	}
	return s
}

// Either is a fault with one schedule, each turn of which is one of two
// kinds: a in the run's share of turns (share, a Level: Level(0,
// 1).Ends(0.25) has a quarter of runs only a, a quarter only b), else b;
// the part picked chooses its targets and injects. A process killed or a
// host powered off, mixed per run: host.crash. The parts' own schedules
// and on/off draws are unused (a part that isn't Settable keeps its
// on/off draw); a Lasting or Size among shared is drawn once for the run
// and given to both parts, so the two kinds' downtimes match.
func Either(name string, when Schedule, share Param, a, b Fault, shared ...Param) Fault {
	p := params{sched: &when}.with(append([]Param{share}, shared...))
	return &either{name: name, p: p, parts: [2]Fault{a, b}}
}

type either struct {
	name  string
	p     params
	parts [2]Fault
}

func (e *either) Name() string { return e.name }

func (e *either) With(p ...Param) Fault {
	g := *e
	g.p = e.p.with(p)
	return &g
}

func (e *either) ForRun(settings *rand.Rand, run Run) Injector {
	if e.p.offRun(settings) {
		return nil
	}
	in := &eitherRun{sched: e.p.sched.forRun(settings, run), rp: e.p.forRun(settings)}
	for i, f := range e.parts {
		if s, ok := f.(Settable); ok {
			ps := []Param{OffShare(0)}
			if in.rp.hasLast {
				r := e.p.lasting
				r.lo, r.hi = in.rp.lastRun, in.rp.lastRun
				ps = append(ps, r)
			}
			if in.rp.hasSize {
				r := e.p.size
				r.lo, r.hi = in.rp.sizeRun, in.rp.sizeRun
				ps = append(ps, r)
			}
			f = s.With(ps...)
		}
		in.parts[i] = f.ForRun(rand.New(rand.NewPCG(settings.Uint64(), uint64(i))), run)
		in.names[i] = f.Name()
	}
	if in.parts[0] == nil && in.parts[1] == nil {
		return nil
	}
	if in.sched.kind == schedAtBoot || in.sched.kind == schedAfter {
		return &eitherTriggered{in}
	}
	return in
}

type eitherRun struct {
	sched *Schedule
	rp    runParams
	parts [2]Injector
	names [2]string
	pick  int // the part the last Choose picked
}

func (e *eitherRun) Wait(r *rand.Rand) (time.Duration, bool) { return e.sched.next(r) }

func (e *eitherRun) Choose(sys System, r *rand.Rand) []Target {
	e.pick = 1
	if r.Float64() < e.rp.level {
		e.pick = 0
	}
	if e.parts[e.pick] == nil {
		return nil // that part is off this run (not Settable)
	}
	return e.parts[e.pick].Choose(sys, r)
}

func (e *eitherRun) Inject(on []Target, r *rand.Rand) Undo {
	return e.parts[e.pick].Inject(on, r)
}

// Settings: the turns' mean gap, the shared Lasting and Size, and the
// share of turns that are the first part (Level).
func (e *eitherRun) Settings() RunSettings {
	return RunSettings{Every: e.sched.mean, Lasting: e.rp.lastRun, Size: e.rp.sizeRun, Level: e.rp.level}
}

func (e *eitherRun) StepsClocks() bool {
	for _, p := range e.parts {
		if cs, ok := p.(ClockStepper); ok && cs.StepsClocks() {
			return true
		}
	}
	return false
}

func (e *eitherRun) Summary() string {
	parts := []string{e.sched.describe()}
	for _, d := range e.rp.describe() {
		if !strings.HasPrefix(d, "level ") {
			parts = append(parts, d)
		}
	}
	return strings.Join(append(parts, percent(e.rp.level)+" of turns "+e.names[0]+", the rest "+e.names[1]), ", ")
}

type eitherTriggered struct{ *eitherRun }

func (t *eitherTriggered) Trigger() Event {
	return Event{Boot: t.sched.kind == schedAtBoot, Marker: t.sched.marker}
}
