package clustersim

import (
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit"
	"github.com/prince776/go-dst-kit/examples/raftkv"
)

// TestLaw_Passes is the CI smoke run: a fixed band of seeds must pass.
// Big sweeps run through cmd/raftkv-sim.
func TestLaw_Passes(t *testing.T) {
	rep := dstkit.Sweep(Run(nil), dstkit.SweepOptions{Start: 1, Count: 64})
	for _, o := range rep.Failed {
		t.Errorf("seed %d failed (replay: go run ./raftkv/cmd/raftkv-sim -seed %d):\n%v\n%s", o.Seed, o.Seed, o.Err, o.Detail)
	}
	if rep.Inconclusive > 0 {
		t.Errorf("%d seeds had an inconclusive linearizability check", rep.Inconclusive)
	}
}

// TestLaw_Deterministic runs seeds twice and requires identical traces. If
// it fails, nondeterminism has leaked in (map order, the wall clock, global
// randomness, a goroutine), and that breaks replay for every other failure.
func TestLaw_Deterministic(t *testing.T) {
	rep := dstkit.Sweep(Run(nil), dstkit.SweepOptions{Start: 1000, Count: 16, CheckDeterminism: true})
	for _, d := range rep.Nondeterministic {
		t.Error(d)
	}
}

// TestLaw_CatchesPlantedBugs plants each known bug and requires that some
// seed in a small band finds it. A simulator that can't find planted bugs
// gives false confidence, so this tests the tester.
func TestLaw_CatchesPlantedBugs(t *testing.T) {
	cases := []struct {
		name string
		bugs raftkv.Bugs
		want string // a substring of the failure
	}{
		{"local-reads", raftkv.Bugs{LocalReads: true}, "not linearizable"},
		{"ack-before-commit", raftkv.Bugs{AckBeforeCommit: true}, "not linearizable"},
		{"no-fsync", raftkv.Bugs{NoFsync: true}, ""},
		{"send-before-persist", raftkv.Bugs{SendBeforePersist: true}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			run := Run(func(o *Options) { o.Bugs = c.bugs })
			rep := dstkit.Sweep(run, dstkit.SweepOptions{Start: 1, Count: 400, FailFast: true, Parallel: 4})
			if len(rep.Failed) == 0 {
				t.Fatalf("bug %s not caught in %d seeds", c.name, rep.Runs)
			}
			f := rep.Failed[0]
			if !strings.Contains(f.Err.Error(), c.want) {
				t.Fatalf("bug %s caught at seed %d, but by %q, want a failure containing %q", c.name, f.Seed, firstLine(f.Err), c.want)
			}
			t.Logf("caught at seed %d: %s", f.Seed, firstLine(f.Err))
		})
	}
}

func firstLine(err error) string {
	s, _, _ := strings.Cut(err.Error(), "\n")
	return s
}
