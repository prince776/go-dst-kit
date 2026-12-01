package fault_test

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/fault"
)

// wrapper is a test's own Injector wrapping another, as faults' link.cut
// does: embedding hides the wrapped one's optional interfaces.
type wrapper struct{ fault.Injector }

func (w wrapper) Unwrap() fault.Injector { return w.Injector }

type hidden struct{ fault.Injector } // a wrapper without Unwrap

func onHost(name string, when fault.Schedule, opts ...fault.Param) fault.Fault {
	return fault.Scheduled(name, when, fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo { return fault.Undo{} },
		append([]fault.Param{fault.OffShare(0)}, opts...)...)
}

func on(f fault.Fault) fault.Fault { return f.(fault.Settable).With(fault.OffShare(0)) }

// Verifies: [capability-walk]
// Fails if: Capability misses an interface on the Injector itself or
// behind an Unwrap (or finds one behind a wrapper without Unwrap); a
// Together with an AtBoot or After schedule isn't Triggered by that
// event, or one with Every is; a Then whose first part is AtBoot isn't
// Triggered; or a Together, Then or Either with a part that StepsClocks
// isn't a ClockStepper that says so (or one without such a part says it
// steps clocks).
func TestCapabilityWalk(t *testing.T) {
	boot := onHost("boot", fault.AtBoot()).ForRun(settings(1), fault.Run{})
	if _, ok := fault.Capability[fault.Triggered](boot); !ok {
		t.Fatal("an AtBoot fault's own Injector isn't Triggered through Capability")
	}
	if tr, ok := fault.Capability[fault.Triggered](wrapper{wrapper{boot}}); !ok || !tr.Trigger().Boot {
		t.Fatal("Capability doesn't find Triggered two Unwraps down")
	}
	if _, ok := fault.Capability[fault.Triggered](hidden{boot}); ok {
		t.Fatal("Capability found Triggered behind a wrapper without Unwrap")
	}

	trig := func(f fault.Fault) (fault.Event, bool) {
		in := f.ForRun(settings(1), fault.Run{FaultPhase: time.Minute})
		if in == nil {
			t.Fatalf("%s: off with OffShare(0)", f.Name())
		}
		tr, ok := fault.Capability[fault.Triggered](in)
		if !ok {
			return fault.Event{}, false
		}
		return tr.Trigger(), true
	}
	every := fault.Every(time.Second, time.Second)
	if ev, ok := trig(on(fault.Together("tb", fault.AtBoot(), onHost("p", every)))); !ok || !ev.Boot {
		t.Fatalf("Together(AtBoot): triggered %v by %+v", ok, ev)
	}
	if ev, ok := trig(on(fault.Together("ta", fault.After("m"), onHost("p", every)))); !ok || ev.Marker != "m" {
		t.Fatalf("Together(After(m)): triggered %v by %+v", ok, ev)
	}
	if _, ok := trig(on(fault.Together("te", every, onHost("p", every)))); ok {
		t.Fatal("Together(Every) is Triggered")
	}
	if ev, ok := trig(fault.Then("th", onHost("first", fault.AtBoot()), time.Second, onHost("second", every))); !ok || !ev.Boot {
		t.Fatalf("Then(first AtBoot): triggered %v by %+v", ok, ev)
	}
	if _, ok := trig(fault.Then("th2", onHost("first", every), time.Second, onHost("second", fault.AtBoot()))); ok {
		t.Fatal("Then(first Every) is Triggered by its second part")
	}

	steps := func(f fault.Fault) bool {
		in := f.ForRun(settings(1), fault.Run{FaultPhase: time.Minute})
		cs, ok := fault.Capability[fault.ClockStepper](in)
		return ok && cs.StepsClocks()
	}
	stepper := onHost("step", every, fault.StepsClocks())
	plain := onHost("plain", every)
	for _, c := range []struct {
		f    fault.Fault
		want bool
	}{
		{on(fault.Together("t1", every, plain, stepper)), true},
		{on(fault.Together("t2", every, plain)), false},
		{fault.Then("h1", plain, time.Second, stepper), true},
		{fault.Then("h2", stepper, time.Second, plain), true},
		{fault.Then("h3", plain, time.Second, plain), false},
		{on(fault.Either("e1", every, fault.Level(0.5, 0.5), plain, stepper)), true},
		{on(fault.Either("e2", every, fault.Level(0.5, 0.5), plain, plain)), false},
	} {
		if got := steps(c.f); got != c.want {
			t.Errorf("%s steps clocks: %v, want %v", c.f.Name(), got, c.want)
		}
	}
}

// Verifies: [property-by-injector]
// Fails if: a Property's Injector, or one wrapping it, isn't a
// PropertyInjector through Capability, or a PerCall's is.
func TestPropertyByInjector(t *testing.T) {
	prop := fault.Property("p", fault.Chance(1, 1), fault.OffShare(0)).ForRun(settings(1), fault.Run{})
	call := fault.PerCall("c", fault.Chance(1, 1), fault.OffShare(0)).ForRun(settings(1), fault.Run{})
	if _, ok := fault.Capability[fault.PropertyInjector](wrapper{prop}); !ok {
		t.Fatal("a wrapped property's Injector isn't a PropertyInjector")
	}
	if _, ok := fault.Capability[fault.PropertyInjector](call); ok {
		t.Fatal("a per-call fault's Injector is a PropertyInjector")
	}
	if _, ok := fault.Capability[fault.CallInjector](call); !ok {
		t.Fatal("a per-call fault's Injector isn't a CallInjector")
	}
}

// Verifies: [either-spread]
// Fails if: an Either whose shared Size is drawn UpTo gives its parts'
// injections one fixed size (the spread lost), or a size outside [lo,
// the shared run value] in either part.
func TestEitherSpread(t *testing.T) {
	sys := newSystem("a", "b")
	var sizes [2][]time.Duration
	part := func(i int) fault.Fault {
		return fault.Scheduled([]string{"pa", "pb"}[i], fault.Every(time.Hour, time.Hour), fault.AnyHost(), func(h fault.Host, inj *fault.Injection) fault.Undo {
			sizes[i] = append(sizes[i], inj.Size())
			return fault.Undo{}
		}, fault.OffShare(0))
	}
	lo, hi := time.Millisecond, time.Second
	e := on(fault.Either("e", fault.Every(time.Second, time.Second), fault.Level(0.5, 0.5), part(0), part(1),
		fault.Size(lo, hi).PerEvent(fault.UpTo())))
	inj := e.ForRun(settings(5), fault.Run{})
	run := inj.(fault.SettingsReporter).Settings().Size
	r := rand.New(rand.NewPCG(9, 9))
	for range 400 {
		inj.Inject(inj.Choose(sys, r), r)
	}
	for i, ss := range sizes {
		if len(ss) < 50 {
			t.Fatalf("part %d injected %d times", i, len(ss))
		}
		distinct := map[time.Duration]bool{}
		for _, s := range ss {
			if s < lo || s > run {
				t.Fatalf("part %d: size %v outside [%v, %v]", i, s, lo, run)
			}
			distinct[s] = true
		}
		if len(distinct) < 10 {
			t.Fatalf("part %d: %d distinct sizes in %d injections: UpTo()'s spread lost (run's value %v)", i, len(distinct), len(ss), run)
		}
	}
}
