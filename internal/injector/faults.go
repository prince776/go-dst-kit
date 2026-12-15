package injector

// Faults are one run's faults: the Mix resolved against the catalog, each
// fault configured for the run (ForRun, from its own settings stream),
// and the per-call and property faults' run settings, precomputed so that
// a device's Happens is a map lookup and one draw.

import (
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/mixhook"
	"github.com/prince776/go-dst-kit/internal/sched"
	"slices"
)

// Faults is one run's faults.
type Faults struct {
	// Active is whether faults may fire now (the fault phase).
	Active bool
	// Entries are every enabled fault, in catalog order, with its run's
	// Injector (nil: the swarm turned it off).
	Entries []Entry
	// Resolved is the Mix's resolution (for its Unmatched and Problems).
	Resolved mixhook.Resolved
	// GroupOff is what each group turned off this run.
	GroupOff []GroupOff
	// Fire is told of each per-call firing that isn't dropped (coverage).
	// nil: nothing is told.
	Fire func(c *Call)
	// DropCalls are the call faults to leave out, by number (Path's
	// "~cN"): Fired numbers every firing, dropped or not.
	DropCalls map[int]bool
	// Numbered is told of each firing with its number, the component it
	// fired in and whether it is dropped (the log, the call fault log).
	// nil: nothing is told.
	Numbered func(n int, c *Call, on string, dropped bool)

	calls map[string]*Call
	props map[string]*Prop
	fired int // the call faults fired so far, dropped included
}

// Entry is one enabled fault and its run.
type Entry struct {
	Fault fault.Fault
	Inj   fault.Injector
}

// Call is a per-call fault's run: its rate.
type Call struct {
	Name   string
	Marker string // "fault: NAME"
	// AvoidsSpared: off on spared hosts' devices (fault.AvoidsSpared).
	AvoidsSpared bool
	Rate         float64
	Inj          fault.CallInjector
}

// Prop is a property's run: its share.
type Prop struct {
	Name  string
	Share float64
	Inj   fault.CallInjector
}

// New resolves mix against catalog and configures each fault for the
// run, from the stream ConfigRand("fault/NAME"); then the groups (the
// catalog's, and the Mix's own) turn members off, each from the stream
// ConfigRand("group/NAME").
func NewFaults(s *sched.Scheduler, mix fault.Mix, catalog []fault.Fault, groups []fault.FaultGroup, run fault.Run) *Faults {
	cat := make([]any, len(catalog))
	for i, f := range catalog {
		cat[i] = f
	}
	r := &Faults{Resolved: mixhook.Resolve(mix, cat), calls: map[string]*Call{}, props: map[string]*Prop{}}
	for _, f := range r.Resolved.On {
		f := f.(fault.Fault)
		inj := f.ForRun(s.ConfigRand("fault/"+f.Name()), run)
		r.Entries = append(r.Entries, Entry{Fault: f, Inj: inj})
	}
	own := make([]fault.FaultGroup, len(r.Resolved.Groups))
	for i, g := range r.Resolved.Groups {
		own[i] = g.(fault.FaultGroup)
	}
	for _, g := range append(slices.Clone(groups), own...) {
		off := g.Off(s.ConfigRand("group/"+g.Name()), func(name string) bool { return r.On(name) != nil })
		for i := range r.Entries {
			if slices.Contains(off, r.Entries[i].Fault.Name()) {
				r.Entries[i].Inj = nil
			}
		}
		if len(off) > 0 {
			r.GroupOff = append(r.GroupOff, GroupOff{Group: g.Name(), Off: off})
		}
	}
	for _, e := range r.Entries {
		f, inj := e.Fault, e.Inj
		// By the injector, through any wrapper, not by the Fault's type: a
		// wrapped property is still one ([property-by-injector]).
		if pi, ok := fault.Capability[fault.PropertyInjector](inj); ok {
			r.props[f.Name()] = &Prop{Name: f.Name(), Share: pi.Rate(), Inj: pi}
			continue
		}
		if ci, ok := fault.Capability[fault.CallInjector](inj); ok {
			r.calls[f.Name()] = &Call{Name: f.Name(), Marker: "fault: " + f.Name(), Rate: ci.Rate(), Inj: ci, AvoidsSpared: ci.AvoidsSpared()}
		}
	}
	return r
}

// GroupOff is the members a group turned off in the run.
type GroupOff struct {
	Group string
	Off   []string
}

// Call is the per-call fault's run, nil if it is off.
func (r *Faults) Call(name string) *Call {
	if r == nil {
		return nil
	}
	return r.calls[name]
}

// Prop is the property's run, nil if it is off.
func (r *Faults) Prop(name string) *Prop {
	if r == nil {
		return nil
	}
	return r.props[name]
}

// On is the enabled fault's run Injector (nil: off this run, or not
// enabled).
func (r *Faults) On(name string) fault.Injector {
	if r == nil {
		return nil
	}
	for _, e := range r.Entries {
		if e.Fault.Name() == name {
			return e.Inj
		}
	}
	return nil
}

// StepsClocks reports whether a fault on this run may step clocks
// (fault.ClockStepper).
func (r *Faults) StepsClocks() bool {
	for _, e := range r.Entries {
		if cs, ok := fault.Capability[fault.ClockStepper](e.Inj); ok && cs.StepsClocks() {
			return true
		}
	}
	return false
}

// Fired numbers a per-call firing in component on (a call fault: its own
// sequence, from 1, in firing order, apart from the scheduled fault
// events), tells Numbered, and reports whether DropCalls drops it; one
// not dropped Fire is told of. The firing's draw is the caller's, made
// before: dropping changes nothing drawn up to it.
func (r *Faults) Fired(c *Call, on string) (dropped bool) {
	r.fired++
	dropped = r.DropCalls[r.fired]
	if r.Numbered != nil {
		r.Numbered(r.fired, c, on, dropped)
	}
	if !dropped && r.Fire != nil {
		r.Fire(c)
	}
	return dropped
}

// Count is how many call faults have fired: right after Fired, the
// firing's own number.
func (r *Faults) Count() int { return r.fired }

// Exactly is m with the fault name enabled at exactly chance in every
// run (the swarm never turns it off), and p's settings: for a device's
// own tests.
func Exactly(m fault.Mix, name string, chance float64, p ...fault.Param) fault.Mix {
	return m.Enable(name).Set(name, append([]fault.Param{fault.Chance(chance, chance), fault.OffShare(0)}, p...)...)
}
