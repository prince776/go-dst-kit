//go:build race

package dsttest

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest/internal/openedprog"
	"github.com/prince776/go-dst-kit/internal/racecorpus/raceprog"
)

// openedRaceProg is a program on host "app" using a fake that registers
// its readers with dst.Opened (openedfake, a non-test package) behind
// dst.Call on a service host "blob". kind: "leak" (the error path drops
// the reader), "closed" (its twin), "leak-racy" (the leak, and two
// goroutines of the program racing on a counter).
func openedRaceProg(kind string) func(h *Harness) {
	return func(h *Harness) {
		rg := newRig('B', true, time.Millisecond)
		rg.svcHost = h.Service("blob", func(w *dst.World) { w.Sleep(time.Hour) })
		h.Host("app", func(w *dst.World) {
			st := rg.store(w)
			_ = openedprog.ReadFirst(bgCtx(w), st, "k1", kind != "closed")
			if kind == "leak-racy" {
				c := &raceprog.Counter{}
				raceprog.Pair(w, func() { raceprog.Bump(c) }, func() { raceprog.Bump(c) })
			}
			w.Sleep(time.Hour)
		})
	}
}

// Verifies: [opened-race]
// Fails if: with leak tracking and race detection on together, a reader a
// service host's fake hands out through dst.Opened and the program drops
// is not reported as a leak at the program's line, or the run reports a
// race; its closing twin fails, or recorded no close; or a program race in
// the same seed as the leak isn't reported beside it.
// (Hand-broken: Opened returning the zero Tracker under race detection:
// the leak goes unreported.)
func TestOpenedWithRace(t *testing.T) {
	needRaceWorkers(t)
	opts := raceVerdictOpts
	opts.Leaks = true
	// Every runner first: a worker runs the test function again up to its
	// runner, and a check failing in it before then ends the worker.
	res := map[string]Result{}
	for _, kind := range []string{"leak", "closed", "leak-racy"} {
		r := newRunner(t, opts, openedRaceProg(kind))
		res[kind] = r.Run([]Path{{Seed: 1}}, variant{})[0]
		r.Close()
	}
	var re *RaceError
	leak := res["leak"]
	le := asLeak(leak.Err)
	if le == nil {
		t.Fatalf("the dropped reader: got %v, want a leak", leak.Err)
	}
	for _, want := range []string{`blob reader "k1"`, "host app", "openedprog.ReadFirst"} {
		if !strings.Contains(le.Message, want) {
			t.Errorf("the leak report lacks %q:\n%s", want, le.Message)
		}
	}
	if errors.As(leak.Err, &re) {
		t.Errorf("the dropped reader: a race was reported too:\n%v", leak.Err)
	}
	closed := res["closed"]
	if closed.Err != nil {
		t.Errorf("the closing twin failed: %v", closed.Err)
	}
	if !closed.leaks.On || closed.leaks.Closed < 1 {
		t.Errorf("the closing twin recorded no close (%+v): it checks nothing", closed.leaks)
	}
	both := res["leak-racy"]
	if asLeak(both.Err) == nil || !errors.As(both.Err, &re) || !strings.Contains(re.Report, "raceprog.Bump") {
		t.Errorf("a leak and a program race in one seed: got %v, want both", both.Err)
	}
}
