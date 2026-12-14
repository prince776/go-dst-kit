package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/why"
)

// Verifies: [why-explains-the-seed]
// The poison fixture (a user-written device's per-call fault poisons the
// run when it fires): Fails if dst why -json on its bundle doesn't say
// "certain after the window" with a window holding the step the first
// poison call fault fired in (as the bundle's event log has it), whose
// events include that call fault's line; doesn't name that call fault as
// all the failure needs, at that step; reports runs or time of zero;
// part 2 didn't try dropping that call fault at that step, or counts
// more tried than were in its range, or its text doesn't name the drop;
// or the text form with -when-only doesn't show the verdict, the curve
// and the call fault in the window, or shows "what it needs" or part 2.
func TestWhyExplainsTheSeed(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary, about 400 runs")
	}
	dir := bundleForOpts(t, "TestFixturePoison", poisonOpts, poison)
	t.Setenv("DST_FIXTURE", "1")
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	var step uint64
	var n string
	for _, e := range b.Events {
		if m := whyCallRe.FindStringSubmatch(e.Msg); m != nil && strings.Contains(e.Msg, "fixture.poison") {
			step, n = e.Step, m[1]
			break
		}
	}
	if step == 0 {
		t.Fatalf("no poison call fault in the bundle's events")
	}
	var out, errw bytes.Buffer
	if code := run([]string{"why", dir, "-json", "-dir", "."}, &out, &errw); code != 0 {
		t.Fatalf("why: exit %d\n%s", code, errw.String())
	}
	var o WhyOutput
	if err := json.Unmarshal(out.Bytes(), &o); err != nil {
		t.Fatal(err)
	}
	w := o.Curve.Window
	if o.Curve.Verdict != why.CertainAfter || w == nil || !(w.From < step && step <= w.To) {
		t.Fatalf("poison call fault %s at step %d; verdict %q, window %+v", n, step, o.Curve.Verdict, w)
	}
	found := false
	for _, e := range o.WindowEvents {
		found = found || e.Step == step && strings.Contains(e.Msg, "call fault "+n+" ")
	}
	if !found {
		t.Errorf("the window's events lack call fault %s: %+v", n, o.WindowEvents)
	}
	if o.Needs == nil || len(o.Needs.Needed) != 1 || o.Needs.Needed[0].Kind != "call" || fmt.Sprint(o.Needs.Needed[0].N) != n || o.NeededAt["call "+n] != step {
		t.Errorf("needs %+v at %v, want call fault %s at step %d", o.Needs, o.NeededAt, n, step)
	}
	if o.Runs == 0 || o.WallNS == 0 {
		t.Errorf("runs %d, wall %d", o.Runs, o.WallNS)
	}
	cs := o.Changes
	tried := false
	if cs != nil {
		for _, ch := range cs.Changes {
			tried = tried || ch.Kind == why.Drop && ch.Fault.Kind == "call" && fmt.Sprint(ch.Fault.N) == n && ch.Step == step && strings.HasSuffix(ch.Path, "~c"+n)
		}
	}
	if cs == nil || !tried || cs.Tried == 0 || cs.Tried > cs.InRange || cs.Runs == 0 || cs.Verdict == "" {
		t.Errorf("part 2 %+v: dropping call fault %s (step %d) not tried", cs, n, step)
	}
	// The text form of part 2.
	out.Reset()
	errw.Reset()
	if code := run([]string{"why", dir, "-k", "4", "-trials", "6", "-dir", "."}, &out, &errw); code != 0 {
		t.Fatalf("why -trials 6: exit %d\n%s", code, errw.String())
	}
	txt := out.String()
	for _, want := range []string{"What single change avoids it (steps ", fmt.Sprintf("without call fault %s (fixture.poison, step %d)", n, step)} {
		if !strings.Contains(txt, want) {
			t.Errorf("the text lacks %q:\n%s", want, txt)
		}
	}
	// The text form.
	out.Reset()
	errw.Reset()
	if code := run([]string{"why", dir, "-when-only", "-dir", "."}, &out, &errw); code != 0 {
		t.Fatalf("why -when-only: exit %d\n%s", code, errw.String())
	}
	txt = out.String()
	for _, want := range []string{"certain after steps", fmt.Sprintf("call fault %s at", n), "same way", "from the start (step 0"} {
		if !strings.Contains(txt, want) {
			t.Errorf("the text lacks %q:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "What it needs") || strings.Contains(txt, "What single change") {
		t.Errorf("-when-only printed what it needs or what single change avoids it")
	}
}
