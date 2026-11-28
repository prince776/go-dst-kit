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
// class dropped), no forks, and a shorter fault phase; one that needs a
// crash and a partition keeps both. Each shrunk run fails the same way on
// replay. Fails otherwise, or if nothing shrank (vacuous).
func TestShrink(t *testing.T) {
	all := dsttest.Faults{Crash: true, Partition: true, Network: true, Pause: true, DiskErrors: true}
	o := dsttest.Options{Faults: all, FaultPhase: 4 * time.Second, RecoveryPhase: 50 * time.Millisecond, DeterminismChecks: -1}
	for _, tc := range []struct {
		name         string
		partitionToo bool
		want         string
	}{{"crash", false, "{Crash}"}, {"crash and partition", true, "{Crash, Partition}"}} {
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
