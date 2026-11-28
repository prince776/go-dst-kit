package dsttest_test

import (
	"errors"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// needs returns a setup that fails once a machine has crashed and, with
// partitionToo, the network has also been partitioned.
func needs(partitionToo bool) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		var ms []*dsttest.Machine
		for _, n := range []string{"a", "b", "c"} {
			ms = append(ms, h.Machine(n, func(w *dst.World) {
				for {
					w.Rand().Uint64()
					w.Sleep(time.Millisecond)
				}
			}))
		}
		h.Go(func(w *dst.World) {
			for h.Phase() == dsttest.Faulty {
				w.Sleep(5 * time.Millisecond)
				crashed, cut := false, false
				for _, m := range ms {
					crashed = crashed || len(m.Downtime()) > 0
					for _, o := range ms {
						cut = cut || len(h.Cut(m.Name(), o.Name())) > 0
					}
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
// A failure that needs only a crash shrinks to Crash alone (every other
// class dropped), no forks, one fault event and a shorter fault phase;
// one that needs a crash and a partition keeps both, two fault events.
// Each shrunk run fails the same way on replay, with no more fault events
// than the original. Fails otherwise, or if nothing shrank (vacuous).
func TestShrink(t *testing.T) {
	all := dsttest.Faults{Crash: true, Partition: true, Network: true, Pause: true, DiskErrors: true}
	o := dsttest.Options{Faults: all, FaultPhase: 4 * time.Second, RecoveryPhase: 50 * time.Millisecond, DeterminismChecks: -1}
	for _, tc := range []struct {
		name         string
		partitionToo bool
		want         string
		events       int
	}{{"crash", false, "{Crash}", 1}, {"crash and partition", true, "{Crash, Partition}", 2}} {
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
		s := dsttest.Shrink(o, setup, p, 200)
		t.Logf("%s: %v", tc.name, s)
		if got := s.String(); !contains(got, "faults "+tc.want+",") {
			t.Errorf("%s: shrunk to %s, want faults %s", tc.name, got, tc.want)
		}
		if len(s.Path.Forks) != 0 || s.FaultPhase >= o.FaultPhase {
			t.Errorf("%s: forks %v and fault phase %v not shrunk", tc.name, s.Path.Forks, s.FaultPhase)
		}
		if s.Result.FaultEvents != tc.events || s.Result.FaultEvents > s.From.FaultEvents {
			t.Errorf("%s: %d fault events (from %d), want %d", tc.name, s.Result.FaultEvents, s.From.FaultEvents, tc.events)
		}
		if s.Result.FaultEvents == s.From.FaultEvents && s.Result.Steps > s.From.Steps {
			t.Errorf("%s: as many fault events in more steps (%d, from %d): not smaller", tc.name, s.Result.Steps, s.From.Steps)
		}
		r := o
		r.Faults, r.FaultPhase = s.Faults, s.FaultPhase
		if got := dsttest.RunPath(s.Path, r, setup, nil); got.Err == nil || dsttest.Signature(got.Err) != dsttest.Signature(s.From.Err) {
			t.Errorf("%s: the shrunk run replays as %v, want %v", tc.name, got.Err, s.From.Err)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// Verifies: [shrink-keeps-failure]
// A failure that needs one crash of machine a, among many crashes,
// partitions and pauses, and shows only at the end (a Final check),
// shrinks to that one fault event, a shorter run and fault phase, and the
// same failure on replay. Fails if fault events aren't dropped (it keeps
// the others), or the shrunk run fails differently or not at all.
func TestShrinkDropsEvents(t *testing.T) {
	o := dsttest.Options{Faults: dsttest.Faults{Crash: true, Partition: true, Pause: true}, FaultPhase: 6 * time.Second, RecoveryPhase: 50 * time.Millisecond, DeterminismChecks: -1}
	setup := func(h *dsttest.Harness) {
		var a *dsttest.Machine
		for _, n := range []string{"a", "b", "c"} {
			m := h.Machine(n, func(w *dst.World) {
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
			if len(a.Downtime()) > 0 {
				return errors.New("a crashed")
			}
			return nil
		})
	}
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
	s := dsttest.Shrink(o, setup, p, 200)
	t.Logf("%v", s)
	if s.Result.FaultEvents != 1 || s.Result.Steps >= from.Steps || s.FaultPhase >= o.FaultPhase {
		t.Errorf("shrunk to %d fault events (from %d), %d steps (from %d), fault phase %v: want 1, fewer, shorter", s.Result.FaultEvents, from.FaultEvents, s.Result.Steps, from.Steps, s.FaultPhase)
	}
	r := o
	r.Faults, r.FaultPhase = s.Faults, s.FaultPhase
	if got := dsttest.RunPath(s.Path, r, setup, nil); got.Err == nil || dsttest.Signature(got.Err) != dsttest.Signature(from.Err) {
		t.Errorf("the shrunk run replays as %v, want %v", got.Err, from.Err)
	}
}
