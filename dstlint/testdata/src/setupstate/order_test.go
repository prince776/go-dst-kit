package setupstate

import (
	"testing"

	"github.com/prince776/go-dst-kit/dsttest"
)

func setup(h *dsttest.Harness) {}

func TestOrder(t *testing.T) {
	rep := dsttest.Sweep(dsttest.Options{}, setup) // unconditional: fine
	if rep.Failed() {
		dsttest.Sweep(dsttest.Options{}, setup) // want `a run inside an if whose condition reads an earlier run's result: .*make every call unconditionally and in a fixed order first.*\[run-order\]`
	} else {
		dsttest.Explore(dsttest.Options{}, setup) // want `a run inside an if whose condition reads`
	}
	for i := 0; i < rep.Seeds(); i++ {
		dsttest.Run(t, dsttest.Options{}, setup) // want `a run inside a loop whose condition reads an earlier run's result`
	}
	switch {
	case rep.Failed():
		dsttest.NewRunner(dsttest.Options{}).Run(setup) // want `a run inside a switch whose cases read an earlier run's result`
	}
	opts := map[string]dsttest.Options{"a": {}, "b": {}}
	for _, o := range opts {
		dsttest.Sweep(o, setup) // want `a run inside a range over a map`
	}
	for _, o := range []dsttest.Options{{}, {}} {
		dsttest.Sweep(o, setup) // a fixed order: fine
	}
	if testing.Short() {
		dsttest.Sweep(dsttest.Options{}, setup) // the same on every run of the test: fine
	}
	if r := dsttest.Sweep(dsttest.Options{}, setup); r.Failed() { // the call is in the init: fine
		t.Fatal("failed")
	}
	for name, o := range opts {
		t.Run(name, func(t *testing.T) {
			dsttest.Sweep(o, setup) // a subtest per entry, each its own test function: fine
		})
	}
	t.Run("sub", func(t *testing.T) {
		if rep.Failed() {
			dsttest.Sweep(dsttest.Options{}, setup) // want `a run inside an if whose condition reads`
		}
	})
}
