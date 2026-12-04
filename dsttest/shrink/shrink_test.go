package shrink_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/dsttest/shrink"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
)

// needs returns a setup that fails once a machine has crashed and, with
// partitionToo, the network has also been partitioned.
func needs(partitionToo bool) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		var ms []*dsttest.Host
		for _, n := range []string{"a", "b", "c"} {
			ms = append(ms, h.Host(n, func(w *dst.World) {
				for {
					w.Rand().Uint64()
					w.Sleep(time.Millisecond)
				}
			}))
		}
		h.Go(func(w *dst.World) {
			for h.Phase() == dsttest.Faulty {
				w.Sleep(5 * time.Millisecond)
				tl := h.Timeline()
				crashed, cut := len(tl.Of(dsttest.Down)) > 0, false
				for _, e := range tl.Of(dsttest.Cut) { // between the machines, not to the test's
					cut = cut || !strings.HasPrefix(e.Target, "test>") && !strings.HasSuffix(e.Target, ">test")
				}
				if crashed && (!partitionToo || cut) {
					h.Fail(errors.New("a machine crashed"))
					return
				}
			}
		})
	}
}

// Verifies: [shrink-keeps-failure]
// A failure that needs only a crash shrinks to host.power-loss alone
// (every other fault switched off), no forks, one fault event and a shorter fault phase;
// one that needs a crash and a partition keeps both, two fault events.
// Each shrunk run fails the same way on replay, with no more fault events
// than the original.
// Fails if: a needed class is dropped or an unneeded one kept, forks or
// the fault phase aren't shrunk, the shrunk run replays differently, or
// nothing shrank (vacuous).
func TestRun(t *testing.T) {
	all := fault.Enable("host.power-loss", "link.cut", "host.pause", "disk.full", "disk.errors").Enable(faults.Network()...)
	o := dsttest.Options{Faults: all, FaultPhase: 4 * time.Second, RecoveryPhase: 50 * time.Millisecond, DeterminismChecks: -1}
	for _, tc := range []struct {
		name         string
		partitionToo bool
		want         string
		events       int
	}{{"crash", false, "{host.power-loss}", 1}, {"crash and partition", true, "{host.power-loss, link.cut}", 2}} {
		setup := needs(tc.partitionToo)
		// A failing path with forks, as exploration finds them.
		var p dsttest.Path
		for seed := uint64(1); seed < 50 && p.Seed == 0; seed++ {
			q := dsttest.Path{Seed: seed, Forks: []dsttest.Fork{{Step: 50, Seed: 3}, {Step: 120, Seed: 4}}}
			if dsttest.RunPath(q, o, setup, nil).Err != nil {
				p = q
			}
		}
		if p.Seed == 0 {
			t.Fatalf("%s: no failing path in 50 seeds", tc.name)
		}
		s := shrink.Run(t, o, setup, p, 200)
		t.Logf("%s: %v", tc.name, s)
		if got := s.String(); !strings.Contains(got, "faults "+tc.want+",") {
			t.Errorf("%s: shrunk to %s, want faults %s", tc.name, got, tc.want)
		}
		if len(s.Path.Forks) != 0 || s.FaultPhase >= o.FaultPhase {
			t.Errorf("%s: forks %v and fault phase %v not shrunk", tc.name, s.Path.Forks, s.FaultPhase)
		}
		if s.Shrunk.FaultEvents != tc.events || s.Shrunk.FaultEvents > s.From.FaultEvents {
			t.Errorf("%s: %d fault events (from %d), want %d", tc.name, s.Shrunk.FaultEvents, s.From.FaultEvents, tc.events)
		}
		// (A run with forks and faults dropped may take a few more steps:
		// only an event drop must make it smaller.)
		if s.Shrunk.FaultEvents == s.From.FaultEvents && s.Shrunk.Steps > s.From.Steps && len(s.Path.Drop) > 0 {
			t.Errorf("%s: as many fault events in more steps (%d, from %d): not smaller", tc.name, s.Shrunk.Steps, s.From.Steps)
		}
		r := o
		r.Faults, r.FaultPhase = s.Faults, s.FaultPhase
		if got := dsttest.RunPath(s.Path, r, setup, nil); got.Err == nil || dsttest.Signature(got.Err) != dsttest.Signature(s.From.Err) {
			t.Errorf("%s: the shrunk run replays as %v, want %v", tc.name, got.Err, s.From.Err)
		}
	}
}

// aNeverCrashes is a setup whose Final check fails if machine a ever
// crashed: the failure shows only at the end of the run.
func aNeverCrashes(h *dsttest.Harness) {
	var a *dsttest.Host
	for _, n := range []string{"a", "b", "c"} {
		m := h.Host(n, func(w *dst.World) {
			for {
				w.Rand().Uint64()
				w.Sleep(time.Millisecond)
			}
		})
		if n == "a" {
			a = m
		}
	}
	h.Final("a never crashed", func(w *dst.World) error {
		if len(h.Timeline().For(a.Name()).Of(dsttest.Down)) > 0 {
			return errors.New("a crashed")
		}
		return nil
	})
}

// Verifies: [shrink-keeps-failure]
// A failure that needs one crash of machine a, among many crashes,
// partitions and pauses, and shows only at the end (a Final check),
// shrinks to that one fault event, a shorter run and fault phase, and the
// same failure on replay.
// Fails if: fault events aren't dropped (it keeps the others), or the
// shrunk run fails differently or not at all.
func TestRunDropsEvents(t *testing.T) {
	o := dsttest.Options{Faults: fault.Enable("host.power-loss", "link.cut", "host.pause"), FaultPhase: 6 * time.Second, RecoveryPhase: 50 * time.Millisecond, DeterminismChecks: -1}
	setup := aNeverCrashes
	var p dsttest.Path
	var from dsttest.Result
	for seed := uint64(1); seed < 100 && p.Seed == 0; seed++ {
		if r := dsttest.RunSeed(seed, o, setup, nil); r.Err != nil && r.FaultEvents >= 6 {
			p, from = dsttest.Path{Seed: seed}, r
		}
	}
	if p.Seed == 0 {
		t.Fatal("no seed of 100 failed with 6 fault events or more")
	}
	s := shrink.Run(t, o, setup, p, 200)
	t.Logf("%v", s)
	if s.Shrunk.FaultEvents != 1 || s.Shrunk.Steps >= from.Steps || s.FaultPhase >= o.FaultPhase {
		t.Errorf("shrunk to %d fault events (from %d), %d steps (from %d), fault phase %v: want 1, fewer, shorter", s.Shrunk.FaultEvents, from.FaultEvents, s.Shrunk.Steps, from.Steps, s.FaultPhase)
	}
	r := o
	r.Faults, r.FaultPhase = s.Faults, s.FaultPhase
	if got := dsttest.RunPath(s.Path, r, setup, nil); got.Err == nil || dsttest.Signature(got.Err) != dsttest.Signature(from.Err) {
		t.Errorf("the shrunk run replays as %v, want %v", got.Err, from.Err)
	}
}

// Verifies: [shrink-keeps-failure]
// Options are taken as dsttest takes them: with FaultPhase left zero, Run
// replays the original as dsttest runs it (the same fingerprint and steps
// as RunPath with FaultPhase zero, for a failure that shows only at the
// end, so the phase's length is in the run), and cuts the phase from
// dsttest's default.
// Fails if: Run's default fault phase differs from dsttest's (the
// original replays as a different run), or a zero phase isn't shrunk.
func TestDefaultFaultPhase(t *testing.T) {
	o := dsttest.Options{Faults: fault.Enable("host.power-loss"), RecoveryPhase: 50 * time.Millisecond, DeterminismChecks: -1}
	setup := aNeverCrashes
	var p dsttest.Path
	var want dsttest.Result
	for seed := uint64(1); seed < 50 && p.Seed == 0; seed++ {
		if r := dsttest.RunPath(dsttest.Path{Seed: seed}, o, setup, nil); r.Err != nil {
			p, want = dsttest.Path{Seed: seed}, r
		}
	}
	if p.Seed == 0 {
		t.Fatal("no failing seed in 50")
	}
	s := shrink.Run(t, o, setup, p, 50)
	if s.From.Fingerprint != want.Fingerprint || s.From.Steps != want.Steps {
		t.Errorf("with FaultPhase zero, Run's original run is %#x in %d steps, dsttest's %#x in %d: not dsttest's default phase", s.From.Fingerprint, s.From.Steps, want.Fingerprint, want.Steps)
	}
	if s.FaultPhase <= 0 || s.FaultPhase >= 10*time.Second {
		t.Errorf("shrunk fault phase %v: want cut below dsttest's default 10s", s.FaultPhase)
	}
}

// Verifies: [no-change-grows-the-run], [drops-carry]
// A failing path whose last fork, dropped, gives a run that fails the
// same way with more fault events: with the budget for just that try,
// Run doesn't take it. A path with a Drop list keeps it when a fork is
// dropped.
// Fails if: dropping a fork (or switching a fault off) is kept although
// the run grew, or a fork drop loses the path's Drop list.
func TestNoChangeGrowsTheRun(t *testing.T) {
	o := dsttest.Options{Faults: fault.Enable("host.power-loss"), FaultPhase: 4 * time.Second, RecoveryPhase: 50 * time.Millisecond, DeterminismChecks: -1}
	setup := aNeverCrashes // fails at the end, so every fault event fires
	var p dsttest.Path
	var from dsttest.Result
	// Such paths are rare: the search starts at the first one today
	// (seed 166, measured 2026-12-03; from seed 1 the search took 100s
	// under -race). A change to the fault model moves it: the search then
	// goes on to the next, or the test says to move the start.
	const start = 166
	for seed := uint64(start); seed < start+300 && p.Seed == 0; seed++ {
		q := dsttest.Path{Seed: seed, Forks: []dsttest.Fork{{Step: 50, Seed: 3}, {Step: 120, Seed: 4}}}
		r := dsttest.RunPath(q, o, setup, nil)
		if r.Err == nil {
			continue
		}
		d := dsttest.RunPath(dsttest.Path{Seed: seed, Forks: q.Forks[:1]}, o, setup, nil)
		if d.Err != nil && dsttest.Signature(d.Err) == dsttest.Signature(r.Err) && d.FaultEvents > r.FaultEvents {
			p, from = q, r
		}
	}
	if p.Seed == 0 {
		t.Fatalf("no path in seeds %d to %d whose last fork, dropped, fails with more fault events: search from another start", start, start+299)
	}
	// A Drop list survives a fork drop that is kept: the always-failing
	// path below drops nothing it needs.
	always := func(h *dsttest.Harness) {
		h.Host("a", func(w *dst.World) { w.Sleep(time.Hour) })
		h.Final("always", func(*dst.World) error { return errors.New("fails") })
	}
	o2 := dsttest.Options{Faults: fault.Enable("host.pause"), FaultPhase: time.Second, RecoveryPhase: 50 * time.Millisecond, DeterminismChecks: -1}
	q := dsttest.Path{Seed: 1, Forks: []dsttest.Fork{{Step: 30, Seed: 5}}, Drop: []int{1}}
	// Both shrinks first, then the checks (each runs in workers that run
	// this test up to it: see dsttest's "Worker processes").
	s := shrink.Run(t, o, setup, p, 3)    // the original, host.power-loss off (no failure), the last fork dropped
	s2 := shrink.Run(t, o2, always, q, 3) // the original, host.pause off, the fork dropped
	if s.Tries != 3 {
		t.Fatalf("%d tries, want 3 (the fork drop wasn't tried)", s.Tries)
	}
	if s.Shrunk.FaultEvents > from.FaultEvents || len(s.Path.Forks) != 2 {
		t.Errorf("kept a fork drop that grew the run: %v", s)
	}
	if len(s2.Path.Forks) != 0 || len(s2.Path.Drop) != 1 || s2.Path.Drop[0] != 1 {
		t.Errorf("after a fork drop the path is %v, want the Drop list [1] kept and no forks", s2.Path)
	}
}
