package setupstate

import (
	"testing"

	"github.com/prince776/go-dst-kit/dsttest"
)

func setup(h *dsttest.Harness) {}

func TestOrder(t *testing.T) {
	opts := map[string]dsttest.Options{"a": {}, "b": {}}
	for _, o := range opts {
		dsttest.Sweep(o, setup) // want `a run inside a range over a map \(its order changes from one process to the next\).*range over sorted keys.*\[run-order\]`
	}
	for k := range opts {
		if k != "" {
			dsttest.Explore(opts[k], setup) // want `a run inside a range over a map`
		}
	}
	for _, o := range []dsttest.Options{{}, {}} {
		dsttest.Sweep(o, setup) // a fixed order: fine
	}
	for name, o := range opts {
		t.Run(name, func(t *testing.T) {
			dsttest.Sweep(o, setup) // a subtest per entry, each its own test function: fine
		})
	}
	t.Run("sub", func(t *testing.T) {
		for _, o := range opts {
			dsttest.Run(t, o, setup) // want `a run inside a range over a map`
		}
	})
}

// A worker's earlier calls return the reports they returned in the test's
// process, so runs and stops decided by an earlier report are fine.
func TestDecidedByReports(t *testing.T) {
	rep := dsttest.Sweep(dsttest.Options{}, setup)
	if rep.Failed() {
		dsttest.Sweep(dsttest.Options{}, setup) // fine
	} else {
		dsttest.Explore(dsttest.Options{}, setup) // fine
	}
	for i := 0; i < rep.Seeds(); i++ {
		dsttest.Run(t, dsttest.Options{}, setup) // fine
	}
	switch {
	case rep.Failed():
		dsttest.NewRunner(dsttest.Options{}).Run(setup) // fine
	}
	if !rep.Failed() {
		t.Fatalf("the bug must be caught") // fine
	}
	mustFail(t, rep) // fine
	dsttest.Sweep(dsttest.Options{}, setup)
}

func mustFail(t *testing.T, rep dsttest.Report) {
	if !rep.Failed() {
		t.Fatalf("the bug must be caught")
	}
}
