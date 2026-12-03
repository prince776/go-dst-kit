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
		t.Error("failed") // and Error doesn't stop the test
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

func TestStops(t *testing.T) {
	rep := dsttest.Sweep(dsttest.Options{}, setup)
	if rep.Failed() {
		t.Fatalf("failed") // want `the test stops on an earlier run's result before a later run: in a sweep's worker the earlier reports are empty.*\[run-order\]`
	}
	if !rep.Failed() {
		t.Errorf("passed") // Error doesn't stop the test: fine
	}
	if rep.Seeds() == 0 {
		t.Log("none")
	} else {
		t.SkipNow() // want `the test stops on an earlier run's result before a later run`
	}
	if rep.Failed() {
		return // want `the test stops on an earlier run's result before a later run`
	}
	if testing.Short() {
		t.Fatal("short") // a condition reading no result: fine
	}
	t.Run("sub", func(t *testing.T) {
		if rep.Failed() {
			t.Fatal("x") // a subtest's stop: the parent's later run still happens: fine
		}
	})
	rep2 := dsttest.Sweep(dsttest.Options{}, setup)
	if rep2.Failed() {
		t.Fatal("failed") // no run after it: fine
	}
}

func mustFail(t *testing.T, rep dsttest.Report) {
	if !rep.Failed() {
		t.Fatalf("the bug must be caught")
	}
}

func logIt(t *testing.T, rep dsttest.Report) { t.Log(rep.Seeds()) }

func TestHelperStops(t *testing.T) {
	mustFail(t, dsttest.Sweep(dsttest.Options{}, setup)) // want `mustFail \(it stops the test at order_test.go:\d+\) gets an earlier run's result and can stop the test before a later run.*\[run-order\]`
	rep := dsttest.Sweep(dsttest.Options{}, setup)
	logIt(t, rep)    // a helper that doesn't stop: fine
	mustFail(t, rep) // want `mustFail \(it stops the test at`
	rep2 := dsttest.Sweep(dsttest.Options{}, setup)
	mustFail(t, rep2) // no run after it: fine
}
