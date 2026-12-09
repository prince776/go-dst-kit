package fault

// Unwrapper is an Injector that wraps another, changing some of what it
// does (faults' link.cut narrows its cuts to one way): the runner finds
// the wrapped Injector's optional interfaces (Triggered, ClockStepper,
// SettingsReporter, CallInjector, PropertyInjector) through Unwrap, as
// dst.As finds a device's capabilities. A wrapper that embeds an
// Injector hides those interfaces otherwise.
type Unwrapper interface {
	Unwrap() Injector
}

// Capability returns the first T along inj's Unwrap chain: inj itself if
// it is a T, else what it wraps ([capability-walk]).
func Capability[T any](inj Injector) (T, bool) {
	for i := 0; inj != nil && i < 32; i++ {
		if t, ok := inj.(T); ok {
			return t, true
		}
		u, ok := inj.(Unwrapper)
		if !ok {
			break
		}
		inj = u.Unwrap()
	}
	var zero T
	return zero, false
}

// stepsClocks reports whether any of injs may step clocks.
func stepsClocks(injs ...Injector) bool {
	for _, in := range injs {
		if cs, ok := Capability[ClockStepper](in); ok && cs.StepsClocks() {
			return true
		}
	}
	return false
}

// ParamReporter is a Settable that can't apply every Param (a property
// has no schedule; host.mass-restart draws its own timing): resolving
// the Mix reports each Param it Ignores as a problem, which fails the
// run, rather than leave the Set silently without effect
// ([set-off-override]).
type ParamReporter interface {
	Ignores(p Param) bool
}

// ParamKind names what p sets: "schedule", "lasting", "size", "level",
// "chance", "offshare", "cap", "avoids-spared" or "steps-clocks".
func ParamKind(p Param) string {
	var q params
	p.apply(&q)
	switch {
	case q.sched != nil:
		return "schedule"
	case q.hasLast:
		return "lasting"
	case q.hasSize:
		return "size"
	case q.hasLevel:
		return "level"
	case q.hasCh:
		return "chance"
	case q.hasOff:
		return "offshare"
	case q.capMax > 0:
		return "cap"
	case q.avoidSpared:
		return "avoids-spared"
	case q.stepsClocks:
		return "steps-clocks"
	}
	return ""
}
