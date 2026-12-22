package dsttest

import (
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// Verifies: [fault-names-checked]
// Fails if: a sweep whose Mix enables a mistyped fault passes, or its
// error doesn't name it and the fault meant; a fault point enabled by name
// or family stays quiet, another point fails beside it, or the sweep that
// reached it fails; one no seed reached passes; a point turned Off by name
// fails; a single run fails for a name; or a sweep of one seed does for
// a point's, or doesn't for a mistyped fault's.
func TestFaultNamesChecked(t *testing.T) {
	opts := func(mix fault.Mix) Options {
		return Options{Seeds: 20, Parallel: 1, Faults: mix, FaultPhase: 200 * time.Millisecond, RecoveryPhase: 10 * time.Minute, DeterminismChecks: -1}
	}
	setup := func(h *Harness) {
		h.Go(func(w *dst.World) {
			for range 100 {
				for _, p := range []string{"objstore.put", "objstore.get", "mail.send"} {
					dst.Do(w, p, func() error { return nil })
				}
				w.Sleep(time.Millisecond)
			}
		})
	}
	sweep := func(mix fault.Mix) Report {
		rep := Sweep(t, opts(mix), setup)
		if len(rep.Failed) > 0 {
			t.Fatal(rep.Failed[0].Err)
		}
		return rep
	}

	rep := sweep(fault.Enable("host.powerloss", "host.pause"))
	if rep.OK() || len(rep.NeverHappened) != 1 {
		t.Fatalf("a mistyped fault: OK %v, %q", rep.OK(), rep.NeverHappened)
	}
	if msg := neverMsg(rep.NeverHappened[0]); !strings.Contains(msg, `enables "host.powerloss"`) || !strings.Contains(msg, `did you mean "host.power-loss"?`) {
		t.Errorf("the mistyped fault's error: %s", msg)
	}
	if n := emptySweepNotes(Report{Runs: 1, requires: rep.requires}, false); len(n) != 1 {
		t.Errorf("a pattern counts as a behaviour the test requires: %q", n)
	}
	if r := RunSeed(1, opts(fault.Enable("host.powerloss")), setup, nil); r.Err != nil {
		t.Errorf("a single run failed for a name: %v", r.Err)
	}

	for _, c := range []struct {
		mix  fault.Mix
		want string // the points that fail
	}{
		{fault.Enable("objstore.put"), "objstore.put"},
		{fault.Enable("objstore"), "objstore.get objstore.put"},
		{fault.Enable("objstore.*").Off("objstore.get"), "objstore.put"},
		{fault.Enable(fault.Points).Off("objstore.put"), "mail.send objstore.get"},
		{fault.Enable("host.pause"), ""},
		{fault.Enable("*").Off(fault.Points, "service.outage", "points.latency"), ""},
		{fault.Enable("objstore.*").Off(fault.Points), ""},
		{fault.Enable("host.pause", "objstore.gone").Off("objstore.gone"), ""},
	} {
		rep := sweep(c.mix)
		var got []string
		for _, p := range []string{"mail.send", "objstore.get", "objstore.put"} {
			if rep.Coverage["point "+p+": fail"] > 0 {
				got = append(got, p)
			}
		}
		if s := strings.Join(got, " "); s != c.want || !rep.OK() {
			t.Errorf("%+v: points %q failed, OK %v %q; want %q", c.mix, s, rep.OK(), rep.NeverHappened, c.want)
		}
	}
	if rep := sweep(fault.Enable("objstore.delete")); rep.OK() {
		t.Error("a fault point no seed reached: the sweep passed")
	}
	for _, name := range []string{"objstore.delete", "host.powerloss"} {
		one := opts(fault.Enable(name))
		one.Seeds = 1
		if rep := Sweep(t, one, setup); rep.OK() != (name == "objstore.delete") {
			t.Errorf("a sweep of one seed with %q: OK %v", name, rep.OK())
		}
	}
}
