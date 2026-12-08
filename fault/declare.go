package fault

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
)

// A Param is one of a declaration's settings, or an override of it (Set):
// a Schedule, a Range (Lasting, Size), Level, Chance or OffShare.
type Param interface{ apply(p *params) }

type params struct {
	sched            *Schedule
	lasting, size    Range
	hasLast, hasSize bool
	level, chance    [2]float64
	levelEnds        float64 // the share of runs at each end of level (LevelRange.Ends)
	hasLevel, hasCh  bool
	off              float64
	hasOff           bool
	capMax           time.Duration // 0: no cap
	avoidSpared      bool
	stepsClocks      bool
}

type paramFunc func(p *params)

func (f paramFunc) apply(p *params) { f(p) }

// A Range is a duration a declaration draws in two steps, both visible
// where it is declared: a value per run in [lo, hi] (LogUniform by
// default, or Uniform), then each injection's around it (PerEvent). It is
// a Param: Lasting and Size make one.
type Range struct {
	lo, hi  time.Duration
	uniform bool
	per     Spread
	size    bool // Size's (else Lasting's)
	// pinned fixes the run's value (Either's shared draw), keeping lo and
	// hi for each injection's spread.
	pinned    bool
	pinnedRun time.Duration
}

// Uniform draws the run's value uniformly in [lo, hi].
func (r Range) Uniform() Range { r.uniform = true; return r }

// LogUniform draws the run's value log-uniformly in [lo, hi] (the
// default): short values as likely as long ones, decade by decade.
func (r Range) LogUniform() Range { r.uniform = false; return r }

// PerEvent is how each injection's value is drawn from the run's.
func (r Range) PerEvent(s Spread) Range { r.per = s; return r }

func (r Range) apply(p *params) {
	if r.size {
		p.size, p.hasSize = r, true
	} else {
		p.lasting, p.hasLast = r, true
	}
}

// run draws the run's value.
func (r Range) run(settings *rand.Rand) time.Duration {
	if r.pinned {
		return r.pinnedRun
	}
	if r.uniform {
		return time.Duration(uniform(settings, float64(r.lo), float64(r.hi)))
	}
	return logUniform(settings, r.lo, r.hi)
}

// event draws one injection's value from the run's (v), under max (0:
// none).
func (r Range) event(rng *rand.Rand, v, max time.Duration) time.Duration {
	var d time.Duration
	switch r.per.kind {
	case spreadExp:
		d = exp(rng, v)
	case spreadFixed:
		d = v
	case spreadAround:
		d = time.Duration(float64(v) * uniform(rng, r.per.a, r.per.b))
	case spreadUpTo:
		d = logUniform(rng, r.lo, v)
	}
	if max > 0 {
		d = min(d, max)
	}
	return d
}

func (r Range) describe(v time.Duration) string {
	how := map[spreadKind]string{spreadExp: "~", spreadFixed: "", spreadAround: "~", spreadUpTo: "up to "}[r.per.kind]
	return how + short(v)
}

// A Spread is how an injection's value is drawn from its run's.
type Spread struct {
	kind spreadKind
	a, b float64
}

type spreadKind int

const (
	spreadExp spreadKind = iota
	spreadFixed
	spreadAround
	spreadUpTo
)

// Exponential is exponential around the run's value, its mean (Lasting's
// default).
func Exponential() Spread { return Spread{kind: spreadExp} }

// Fixed is the run's value itself, every time.
func Fixed() Spread { return Spread{kind: spreadFixed} }

// UpTo is log-uniform from the range's lo up to the run's value, its
// maximum (Size's default).
func UpTo() Spread { return Spread{kind: spreadUpTo} }

// Around is the run's value times a factor drawn uniformly in [a, b]
// (Around(0.5, 1.5): half to one and a half times it).
func Around(a, b float64) Spread {
	if !(0 <= a && a <= b) {
		panic(fmt.Sprintf("fault.Around(%v, %v): want 0 <= a <= b", a, b))
	}
	return Spread{kind: spreadAround, a: a, b: b}
}

// Lasting is how long an injection lasts (Injection.For): a mean drawn per
// run in [lo, hi] (log-uniformly unless .Uniform()), each injection's
// length exponential around it (unless .PerEvent).
func Lasting(lo, hi time.Duration) Range {
	checkRange("Lasting", lo, hi)
	return Range{lo: lo, hi: hi, per: Exponential()}
}

// checkRange panics unless 0 <= lo <= hi ([params-checked]).
func checkRange(name string, lo, hi time.Duration) {
	if lo < 0 || hi < lo {
		panic(fmt.Sprintf("fault.%s(%v, %v): want 0 <= lo <= hi", name, lo, hi))
	}
}

// checkShare panics unless 0 <= lo <= hi <= 1 ([params-checked]).
func checkShare(name string, lo, hi float64) {
	if !(0 <= lo && lo <= hi && hi <= 1) {
		panic(fmt.Sprintf("fault.%s(%v, %v): want 0 <= lo <= hi <= 1", name, lo, hi))
	}
}

// Size is how strong an injection is (Injection.Size): a per-run maximum
// drawn in [lo, hi] (log-uniformly unless .Uniform()), each injection's
// size log-uniform in [lo, that maximum] (unless .PerEvent); Cap bounds
// it.
func Size(lo, hi time.Duration) Range {
	checkRange("Size", lo, hi)
	return Range{lo: lo, hi: hi, per: UpTo(), size: true}
}

// Level is a ratio fixed for the run (Injection.Level), drawn uniformly in
// [lo, hi]: a lossy link's loss, a slow disk's factor. Ends makes a share
// of runs take either end exactly.
func Level(lo, hi float64) LevelRange {
	if !(lo <= hi) {
		panic(fmt.Sprintf("fault.Level(%v, %v): want lo <= hi", lo, hi))
	}
	return LevelRange{lo: lo, hi: hi}
}

// A LevelRange is Level's draw: uniform in [lo, hi], or, with Ends, at
// either end in a share of runs. It is a Param.
type LevelRange struct {
	lo, hi, ends float64
}

// Ends makes share of the runs take lo exactly and share of them hi, the
// rest uniform in between: Level(0, 1).Ends(0.25), a mix of two kinds
// where a quarter of runs have only the one, a quarter only the other
// (Either's share).
func (l LevelRange) Ends(share float64) LevelRange {
	if !(0 <= share && share <= 0.5) {
		panic(fmt.Sprintf("fault.LevelRange.Ends(%v): want a share in [0, 0.5]", share))
	}
	l.ends = share
	return l
}

func (l LevelRange) apply(p *params) {
	p.level, p.levelEnds, p.hasLevel = [2]float64{l.lo, l.hi}, l.ends, true
}

// draw is a run's level: only an Ends draws the extra value, so a plain
// Level's settings stream is what it was.
func (l LevelRange) draw(settings *rand.Rand) float64 {
	if l.ends > 0 {
		switch x := settings.Float64(); {
		case x < l.ends:
			return l.hi
		case x < 2*l.ends:
			return l.lo
		}
	}
	return uniform(settings, l.lo, l.hi)
}

// Chance is a per-call fault's rate, or a property's (or Some's) share of
// targets, or a scheduled fault's share of its turns that inject (a share
// of boots, for AtBoot), drawn per run uniformly in [lo, hi].
func Chance(lo, hi float64) Param {
	checkShare("Chance", lo, hi)
	return paramFunc(func(p *params) { p.chance, p.hasCh = [2]float64{lo, hi}, true })
}

// OffShare is the share of runs the swarm turns the fault off in (default
// a third; 0 keeps it on in every run it is enabled in).
func OffShare(share float64) Param {
	checkShare("OffShare", share, share)
	return paramFunc(func(p *params) { p.off, p.hasOff = share, true })
}

// AvoidsSpared keeps a per-call fault off a spared host's devices
// (Host.Spared, dsttest.NeverCrash()): an error or a power loss a device
// would inject in its own calls. A fault without it (a torn write at a
// crash) still applies there.
func AvoidsSpared() Param { return paramFunc(func(p *params) { p.avoidSpared = true }) }

// StepsClocks says a scheduled fault may step hosts' clocks (Clock.Step):
// in a run it is on, every host's times carry their era, so that Since,
// Until and deadlines stay on the local clock across a step
// (ClockStepper).
func StepsClocks() Param { return paramFunc(func(p *params) { p.stepsClocks = true }) }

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
	lastRun, sizeRun time.Duration // the run's values of Lasting and Size
	level, chance    float64
	params
}

func (p params) forRun(settings *rand.Rand) runParams {
	rp := runParams{params: p}
	if p.hasLast {
		rp.lastRun = p.lasting.run(settings)
	}
	if p.hasSize {
		rp.sizeRun = p.size.run(settings)
		if p.capMax > 0 {
			rp.sizeRun = min(rp.sizeRun, p.capMax)
		}
	}
	if p.hasLevel {
		rp.level = LevelRange{p.level[0], p.level[1], p.levelEnds}.draw(settings)
	}
	if p.hasCh {
		rp.chance = uniform(settings, p.chance[0], p.chance[1])
	}
	return rp
}

func (rp runParams) describe() []string {
	var out []string
	if rp.hasLast {
		out = append(out, "for "+rp.lasting.describe(rp.lastRun))
	}
	if rp.hasSize {
		out = append(out, "size "+rp.size.describe(rp.sizeRun))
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
	return inj.rp.size.event(inj.r, inj.rp.sizeRun, inj.rp.capMax)
}

// Level is the declaration's Level for this run (0 without one).
func (inj *Injection) Level() float64 { return inj.rp.level }

// For is an Undo that runs do when the injection ends: after a length
// drawn once per injection around the run's Lasting mean (every call in
// one injection gets the same length).
func (inj *Injection) For(do func()) Undo {
	if !inj.hasLen {
		inj.length, inj.hasLen = inj.rp.lasting.event(inj.r, inj.rp.lastRun, 0), true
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

// Skip reports that the injection does nothing this time, and why
// ("already failing", "nothing to corrupt"): the runner treats it as a
// built-in fault's refusal (a limit's, a crash of a host already down).
// It logs "skipped (reason)", records no fault event in the FaultLog and
// counts no marker; the turn keeps its number, so Path.Drop's numbering
// stays the same. Return a zero Undo with it. An action that also acted
// on a target through the runner (powered a host off, cut a link) isn't
// skipped: what it did stands ([skip-is-a-refusal]).
func (inj *Injection) Skip(reason string) {
	for _, t := range inj.on {
		if s, ok := t.(Skipper); ok {
			s.Skip(inj.fault, reason)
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
	if s.rp.hasCh && r.Float64() >= s.rp.chance {
		return nil // this turn passes (Chance: the share of turns that inject)
	}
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

func (s *scheduledRun) StepsClocks() bool { return s.rp.stepsClocks }

func (s *scheduledRun) Settings() RunSettings {
	return RunSettings{Every: s.sched.mean, Lasting: s.rp.lastRun, Size: s.rp.sizeRun, Level: s.rp.level}
}

func (s *scheduledRun) Summary() string {
	parts := append([]string{s.sched.describe()}, s.rp.describe()...)
	return strings.Join(append(parts, s.where.describe()), ", ")
}

type triggeredRun struct{ *scheduledRun }

func (t *triggeredRun) Trigger() Event {
	return Event{Boot: t.sched.kind == schedAtBoot, Marker: t.sched.marker}
}

// Join is one Undo for several, ending when the last would: each's Do runs
// then, and each's Next is followed. An action that acts on several
// targets (every process of a host) returns Join of their Undos.
func Join(us ...Undo) Undo { return joinUndos(us) }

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

// Ignores: a per-call fault is asked inside a call; it has no schedule
// and no length.
func (f *CallFault) Ignores(p Param) bool {
	switch ParamKind(p) {
	case "schedule", "lasting":
		return true
	}
	return false
}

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
	// AvoidsSpared is whether the fault stays off spared hosts' devices
	// (the AvoidsSpared Param).
	AvoidsSpared() bool
}

// PropertyInjector is a CallInjector of a property (Property): it holds
// for a share of targets for the whole run, rather than per call. The
// runner tells the two apart by this, through Capability, so a wrapper of
// a property is still one ([property-by-injector]).
type PropertyInjector interface {
	CallInjector
	Property()
}

type callRun struct {
	name string
	rp   runParams
}

func (c *callRun) Wait(*rand.Rand) (time.Duration, bool) { return 0, false }
func (c *callRun) Choose(System, *rand.Rand) []Target    { return nil }
func (c *callRun) Inject([]Target, *rand.Rand) Undo      { return Undo{} }
func (c *callRun) AvoidsSpared() bool                    { return c.rp.avoidSpared }
func (c *callRun) Rate() float64                         { return c.rp.chance }
func (c *callRun) Settings() RunSettings {
	return RunSettings{Size: c.rp.sizeRun, Level: c.rp.level, Rate: c.rp.chance}
}
func (c *callRun) Injection(r *rand.Rand) *Injection { return c.rp.injection(c.name, r, nil) }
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

// Ignores: a property holds for the whole run; it has no schedule and no
// length (its Chance is its share of targets).
func (f *PropertyFault) Ignores(p Param) bool {
	switch ParamKind(p) {
	case "schedule", "lasting":
		return true
	}
	return false
}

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

func (p *propRun) Property() {}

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
