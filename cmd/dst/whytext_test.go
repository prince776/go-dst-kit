package main

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/moment"
	"github.com/prince776/go-dst-kit/internal/why"
)

// Verifies: [why-explains-the-seed]
// Fails if: part 2's text says "needs more than one change" when the
// budget cut the range (only Tried of InRange were tried), doesn't give
// both counts, or words a drop's futures so that "without it" can be read
// as "without the fault" (the columns must be "with the change" and "as
// it was").
func TestWhyChangesWording(t *testing.T) {
	drop := why.Change{
		Kind: why.Drop, Step: 10, Fault: &why.Fault{Kind: "call", N: 4, Class: "disk.x"},
		Path: "6~c4", Outcome: why.Passes, Label: why.AvoidsIt, After: 3, Without: 32, K: 32,
	}
	var b bytes.Buffer
	cs := &why.Changes{From: 5, To: 20, Range: "rise", InRange: 645, Tried: 64, Verdict: why.NeedsMore, Runs: 9}
	writeChanges(&b, WhyOutput{}, cs)
	txt := b.String()
	if strings.Contains(txt, "needs more than one") {
		t.Errorf("a cut range claims 'needs more than one change':\n%s", txt)
	}
	for _, want := range []string{"no single change among the 64 tried avoids it (645 in range"} {
		if !strings.Contains(txt, want) {
			t.Errorf("lacks %q:\n%s", want, txt)
		}
	}
	// All tried: the strong claim is fine.
	b.Reset()
	cs = &why.Changes{From: 5, To: 20, Range: "rise", InRange: 64, Tried: 64, Verdict: why.NeedsMore}
	writeChanges(&b, WhyOutput{}, cs)
	if !strings.Contains(b.String(), "needs more than one change: none of the 64 single changes") {
		t.Errorf("a full search lost its verdict:\n%s", b.String())
	}
	// A drop's futures.
	b.Reset()
	cs = &why.Changes{From: 5, To: 20, Range: "rise", InRange: 1, Tried: 1, Verdict: why.AvoidsIt, Changes: []why.Change{drop}}
	writeChanges(&b, WhyOutput{}, cs)
	txt = b.String()
	if !strings.Contains(txt, "3 of 32 with the change, 32 of 32 as it was (with the fault firing)") || strings.Contains(txt, "without it") {
		t.Errorf("the futures line reads the wrong way round:\n%s", txt)
	}
}

// Verifies: [why-needs-own-faults] [why-needs-points]
// Fails if: "what it needs" says "fails without any" or "none of its" when
// the answer has fault points that fired or faults of the reduced run's
// own; doesn't name an unsettled fault; or suggests `dst explain` for a
// fault the bundle doesn't have (one only the reduced run has).
func TestWhyNeedsWording(t *testing.T) {
	text := func(n *why.Needs) string {
		var b bytes.Buffer
		writeNeeds(&b, WhyOutput{Bundle: "B"}, n)
		return b.String()
	}
	// No numbered faults, but points fired.
	got := text(&why.Needs{Points: 7, PointNames: []string{"svc.op"}})
	if strings.Contains(got, "fails without any") || !strings.Contains(got, "fired 7 times") || !strings.Contains(got, "can't drop those yet") {
		t.Errorf("points fired:\n%s", got)
	}
	// No faults and no points: the claim stands.
	if got := text(&why.Needs{}); !strings.Contains(got, "fails without any") {
		t.Errorf("nothing fired:\n%s", got)
	}
	// Unsettled: the faults taking effect are named, and nothing says "none".
	got = text(&why.Needs{Of: 6, Dropped: 6, Rounds: 3, Path: "1~1,2", Unsettled: []why.Fault{{Kind: "event", N: 9}, {Kind: "call", N: 11}}})
	if strings.Contains(got, "none of its") || !strings.Contains(got, "fault event 9, call fault 11") || !strings.Contains(got, "not settled") {
		t.Errorf("unsettled:\n%s", got)
	}
	// A fault only the reduced run has gets no explain command.
	got = text(&why.Needs{Of: 2, Dropped: 1, Rounds: 2, Path: "3~1", Needed: []why.Fault{{Kind: "event", N: 2, Class: "x", New: true}}})
	if strings.Contains(got, "dst explain") || !strings.Contains(got, "not in the seed's run") {
		t.Errorf("a new fault:\n%s", got)
	}
}

// Verifies: [why-detects-drift]
// Fails if: dst why on a bundle whose program changed since it was written
// (the counter fixture's pause, changed by DST_DRIFT: it still fails, in
// another run) analyses it, or refuses without saying the code no longer
// plays the bundle's run and naming the first step that differs; or the
// unchanged program is refused (negative case).
func TestWhyDetectsDrift(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	dir := bundleFor(t, "TestFixtureCounter", counter)
	t.Setenv("DST_FIXTURE", "1")
	b, _ := bundle.Read(dir)
	first := 0
	for i, s := range b.Steps {
		if time.Duration(s.Time) >= 5*time.Millisecond {
			first = i + 1
			break
		}
	}
	args := []string{"why", dir, "-when-only", "-k", "2", "-grid", "2", "-dir", "."}
	var out, errw bytes.Buffer
	if code := run(args, &out, &errw); code != 0 {
		t.Fatalf("the unchanged program is refused: exit %d\n%s", code, errw.String())
	}
	t.Setenv("DST_DRIFT", "1")
	out.Reset()
	errw.Reset()
	code := run(args, &out, &errw)
	msg := errw.String()
	if code == 0 || !strings.Contains(msg, "no longer plays the bundle's run") || !strings.Contains(msg, fmt.Sprintf("first difference at step %d,", first)) || strings.Contains(out.String(), "When it became certain") {
		t.Errorf("a drifted run: exit %d, want a drift error naming step %d, no analysis:\n%s\n%s", code, first, msg, out.String())
	}
}

// Verifies: [moment-last-step]
// Fails if: a `dst explain` or `dst debug` command that dst why prints for
// a numbered fault (fault N, fault cN) or for the window's ends is refused
// by the moment resolver, in the bundle as it is and with the fault moved
// into the run's last step (the way the run of a failure at its end has
// it); or the printed lines name no command at all (vacuous).
func TestWhyPrintedCommandsResolve(t *testing.T) {
	dir := bundleForOpts(t, "TestFixturePoison", poisonOpts, poison)
	b, err := bundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	cmdRe := regexp.MustCompile(`dst (?:explain|debug) \S+ ('[^']*'|\d+)`)
	check := func(b *bundle.Bundle, label string) {
		n := &why.Needs{Of: 2, Dropped: 0, Rounds: 1}
		o := WhyOutput{Bundle: "B", NeededAt: map[string]uint64{}}
		for _, e := range b.Events {
			if m := whyCallRe.FindStringSubmatch(e.Msg); m != nil {
				var k int
				fmt.Sscan(m[1], &k)
				n.Needed = append(n.Needed, why.Fault{Kind: "call", N: k, Class: "x"})
			} else if m := whyEventRe.FindStringSubmatch(e.Msg); m != nil {
				var k int
				fmt.Sscan(m[1], &k)
				n.Needed = append(n.Needed, why.Fault{Kind: "event", N: k, Class: "x"})
			}
		}
		var out bytes.Buffer
		writeNeeds(&out, o, n)
		fmt.Fprintf(&out, "look there: dst explain B %d; dst debug B %d\n", b.Manifest.Failure.Step, 1)
		cmds := cmdRe.FindAllStringSubmatch(out.String(), -1)
		if len(cmds) < 2 {
			t.Fatalf("%s: only %d commands in:\n%s", label, len(cmds), out.String())
		}
		for _, c := range cmds {
			m := strings.Trim(c[1], "'")
			if _, err := moment.Resolve(b, m, 0); err != nil {
				t.Errorf("%s: dst why prints %q, which doesn't resolve: %v", label, c[0], err)
			}
		}
	}
	check(b, "as written")
	// The same bundle with every fault event moved into the last step.
	last := uint64(len(b.Steps))
	for i := range b.Events {
		if whyCallRe.MatchString(b.Events[i].Msg) || whyEventRe.MatchString(b.Events[i].Msg) {
			b.Events[i].Step = last
		}
	}
	check(b, "faults in the last step")
}
