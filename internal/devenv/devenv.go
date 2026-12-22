// Package devenv implements package sim's Env over the scheduler: what
// the simulation gives a component (a disk, the network fabric). simworld
// makes one per component.
//
// It is what makes device's [streams-namespaced] true (two components
// drawing from the same label get streams of their own, none the
// runner's): that law is stated in package device and tested here.
//
// Verified:
//   - [env-after] After runs fn d from now by the clock of the
//     component's machine (its host's), within the step, and never once
//     that machine has crashed (a power loss), even after it boots again.
//   - [caller-is-process] Caller names the process making the call; for a
//     host's component, a goroutine of none of that host's processes
//     counts as its main process (named as the host).
//
// Depends on: dst, sim, fault, internal/injector, internal/sched
package devenv

import (
	"math/rand/v2"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/devmark"
	"github.com/prince776/go-dst-kit/internal/injector"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/sim"
)

// Hooks are the runner's side of an Env: nil fields do nothing.
type Hooks struct {
	// Mark counts a marker (dsttest's Harness.Mark).
	Mark func(marker string)
	// Faults is the run's faults (nil: none).
	Faults *injector.Faults
	// Spared reports whether a host is spared the runner's crashes: its
	// components' per-call faults that AvoidsSpared never happen.
	Spared func(host string) bool
	// PowerLoss is asked before a component cuts its host's power inside
	// its own call (CrashSelf), fault being the per-call fault that last
	// fired in it, call its number among the call faults (0: none):
	// false refuses (a limit). PowerOff then cuts it.
	PowerLoss func(host, fault string, call int) bool
	PowerOff  func(host string)
}

// Env is one component's sim.Env.
type Env struct {
	line   uint64 // its events, which keep their order (sched.NewLine)
	s      *sched.Scheduler
	m      *sched.Machine // the component's machine (its World's)
	h      *Hooks
	w      *dst.World
	name   string
	host   string // the host whose power CrashSelf cuts ("" for the fabric)
	prefix string // Rand's stream names
	config string // ConfigRand's stream names, before the label
	spared bool   // on a spared host: no fault that AvoidsSpared
	calls  map[*fault.CallFault]*envCall
	props  map[string]*envProp
	fired  string // the per-call fault that last fired (CrashSelf's cause)
	firedN int    // its number among the call faults
	// Defaults is what dsttest's default constructor for this component
	// builds from (simdisk.Options, simnet.Options).
	Defaults any
}

type envCall struct {
	c *injector.Call // nil: off
	r *rand.Rand
}

type envProp struct {
	inj *fault.Injection
	ok  bool
}

// NewEnv returns the Env of a component named name, on w (machine m's), with streams
// named prefix ("prefix/LABEL") and config+LABEL, on host ("" for none).
func NewEnv(s *sched.Scheduler, m *sched.Machine, w *dst.World, name, host, prefix, config string, h *Hooks) *Env {
	e := &Env{s: s, line: s.NewLine(), m: m, h: h, w: w, name: name, host: host, prefix: prefix, config: config}
	e.spared = host != "" && h != nil && h.Spared != nil && h.Spared(host)
	return e
}

func (e *Env) World() *dst.World      { return e.w }
func (e *Env) Name() string           { return e.name }
func (e *Env) Elapsed() time.Duration { return e.s.Now() }
func (e *Env) Verbose() bool          { return e.s.Verbose() }

// After is a scheduler timer on the component's machine's clock, dropped
// if that machine crashed meanwhile.
func (e *Env) After(d time.Duration, fn func()) (stop func() bool) {
	m := e.m
	if sched.RaceSim() {
		// Race detection: Go's timer edge from the arming goroutine, and
		// the callback on a goroutine of its own as device code
		// (sched.DevAfter).
		return e.s.DevAfter(e.line, m.Inc(), m.TrueAfter(max(d, 0)), devmark.Bind(e.s, fn)).Stop
	}
	return e.s.AtLine(e.line, m.Inc(), m.TrueAfter(max(d, 0)), fn).Stop // sched's [dead-runs-nothing]
}

// Caller is the process making the call. For a component of a host, a
// goroutine of no process of that host (a test's check reading a disk)
// counts as the host's main process, which is named as the host.
func (e *Env) Caller() string {
	t := e.s.Current()
	if t == nil || t.Machine == nil || t.Machine.Internal {
		return e.host
	}
	if e.host != "" && t.Machine.Host().Name != e.host {
		return e.host
	}
	return t.Machine.Name
}

func (e *Env) Rand(label string) *rand.Rand {
	if label == "" {
		return e.s.Rand(e.prefix)
	}
	return e.s.Rand(e.prefix + "/" + label)
}

func (e *Env) ConfigRand(label string) *rand.Rand { return e.s.ConfigRand(e.config + label) }

// Misuse is sim.Env.Misuse: an EscapeError.
func (e *Env) Misuse(msg string) { e.s.Escape(e.name + ": " + msg) }

func (e *Env) Logf(format string, args ...any) { e.s.Logf(format, args...) }

func (e *Env) Mark(marker string) {
	if e.h != nil && e.h.Mark != nil {
		e.h.Mark(marker)
	}
}

func (e *Env) run() *injector.Faults {
	if e.h == nil {
		return nil
	}
	return e.h.Faults
}

func (e *Env) Happens(f *fault.CallFault) bool {
	c := e.calls[f]
	if c == nil {
		if e.calls == nil {
			e.calls = map[*fault.CallFault]*envCall{}
		}
		c = &envCall{c: e.run().Call(f.Name())}
		if e.spared && c.c != nil && c.c.AvoidsSpared {
			c.c = nil
		}
		e.calls[f] = c
	}
	if c.c == nil || c.c.Rate <= 0 || !e.h.Faults.Active {
		return false
	}
	if c.r == nil {
		c.r = e.Rand("fault/" + f.Name())
	}
	if c.r.Float64() >= c.c.Rate {
		return false
	}
	// A call fault: numbered in its own sequence; a dropped one (a path's
	// "~cN") answers no, its draw made ([call-fault-drop]).
	if e.h.Faults.Fired(c.c, e.name) {
		return false
	}
	e.fired, e.firedN = c.c.Name, e.h.Faults.Count()
	return true
}

func (e *Env) On(f fault.Fault) bool { return e.run().On(f.Name()) != nil }

func (e *Env) Has(f *fault.PropertyFault, key string) (*fault.Injection, bool) {
	k := f.Name() + "\x00" + key
	if p := e.props[k]; p != nil {
		return p.inj, p.ok
	}
	if e.props == nil {
		e.props = map[string]*envProp{}
	}
	p := &envProp{}
	if pr := e.run().Prop(f.Name()); pr != nil && pr.Share > 0 {
		r := e.ConfigRand("fault/" + f.Name() + "/" + key)
		if r.Float64() < pr.Share {
			p.inj, p.ok = pr.Inj.Injection(r), true
		}
	}
	e.props[k] = p
	return p.inj, p.ok
}

func (e *Env) CrashSelf() {
	if e.host == "" || e.h == nil || e.h.PowerOff == nil {
		return
	}
	// The cause is the per-call fault that fired last in this Env, once:
	// a later CrashSelf without one isn't blamed on it.
	cause, n := e.fired, e.firedN
	e.fired, e.firedN = "", 0
	if e.h.PowerLoss != nil && !e.h.PowerLoss(e.host, cause, n) {
		return
	}
	e.h.PowerOff(e.host)
}

var _ sim.Env = (*Env)(nil)
