package dsttest

import (
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// Verifies: [race-testing-field]
// Fails if: this Go's testing.T lacks what race detection's verdict
// writes (testing.common's lastRaceErrors, an atomic.Int64, and parent,
// a *common: a Go upgrade breaks this test, not users), or the check
// passes a T without them (the negative cases), or a sweep asking for
// race detection with such a T runs a seed, or fails without the
// message, or panics. (Hand-broken: raceTestingErr always "" fails the
// negative cases; newRunner without the check fails the sweep case.)
func TestRaceTestingField(t *testing.T) {
	if why := raceTestingErr(raceTestingType); why != "" {
		t.Fatalf("this Go's testing package can't host race detection's verdict: %s", why)
	}
	type common struct {
		parent         *common
		lastRaceErrors atomic.Int64
	}
	type noField struct{ parent *int }
	type wrongType struct {
		parent         *wrongType
		lastRaceErrors int64
	}
	type noParent struct{ lastRaceErrors atomic.Int64 }
	for _, c := range []struct {
		name string
		ty   reflect.Type
		want string
	}{
		{"ok", reflect.TypeOf(struct{ common }{}), ""},
		{"no common", reflect.TypeOf(struct{ x int }{}), "no field common"},
		{"no lastRaceErrors", reflect.TypeOf(struct{ common noField }{}), "lastRaceErrors"},
		{"lastRaceErrors of another type", reflect.TypeOf(struct{ common wrongType }{}), "lastRaceErrors"},
		{"no parent", reflect.TypeOf(struct{ common noParent }{}), "parent"},
	} {
		got := raceTestingErr(c.ty)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: raceTestingErr = %q, want %q", c.name, got, c.want)
		}
	}
}

// Verifies: [race-testing-field]
// Fails if: with a testing.T lacking lastRaceErrors, a sweep asking for
// race detection (in a -race build, where its seeds would run in
// workers) runs a seed or starts a worker, or panics, rather than
// failing once up front with the message and the reason. (A worker that
// got there anyway exits with the same message, never a panic.)
func TestRaceUnsupportedTestingFailsSweep(t *testing.T) {
	if !sched.RaceBuild || !execution.Supported() {
		t.Skip("race detection runs in workers of a -race build")
	}
	prev := raceTestingType
	raceTestingType = reflect.TypeOf(struct{ common struct{ parent *int } }{})
	defer func() { raceTestingType = prev }()
	ft := &fatalTB{TB: t}
	var rep Report
	ran := false
	func() {
		defer func() {
			if r := recover(); r != nil && r != ft {
				t.Errorf("the sweep panicked: %v", r)
			}
		}()
		rep = Sweep(ft, Options{Race: true, Seeds: 2, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond},
			func(h *Harness) { ran = true; h.Host("a", func(w *dst.World) {}) })
	}()
	const want = "race detection (-dst.race) isn't supported with this Go version's testing package: testing.common has no field lastRaceErrors"
	if !strings.Contains(ft.fatal, want) || !strings.Contains(ft.fatal, "(checked before any seed or worker starts)") {
		t.Errorf("the sweep did not fail up front with %q: fatal=%q", want, ft.fatal)
	}
	if ran || len(rep.Failed) > 0 {
		t.Errorf("a seed ran (setup called %v, %d seeds failed)", ran, len(rep.Failed))
	}
}
