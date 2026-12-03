package kv_test

import (
	"errors"
	"testing"

	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/tutorial/ch7"
)

// TestPlantedBugs runs in CI with the rest: each bug the tutorial planted
// is still caught, and by its own check (a stuck workload for the missing
// deadline), so a change that blinds a check fails.
func TestPlantedBugs(t *testing.T) {
	plants := []struct {
		name  string
		bugs  kv.Bugs
		check string // the Final check that catches it; "" for a stuck workload
	}{
		{"NewIDPerAttempt", kv.Bugs{NewIDPerAttempt: true}, "every write applied once"},
		{"IDsNotLogged", kv.Bugs{IDsNotLogged: true}, "every write applied once"},
		{"ReadFromReplica", kv.Bugs{ReadFromReplica: true}, "the clients' history is linearizable"},
		{"NewKeyOnRefused", kv.Bugs{NewKeyOnRefused: true}, "every acknowledged write indexed once"},
		{"NoWriteDeadline", kv.Bugs{NoWriteDeadline: true}, ""},
	}
	// Every sweep first, then the assertions: seeds run in worker
	// processes, which rerun this test up to the sweep they're for.
	o := opts
	o.DeterminismChecks = -1
	reps := make([]dsttest.Report, len(plants))
	for i, p := range plants {
		reps[i] = dsttest.Sweep(t, o, setup(p.bugs))
	}
	for i, p := range plants {
		if len(reps[i].Failed) == 0 {
			t.Errorf("%s: %d seeds never caught it", p.name, reps[i].Runs)
		}
		for _, f := range reps[i].Failed {
			var fe *dsttest.FinalError
			var stuck *dsttest.StuckError
			if (p.check == "" && !errors.As(f.Err, &stuck)) || (p.check != "" && (!errors.As(f.Err, &fe) || fe.Name != p.check)) {
				t.Errorf("%s: seed %d failed, but not by its check: %v", p.name, f.Seed, f.Err)
			}
		}
	}
}
