package fault

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
)

// A Param is one of a declaration's settings, or an override of it (Set):
// a Schedule, Lasting, Size, Level, Chance or OffShare.
type Param interface{ apply(p *params) }

type params struct {
	sched            *Schedule
	lasting, size    [2]time.Duration
	hasLast, hasSize bool
	level, chance    [2]float64
	hasLevel, hasCh  bool
	off              float64
	hasOff           bool
	capMax           time.Duration // 0: no cap
}

type paramFunc func(p *params)

func (f paramFunc) apply(p *params) { f(p) }

// Lasting is how long an injection lasts (Injection.For): its mean is drawn
// per run, log-uniformly in [lo, hi]; each injection's length is
// exponential around it.
func Lasting(lo, hi time.Duration) Param {
	return paramFunc(func(p *params) { p.lasting, p.hasLast = [2]time.Duration{lo, hi}, true })
}

// Size is how strong an injection is (Injection.Size): a per-run maximum
// drawn log-uniformly in [lo, hi], each injection's size log-uniform in
// [lo, that maximum]; Cap bounds it.
func Size(lo, hi time.Duration) Param {
	return paramFunc(func(p *params) { p.size, p.hasSize = [2]time.Duration{lo, hi}, true })
}

// Level is a ratio fixed for the run (Injection.Level), drawn uniformly in
// [lo, hi]: a lossy link's loss, a slow disk's factor.
func Level(lo, hi float64) Param {
	return paramFunc(func(p *params) { p.level, p.hasLevel = [2]float64{lo, hi}, true })
}

// Chance is a per-call fault's rate, or a property's (or Some's) share of
// targets, drawn per run uniformly in [lo, hi].
func Chance(lo, hi float64) Param {
	return paramFunc(func(p *params) { p.chance, p.hasCh = [2]float64{lo, hi}, true })
}

// OffShare is the share of runs the swarm turns the fault off in (default
// a third; 0 keeps it on in every run it is enabled in).
func OffShare(share float64) Param {
	return paramFunc(func(p *params) { p.off, p.hasOff = share, true })
}

func capParam(max time.Duration) Param {
	return paramFunc(func(p *params) {
		if p.capMax == 0 || max < p.capMax {
			p.capMax = max
		}
	})
}

func (p params) with(ps []Param) params {
	if p.sched != nil {
		s := *p.sched
		p.sched = &s
	}
	for _, x := range ps {
		x.apply(&p)
	}
	return p
}

// offRun is the swarm's on/off draw, always the settings stream's first.
func (p params) offRun(settings *rand.Rand) bool {
	off := 1.0 / 3
	if p.hasOff {
		off = p.off
	}
	return settings.Float64() < off
}

// runParams are a declaration's settings for one run.
type runParams struct {
	lastMean       time.Duration
	sizeLo, sizeHi time.Duration
	level, chance  float64
	params
}

func (p params) forRun(settings *rand.Rand) runParams {
	rp := runParams{params: p}
	if p.hasLast {
		rp.lastMean = logUniform(settings, p.lasting[0], p.lasting[1])
	}
	if p.hasSize {
		rp.sizeLo, rp.sizeHi = p.size[0], logUniform(settings, p.size[0], p.size[1])
		if p.capMax > 0 {
			rp.sizeHi = min(rp.sizeHi, p.capMax)
			rp.sizeLo = min(rp.sizeLo, rp.sizeHi)
		}
	}
	if p.hasLevel {
		rp.level = uniform(settings, p.level[0], p.level[1])
	}
	if p.hasCh {
		rp.chance = uniform(settings, p.chance[0], p.chance[1])
	}
	return rp
}

func (rp runParams) describe() []string {
	var out []string
	if rp.hasLast {
		out = append(out, "for ~"+short(rp.lastMean))
	}
	if rp.hasSize {
		out = append(out, "size "+short(rp.sizeLo)+" to "+short(rp.sizeHi))
	}
	if rp.hasLevel {
		out = append(out, fmt.Sprintf("level %.3g", rp.level))
	}
	return out
}

func (rp runParams) injection(fault string, r *rand.Rand, on []Target) *Injection {
	return &Injection{fault: fault, r: r, rp: rp, on: on}
}

// An Injection is one injection in progress: what its action draws its
// randomness and its declared settings from.
type Injection struct {
	fault  string
	r      *rand.Rand
	rp     runParams
	on     []Target
	length time.Duration
	hasLen bool
}

// Rand is the injection's randomness.
func (inj *Injection) Rand() *rand.Rand { return inj.r }

// Size is a size in the declaration's Size range, for this run, under any
// Cap (0 without a Size).
func (inj *Injection) Size() time.Duration {
	if !inj.rp.hasSize {
		return 0
	}
	return logUniform(inj.r, inj.rp.sizeLo, inj.rp.sizeHi)
}

// Level is the declaration's Level for this run (0 without one).
func (inj *Injection) Level() float64 { return inj.rp.level }

// For is an Undo that runs do when the injection ends: after a length
// drawn once per injection around the run's Lasting mean (every call in
// one injection gets the same length).
func (inj *Injection) For(do func()) Undo {
	if !inj.hasLen {
		inj.length, inj.hasLen = exp(inj.r, inj.rp.lastMean), true
	}
	return Undo{After: inj.length, Do: do}
}

// Report hands v to the test (Harness.OnCorrupt, for a device.Corruption),
// through the first target that is a Reporter.
func (inj *Injection) Report(v any) {
	for _, t := range inj.on {
		if rep, ok := t.(Reporter); ok {
			rep.Report(inj.fault, v)
			return
		}
	}
}

// Settable is a Fault whose settings can be overridden by Param (what
// Mix.Set and Cap use).
type Settable interface {
	Fault
	With(p ...Param) Fault
}

// ---- scheduled ----

// ScheduledFault is a fault the runner injects from outside (Scheduled).
type ScheduledFault struct {
	name  string
	p     params
	where func(r *rand.Rand) chooser
	act   func(t Target, inj *Injection) Undo
}

type chooser interface {
	Choose(sys System, r *rand.Rand) []Target
	describe() string
}

// Scheduled declares a scheduled fault: when it fires, what it picks, and
// what it does to each target. act runs once per target, all with one
// Injection; the injection ends when the last of their Undos would.
func Scheduled[T Target](name string, when Schedule, where Chooser[T], act func(t T, inj *Injection) Undo, opts ...Param) *ScheduledFault {
	s := when
	f := &ScheduledFault{name: name, p: params{sched: &s}.with(opts),
		where: func(settings *rand.Rand) chooser { return where.ForRun(settings) },
		act:   func(t Target, inj *Injection) Undo { return act(t.(T), inj) }}
	return f
}

func (f *ScheduledFault) Name() string { return f.name }

// With is f with p overriding its settings.
func (f *ScheduledFault) With(p ...Param) Fault {
	g := *f
	g.p = f.p.with(p)
	return &g
}

func (f *ScheduledFault) ForRun(settings *rand.Rand, run Run) Injector {
	if f.p.offRun(settings) {
		return nil
	}
	sched := f.p.sched.forRun(settings, run)
	rp := f.p.forRun(settings)
	in := &scheduledRun{f: f, sched: sched, rp: rp, where: f.where(settings)}
	if sched.kind == schedAtBoot || sched.kind == schedAfter {
		return &triggeredRun{in}
	}
	return in
}

type scheduledRun struct {
	f     *ScheduledFault
	sched *Schedule
	rp    runParams
	where chooser
}

func (s *scheduledRun) Wait(r *rand.Rand) (time.Duration, bool) { return s.sched.next(r) }
func (s *scheduledRun) Choose(sys System, r *rand.Rand) []Target {
	return s.where.Choose(sys, r)
}

func (s *scheduledRun) Inject(on []Target, r *rand.Rand) Undo {
	inj := s.rp.injection(s.f.name, r, on)
	var undos []Undo
	for _, t := range on {
		if u := s.f.act(t, inj); u.Do != nil || u.Next != nil {
			undos = append(undos, u)
		}
	}
	return joinUndos(undos)
}

func (s *scheduledRun) Summary() string {
	parts := append([]string{s.sched.describe()}, s.rp.describe()...)
	return strings.Join(append(parts, s.where.describe()), ", ")
}

type triggeredRun struct{ *scheduledRun }

func (t *triggeredRun) Trigger() Event {
	return Event{Boot: t.sched.kind == schedAtBoot, Marker: t.sched.marker}
}

// joinUndos ends several Undos together, when the last would.
func joinUndos(us []Undo) Undo {
	switch len(us) {
	case 0:
		return Undo{}
	case 1:
		return us[0]
	}
	var after time.Duration
	for _, u := range us {
		after = max(after, u.After)
	}
	return Undo{After: after, Do: func() {
		for _, u := range us {
			if u.Do != nil {
				u.Do()
			}
		}
	}, Next: func() Undo {
		var next []Undo
		for _, u := range us {
			if u.Next != nil {
				next = append(next, u.Next())
			}
		}
		return joinUndos(next)
	}}
}

// ---- per call ----

// CallFault is a fault a component asks about inside its own operations
// (PerCall).
type CallFault struct {
	name string
	p    params
}

// PerCall declares a per-call fault: a component asks env.Happens(f)
// inside its own call, which is true at a rate drawn per run from chance
// (when the fault is on and the fault phase runs). Size and Level params
// are for the component (CallInjector.Injection).
func PerCall(name string, chance Param, opts ...Param) *CallFault {
	return &CallFault{name: name, p: params{}.with(append([]Param{chance}, opts...))}
}

func (f *CallFault) Name() string { return f.name }

func (f *CallFault) With(p ...Param) Fault {
	g := *f
	g.p = f.p.with(p)
	return &g
}

func (f *CallFault) ForRun(settings *rand.Rand, run Run) Injector {
	if f.p.offRun(settings) {
		return nil
	}
	return &callRun{name: f.name, rp: f.p.forRun(settings)}
}

// CallInjector is a per-call or property fault's Injector: never waits,
// and gives the runner the rate it decides calls at.
type CallInjector interface {
	Injector
	// Rate is the run's chance: a call's (PerCall), a target's (Property).
	Rate() float64
	// Injection is an Injection from r with the run's settings (Size,
	// Level) for a component to use.
	Injection(r *rand.Rand) *Injection
}

type callRun struct {
	name string
	rp   runParams
}

func (c *callRun) Wait(*rand.Rand) (time.Duration, bool) { return 0, false }
func (c *callRun) Choose(System, *rand.Rand) []Target    { return nil }
func (c *callRun) Inject([]Target, *rand.Rand) Undo      { return Undo{} }
func (c *callRun) Rate() float64                         { return c.rp.chance }
func (c *callRun) Injection(r *rand.Rand) *Injection     { return c.rp.injection(c.name, r, nil) }
func (c *callRun) Summary() string {
	return strings.Join(append([]string{"rate " + percent(c.rp.chance)}, c.rp.describe()...), ", ")
}

// ---- property ----

// PropertyFault holds for some targets for the whole run (Property).
type PropertyFault struct {
	name string
	p    params
}

// Property declares a property: a component asks env.Has(f, key) once per
// target (a link, a disk); it holds for a share of keys drawn per run
// from share, fixed for the run, recovery included. Size and Level are
// the property's strength (env.Has returns its Injection).
func Property(name string, share Param, opts ...Param) *PropertyFault {
	return &PropertyFault{name: name, p: params{}.with(append([]Param{share}, opts...))}
}

func (f *PropertyFault) Name() string { return f.name }

func (f *PropertyFault) With(p ...Param) Fault {
	g := *f
	g.p = f.p.with(p)
	return &g
}

func (f *PropertyFault) ForRun(settings *rand.Rand, run Run) Injector {
	if f.p.offRun(settings) {
		return nil
	}
	return &propRun{callRun{name: f.name, rp: f.p.forRun(settings)}}
}

type propRun struct{ callRun }

func (p *propRun) Summary() string {
	return strings.Join(append([]string{percent(p.rp.chance) + " of targets"}, p.rp.describe()...), ", ")
}

// ---- formatting ----

func short(d time.Duration) string {
	switch {
	case d >= time.Second:
		return fmt.Sprintf("%.3gs", d.Seconds())
	case d >= time.Millisecond:
		return fmt.Sprintf("%.3gms", float64(d)/float64(time.Millisecond))
	default:
		return d.String()
	}
}

func percent(p float64) string { return fmt.Sprintf("%.3g%%", 100*p) }
