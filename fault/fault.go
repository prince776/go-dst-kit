// Package fault is how a simulation's faults are declared: what happens,
// when, and to what. The runner (dsttest) knows only the Fault and
// Injector interfaces below; the built-in faults (package faults) are
// declared with nothing but this package's exported API, as a test's own
// faults are.
//
// A fault is one of four kinds:
//
//   - scheduled (Scheduled): the runner injects it from outside, at times
//     its Schedule draws, on targets its Chooser picks (a power loss, a
//     partition, a clock step);
//   - per call (PerCall): a component asks, inside one of its own
//     operations, whether it happens now (env.Happens: an EIO on fsync, a
//     reset segment);
//   - a consequence: a per-call fault asked inside a scheduled one's
//     effect (a torn write when the power goes);
//   - a property (Property): holds for some targets for the whole run (a
//     slow link, a slow disk), asked once per target (env.Has).
//
// Every fault gets the same plumbing from the runner: the swarm (off on
// some seeds, its settings drawn per seed from its declared ranges), the
// fault phase (it fires only then, and every Undo runs by its end), a
// marker per firing ("fault: NAME"), event numbers (so a shrinker can drop
// firings), strikes (a scheduled fault fired at a fork point), a line in
// the failure report, and a timeline entry.
//
// Verified:
//   - [capability-walk] Capability finds an optional interface on an
//     Injector or along its Unwrap chain; Together and Then keep their
//     parts' and their own capabilities: one with an AtBoot or After
//     schedule (Then: its first part's) is Triggered, and one with a part
//     that steps clocks is a ClockStepper. A Set(AtBoot) on link.cut
//     fires.
//   - [property-by-injector] The runner tells a property from a per-call
//     fault by its Injector (PropertyInjector, through Capability), so a
//     wrapped Property holds.
//   - [either-spread] Either gives both parts the run's shared Lasting
//     and Size, and each injection still spreads as declared (an UpTo
//     Size from its declared lower bound).
//   - [match-patterns] Match: a name matches itself; "a.b" matches its
//     family "a.b.x"; "a.*" matches every name under "a."; "*" matches
//     everything; Points names the fault points alone (not
//     points.latency); nothing else matches.
//   - [mix-resolves] A Mix resolves to the catalog's faults its patterns
//     enable, plus those With adds (replacing a catalog fault of the same
//     name), minus those Off names; Set and Cap apply to the faults they
//     name, and a Set, Off or Cap that names no fault (an Off may name a
//     fault point the Mix enables), or a pattern that matches none, is
//     reported; Off(Points) turns every point off.
//   - [swarm-off-share] A declared fault is off (ForRun returns nil) on
//     about OffShare of the settings streams (default a third), on for
//     the rest, and its settings are a function of the stream.
//   - [schedules] Every's gaps average a per-run mean drawn in its range;
//     Periodic's are exact; Once fires once, in its window; a Burst turns
//     each turn into n injections within its window; AtBoot and After are
//     Triggered and never Wait.
//   - [choosers] AnyHost picks up, unlost hosts and no services; Hosts,
//     Labeled, Where and Devices filter; All picks every match; Some keeps
//     a subset fixed for a run (a function of the target's name and the
//     run's settings); Split cuts every link across a split of the hosts,
//     both ways, and SplitOneWay one way.
//   - [injection-ranges] An Injection's Size stays within its declared
//     range and under a Cap; Level and the Lasting mean are fixed for the
//     run; For draws one length per injection, so a Split's links heal
//     together.
//   - [range-shapes] A Range draws its run's value in [lo, hi],
//     log-uniformly by default (its median near the geometric mean) or
//     uniformly with Uniform (near the arithmetic mean); each injection's
//     value is, by PerEvent, exponential around it (mean the run's
//     value), the run's value itself (Fixed), the run's value times a
//     factor in [a, b] (Around), or log-uniform in [lo, the run's value]
//     (UpTo).
//   - [params-checked] A schedule or parameter that can't mean anything
//     panics where it is written (a declaration, a Set), naming the call
//     and what it wants: Every with hi <= 0, lo < 0 or lo > hi;
//     Periodic with d <= 0; Once with lo < 0 or lo > hi; Burst with
//     n < 1 or within < 0; Lasting or Size with lo < 0 or lo > hi;
//     Level with lo > hi; Ends outside [0, 0.5]; Chance outside
//     0 <= lo <= hi <= 1; OffShare outside [0, 1]; Around with a < 0 or
//     a > b; Cap with max <= 0. Every's per-run mean is at least
//     MinEveryMean, so Every(0, hi) never injects without end. Valid
//     ones are taken as before.
//   - [std-only] Package fault imports only the standard library, plus
//     internal/mixhook (which itself imports nothing): the hook that
//     hands the runner the Mix's resolution. The built-in faults
//     (package faults) and a test's own are declared with nothing the
//     runner doesn't also give everyone.
//   - [compose] Together injects every part at each turn and ends them
//     together; Then injects its second part on the first's targets after
//     its delay, and ends with it.
//   - [scheduled-chance] A scheduled fault with Chance injects on about
//     that share of its turns (of a host's boots, for AtBoot), the rest
//     choosing nothing; one without Chance injects on every turn.
//   - [either-picks] Either's one schedule's turns are its first part in
//     the run's share of them (its Level) and its second in the rest, the
//     parts' own on/off draws unused; a shared Lasting is the one length
//     both parts' injections last; Level(lo, hi).Ends(s) is hi in s of
//     runs, lo in s, and uniform between in the rest.
//   - [group-subset] A group with Subset(share, lo, hi), in about share of
//     runs, keeps k (uniform in [lo, hi]) of its members that are on and
//     turns the rest off, never a member that isn't on; it draws the same
//     whatever is on; a group without Subset turns nothing off.
package fault

import (
	"math"
	"math/rand/v2"
	"time"
)

// A Fault is one kind of failure: "host.power-loss", "clock.step".
type Fault interface {
	// Name is the fault's dotted name, unique in a run.
	Name() string
	// ForRun decides how the fault behaves in one run (whether it is on,
	// how often, how strong), from settings, a stream of the fault's own
	// derived from the run's root seed (kept at a fork). nil leaves the
	// fault off for this run.
	ForRun(settings *rand.Rand, run Run) Injector
}

// Run is what a fault may know about the run it is configured for.
type Run struct {
	// FaultPhase is how long the fault phase lasts, in simulated time.
	FaultPhase time.Duration
}

// An Injector injects one fault during one run.
type Injector interface {
	// Wait is how long until the next injection, from the last one (or
	// from the start of the fault phase); false: no more this run.
	Wait(r *rand.Rand) (time.Duration, bool)
	// Choose is what the next injection would hit: nothing skips it.
	Choose(sys System, r *rand.Rand) []Target
	// Inject does it, and says how and when it ends.
	Inject(on []Target, r *rand.Rand) Undo
	// Summary is this run's settings, for the failure report
	// ("every ~1.2s, for ~480ms").
	Summary() string
}

// RunSettings are a fault's settings in one run, as numbers, for a check
// that models the fault (the chance a probe outlasts a slow host's
// stall): zero where the fault has none.
type RunSettings struct {
	Every   time.Duration // the mean time between injections
	Lasting time.Duration // the mean length of one
	Size    time.Duration // the run's Size (a maximum, or what Around spreads)
	Level   float64       // the run's Level
	Rate    float64       // a per-call fault's chance per call, a property's share of targets
}

// SettingsReporter is an Injector that reports its run's settings as
// numbers (dsttest's Harness.FaultSettings); the declared faults' do.
type SettingsReporter interface {
	Settings() RunSettings
}

// ClockStepper is an Injector that may step hosts' clocks (Clock.Step):
// in a run it is on, the runner tags every host's times by era, which
// a step needs (a Step in a run with none on fails the run). A
// declaration says so with StepsClocks.
type ClockStepper interface {
	StepsClocks() bool
}

// Triggered is an Injector fired by events rather than by Wait: the runner
// calls Choose and Inject just after each Event in the fault phase.
type Triggered interface {
	Injector
	Trigger() Event
}

// Event is what fires a Triggered injector: a host restarting (Boot), or
// a marker being reached (a Sometimes marker called, Harness.Mark, or one
// the runner records).
type Event struct {
	Boot   bool
	Marker string
}

// Undo ends a lasting fault: a healed link, a resumed process. The zero
// Undo means the fault doesn't end. The runner calls Do After the
// injection, or when the fault phase ends, whichever comes first; then,
// if Next is set, it schedules the Undo Next returns the same way.
type Undo struct {
	After time.Duration
	Do    func()
	Next  func() Undo
}

// For is an Undo that runs do after a length drawn log-uniformly in [lo,
// hi].
func For(r *rand.Rand, lo, hi time.Duration, do func()) Undo {
	return Undo{After: logUniform(r, lo, hi), Do: do}
}

// Uniform is a duration drawn uniformly in [lo, hi) (lo may be negative).
func Uniform(r *rand.Rand, lo, hi time.Duration) time.Duration {
	if hi <= lo {
		return lo
	}
	return lo + time.Duration(r.Int64N(int64(hi-lo)))
}

func logUniform(r *rand.Rand, lo, hi time.Duration) time.Duration {
	if lo <= 0 {
		lo = 1
	}
	if hi <= lo {
		return lo
	}
	return time.Duration(float64(lo) * math.Pow(float64(hi)/float64(lo), r.Float64()))
}

func uniform(r *rand.Rand, lo, hi float64) float64 {
	if hi <= lo {
		return lo
	}
	return lo + (hi-lo)*r.Float64()
}

func exp(r *rand.Rand, mean time.Duration) time.Duration {
	return time.Duration(r.ExpFloat64() * float64(mean))
}
