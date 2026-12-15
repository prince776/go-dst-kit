package dsttest

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/why"
	"github.com/prince776/go-dst-kit/sim"
)

// Verifies: [why-same-way]
// Fails if: two failures of one check with different messages aren't the
// same way, failures of two checks are, two check-less failures with
// different Signatures are the same way, two with one Signature (numbers
// apart) aren't, a pass is, or -same sig doesn't compare a check's
// failures by Signature.
func TestWhySameWay(t *testing.T) {
	fin := func(name, msg string) Result {
		return Result{Err: &FinalError{Name: name, Err: errors.New(msg)}}
	}
	plain := func(msg string) Result { return Result{Err: errors.New(msg)} }
	o := fin("atomic", "tx 4 committed at p1: true, at p2: false")
	if !sameWay(o, fin("atomic", "client told \"x\" for tx 9"), false) {
		t.Error("the same check, another message: not the same way")
	}
	if sameWay(o, fin("conserved", "tx 4 committed at p1: true, at p2: false"), false) {
		t.Error("another check: the same way")
	}
	if sameWay(o, fin("atomic", "client told \"x\" for tx 9"), true) {
		t.Error("-same sig: another Signature is the same way")
	}
	if sameWay(o, Result{}, false) {
		t.Error("a pass is the same way")
	}
	p := plain("D/A after a crash: state 13 of 44")
	if !sameWay(p, plain("D/A after a crash: state 2 of 7"), false) {
		t.Error("no check, one Signature: not the same way")
	}
	if sameWay(p, plain("R2: reopen after a clean close: used by another process"), false) {
		t.Error("no check, another Signature: the same way")
	}
}

var (
	whyPoison = fault.PerCall("why.poison", fault.Chance(0.0003, 0.0003), fault.OffShare(0))
	// whyZap poisons the run it hits host a in (each run's poison, by its
	// Harness: in-process runs share the fault).
	whyZap = fault.Scheduled("why.zap", fault.Periodic(700*time.Millisecond), fault.AnyHost(), func(hst fault.Host, _ *fault.Injection) fault.Undo {
		if ht, ok := hst.(hostT); ok && hst.Name() == "a" {
			if f, ok := whyPoisons.Load(ht.m.h); ok {
				f.(func())()
			}
		}
		return fault.Undo{}
	}, fault.OffShare(0))
	whyPoisons sync.Map // *Harness -> its poison func
)

// poisonRun is a fixture for dst why's laws: hosts a..h; plant "call" is a
// user-written device's per-call fault on host a that poisons the run
// when it fires; plant "event" a user scheduled fault every 700ms on any
// host that poisons it when it hits a; plant "config" a check that fails
// whatever happens; plant "luck" a host that fails the run on a 1 in 300
// draw each millisecond for 100ms. rec, if set, gets the step of the
// first poisoning.
func poisonRun(plant string, rec *uint64) (Options, func(h *Harness)) {
	o := Options{Faults: alwaysOn("host.pause"), FaultPhase: 2 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1, inProcess: true}
	switch plant {
	case "call":
		o.Faults = o.Faults.With(whyPoison)
	case "event":
		o.Faults = o.Faults.With(whyZap)
	}
	return o, func(h *Harness) {
		poisoned := false
		poison := func() {
			if !poisoned && rec != nil {
				*rec = h.sim.S.Steps()
			}
			poisoned = true
		}
		whyPoisons.Store(h, poison)
		call := whyPoison
		for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
			opts := []HostOption{}
			if n == "a" {
				opts = append(opts, Device("poisoner", func(env sim.Env) *flaky { return &flaky{env: env} }))
			}
			h.Host(n, func(w *dst.World) {
				for i := 0; ; i++ {
					if n == "a" && plant == "call" {
						if dst.Device[*flaky](w, "poisoner").env.Happens(call) {
							poison()
						}
					}
					if n == "a" && plant == "luck" && i < 100 && w.Rand().IntN(300) == 0 {
						h.Fail(errors.New("an unlucky draw"))
					}
					w.Sleep(time.Millisecond)
				}
			}, opts...)
		}
		h.Final("never poisoned", func(*dst.World) error {
			if poisoned {
				return errors.New("poisoned")
			}
			if plant == "config" {
				return errors.New("the configuration has 1 replica, it needs 2")
			}
			return nil
		})
	}
}

// whyFixture is a failing seed of the plant, its run's first poisoning
// step, and dst why's answer for it, run through an in-process runner.
func whyFixture(t *testing.T, plant string) (Result, uint64, why.Answer) {
	t.Helper()
	var step uint64
	for seed := uint64(1); seed <= 200; seed++ {
		o, setup := poisonRun(plant, &step)
		o.callLog = true // the test reads the seed's call faults itself
		r := runSeed(seed, o, setup, nil)
		if r.Err == nil {
			continue
		}
		o, setup = poisonRun(plant, nil)
		run := newRunner(t, o, setup)
		defer run.Close()
		a := answerWhy(run, why.Request{Path: fmt.Sprint(seed)}, t.Logf)
		if a.Error != "" {
			t.Fatalf("plant %s seed %d: %s", plant, seed, a.Error)
		}
		return r, step, a
	}
	t.Fatalf("plant %s: no failing seed in 200", plant)
	return Result{}, 0, why.Answer{}
}

// Verifies: [why-window-holds-the-plant] [why-needs] [why-changes-avoid]
// A bug planted at a fault: a user-written device's per-call fault on
// host a, and a user scheduled fault that hits any of 8 hosts, poison the
// run when they fire (on a). Fails if: the verdict isn't "certain after
// the window", the window doesn't hold the step the poisoning fault
// fired in, or "what it needs" doesn't name exactly that fault (the call
// fault, or the fault event, by number), or the class probe doesn't say
// that switching the per-call class off passes, or part 2 doesn't try
// dropping that fault, finding for the event plant that it avoids it and
// for the call plant, when later firings poison the run too, that no
// single change does.
func TestWhyWindowHoldsThePlant(t *testing.T) {
	if testing.Short() {
		t.Skip("about 700 runs")
	}
	for _, plant := range []string{"call", "event"} {
		r, step, a := whyFixture(t, plant)
		w := a.Curve.Window
		t.Logf("plant %s: poisoned at step %d of %d; window %+v; needs %+v", plant, step, r.Steps, w, a.Needs)
		if a.Curve.Verdict != why.CertainAfter || w == nil || !(w.From < step && step <= w.To) {
			t.Errorf("plant %s: poisoned at step %d; verdict %q window %+v; points %+v", plant, step, a.Curve.Verdict, w, a.Curve.Points)
		}
		n := a.Needs
		if n == nil || len(n.Needed) != 1 {
			t.Fatalf("plant %s: needs %+v", plant, n)
		}
		f := n.Needed[0]
		// Part 2: the drop of the needed fault is tried; for the event plant
		// (one poisoning) it avoids it; the call plant's later firings
		// poison the run too, so no single drop does.
		cs := a.Changes
		var drop *why.Change
		for i, ch := range cs.Changes {
			if ch.Kind == why.Drop && *ch.Fault == f {
				drop = &cs.Changes[i]
			}
		}
		poisons := 0
		for _, e := range r.CallLog {
			if e.Class == "why.poison" {
				poisons++
			}
		}
		switch {
		case drop == nil:
			t.Errorf("plant %s: part 2 (%d, %d] didn't try dropping %+v: %+v", plant, cs.From, cs.To, f, cs.Changes)
		case plant == "event" && (drop.Label != why.AvoidsIt || cs.Verdict != why.AvoidsIt):
			t.Errorf("plant event: dropping %+v: %+v; verdict %q", f, *drop, cs.Verdict)
		case plant == "call" && poisons > 1 && (drop.Outcome != why.SameWay || cs.Verdict != why.NeedsMore):
			t.Errorf("plant call, %d poisonings: dropping the first: %+v; verdict %q", poisons, *drop, cs.Verdict)
		}
		switch plant {
		case "call":
			if f.Kind != "call" || f.Class != "why.poison" || len(r.CallLog) == 0 || f.N != r.CallLog[0].N {
				t.Errorf("plant call: needs %+v, the call log %+v", f, r.CallLog)
			}
			if len(n.Classes) != 1 || n.Classes[0].Outcome != "passes" {
				t.Errorf("plant call: class probes %+v", n.Classes)
			}
		case "event":
			var hit []FaultEvent
			for _, e := range r.FaultLog {
				if e.Class == "why.zap" {
					hit = append(hit, e)
				}
			}
			if f.Kind != "event" || f.Class != "why.zap" || len(hit) == 0 {
				t.Errorf("plant event: needs %+v, the fault log %+v", f, r.FaultLog)
			}
		}
	}
}

// logCounter is a whyRunner that counts the runs that ask for their call
// log, and those that come back with one.
type logCounter struct {
	whyRunner
	runs, asked, carried int
}

func (c *logCounter) count(v variant, rs []Result) []Result {
	c.runs += len(rs)
	for _, r := range rs {
		if v.CallLog {
			c.asked++
		}
		if len(r.CallLog) > 0 {
			c.carried++
		}
	}
	return rs
}

func (c *logCounter) Run(paths []Path, v variant) []Result {
	return c.count(v, c.whyRunner.Run(paths, v))
}

func (c *logCounter) RunSteps(paths []Path, v variant) []Result {
	return c.count(v, c.whyRunner.RunSteps(paths, v))
}

// Verifies: [why-calllog-when-needed]
// Fails if, for the call plant's dst why (hundreds of runs, the per-call
// fault firing in each), more than its seed's run, its recording run and
// one reduced run for each round of "what it needs" ask for their call
// log, or more than those carry one back; or
// (vacuous) the seed's run doesn't carry one (what it needs reads it).
func TestWhyCallLogWhenNeeded(t *testing.T) {
	if testing.Short() {
		t.Skip("hundreds of runs")
	}
	for seed := uint64(1); seed <= 200; seed++ {
		o, setup := poisonRun("call", nil)
		if runSeed(seed, o, setup, nil).Err == nil {
			continue
		}
		run := newRunner(t, o, setup)
		defer run.Close()
		c := &logCounter{whyRunner: run}
		a := answerWhy(c, why.Request{Path: fmt.Sprint(seed)}, func(string, ...any) {})
		if a.Error != "" || a.Needs == nil || len(a.Needs.Needed) == 0 {
			t.Fatalf("seed %d: %s, needs %+v", seed, a.Error, a.Needs)
		}
		most := 2 + a.Needs.Rounds
		if c.runs < 50 || c.asked > most || c.carried > most || c.carried == 0 {
			t.Errorf("seed %d: %d runs, %d asked for their call log, %d carried one; want only the seed's, the recording run and %d reduced runs", seed, c.runs, c.asked, c.carried, a.Needs.Rounds)
		}
		return
	}
	t.Fatal("no failing seed of the call plant in 200")
}

// Verifies: [why-certain-from-the-start]
// A configuration bug (a check that fails in every run): Fails if the
// verdict isn't "certain from the start", or a bisection batch ran (the
// runs are the grid's and the first run's only, with -when-only).
func TestWhyConfigBug(t *testing.T) {
	if testing.Short() {
		t.Skip("about 300 runs")
	}
	_, _, a := whyFixture(t, "config")
	if a.Curve.Verdict != why.CertainFromStart || a.Curve.Window != nil || len(a.Curve.Points) != len(why.Grid(a.Curve.F, 16)) {
		t.Errorf("verdict %q window %+v, %d points", a.Curve.Verdict, a.Curve.Window, len(a.Curve.Points))
	}
}

// Verifies: [why-never-certain]
// A rare-luck seed: the run fails on a 1 in 300 draw made in the failing
// step itself. Fails if the verdict isn't "never certain", or the curve's
// last point (forked one step before the failure) has half its futures
// or more failing the same way.
func TestWhyRareLuck(t *testing.T) {
	if testing.Short() {
		t.Skip("about 400 runs")
	}
	_, _, a := whyFixture(t, "luck")
	last := a.Curve.Points[len(a.Curve.Points)-1]
	if a.Curve.Verdict != why.NeverCertain || last.P() >= 0.5 {
		t.Errorf("verdict %q, last point %+v", a.Curve.Verdict, last)
	}
}
