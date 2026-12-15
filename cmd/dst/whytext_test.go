package main

import (
	"bytes"
	"flag"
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
	// An "avoids it" the wall budget left unconfirmed is not worded as settled.
	b.Reset()
	unconf := drop
	unconf.Unconfirmed = true
	cs = &why.Changes{From: 5, To: 20, Range: "rise", InRange: 1, Tried: 1, Wall: true, Verdict: why.Unsettled, Changes: []why.Change{unconf}}
	writeChanges(&b, WhyOutput{}, cs)
	if txt := b.String(); strings.Contains(txt, "  avoids it:") || !strings.Contains(txt, "not confirmed") || !strings.Contains(txt, "not settled") {
		t.Errorf("an unconfirmed avoids it:\n%s", txt)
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

// whyOf is dst why's output for a hand-made bundle and answer: annotate
// and writeWhy, as the command runs them.
func whyOf(b *bundle.Bundle, a why.Answer) (WhyOutput, string) {
	o := annotate(b, "B", a)
	var out bytes.Buffer
	writeWhy(&out, o)
	return o, out.String()
}

func windowAnswer(from, to uint64, needed ...why.Fault) why.Answer {
	pt := func(step uint64, same int) why.Point {
		return why.Point{Step: step, K: 16, Same: same, Pass: 16 - same}
	}
	return why.Answer{
		Path: "8", Kind: "fail", Message: "boom", Key: "signature", Signature: "boom",
		Curve: why.Curve{F: 500, Verdict: why.CertainAfter, Points: []why.Point{pt(from, 5), pt(to, 16)},
			Window: &why.Gap{From: from, To: to, PFrom: 5.0 / 16, PTo: 1}},
		Needs: &why.Needs{Of: 1, Dropped: 1 - len(needed), Needed: needed, Rounds: 1, Path: "8~1"},
	}
}

// Verifies: [why-window-names-what-matters]
// Fails if: the window holds a numbered fault that "what it needs" shows
// isn't needed (it still fails with it dropped) and the text doesn't say
// so, still prints the "look there" line for the window or the "next
// fault" line for another fault that isn't needed; or (negative) says so
// for a needed fault (or drops its "look there"), or when "what it needs"
// wasn't asked for.
func TestWhyWindowFaultNotNeeded(t *testing.T) {
	b := &bundle.Bundle{Manifest: bundle.Manifest{Steps: 500, Failure: bundle.Failure{Step: 500}}}
	for i := range 500 {
		b.Steps = append(b.Steps, bundle.Step{Goroutine: fmt.Sprintf("h/g#%d", i%3)})
	}
	b.Events = []bundle.Event{
		{Step: 120, Kind: "fault", Msg: "inject: fault event 1 at 1s: host.power-loss on a"},
		{Step: 300, Kind: "fault", Msg: "inject: fault event 2 at 2s: link.cut a|b"},
	}
	// The window (100, 150] holds fault event 1; event 2 follows it. Nothing needed.
	o, txt := whyOf(b, windowAnswer(100, 150))
	if !strings.Contains(txt, "not the cause: fault event 1 fired in this window") || strings.Contains(txt, "look there") || strings.Contains(txt, "next fault after it") {
		t.Errorf("an unneeded fault in the window (%v):\n%s", o.WindowFaultsUnneeded, txt)
	}
	// The window's fault is needed: nothing changes.
	_, txt = whyOf(b, windowAnswer(100, 150, why.Fault{Kind: "event", N: 1, Class: "host.power-loss"}))
	if strings.Contains(txt, "not the cause") || !strings.Contains(txt, "look there") {
		t.Errorf("a needed fault in the window:\n%s", txt)
	}
	// No "what it needs" (-when-only): nothing to say about it.
	a := windowAnswer(100, 150)
	a.Needs = nil
	if _, txt = whyOf(b, a); strings.Contains(txt, "not the cause") || !strings.Contains(txt, "look there") {
		t.Errorf("-when-only:\n%s", txt)
	}
}

// Verifies: [why-window-names-what-matters]
// Fails if: a window that starts at the run's first step prints the spawn
// and clock events instead of the seed's configuration (faults, settings,
// devices) and its user lines, doesn't say the setup's draws decide it,
// or prints a "look there" line into the spawns; or (negative) a window
// later in the run is called setup.
func TestWhySetupWindow(t *testing.T) {
	b := &bundle.Bundle{Manifest: bundle.Manifest{Steps: 500, Failure: bundle.Failure{Step: 500},
		Settings: "sched uniform, probe 100ms", Devices: []string{"network: latency 3ms"},
		Faults: []bundle.Fault{{Name: "link.cut", On: true, Settings: "every 2s"}, {Name: "host.pause"}}}}
	for i := range 500 {
		b.Steps = append(b.Steps, bundle.Step{Goroutine: fmt.Sprintf("h/g#%d", i%3)})
	}
	b.Events = []bundle.Event{
		{Step: 1, Kind: "sched", Msg: "spawn h/g#1"},
		{Step: 2, Kind: "sched", Msg: "spawn h/g#2"},
		{Step: 4, Kind: "user", Msg: "spec {ProbeTimeout:1ms ProbeInterval:2ms}"},
		{Step: 5, Kind: "sched", Msg: "clock offset 3ms"},
	}
	o, txt := whyOf(b, windowAnswer(0, 30))
	for _, want := range []string{"are the run's setup", "decided by the setup's draws", "link.cut (every 2s); 1 off", "settings: sched uniform, probe 100ms", "device: network: latency 3ms", "spec {ProbeTimeout", "3 setup events left out"} {
		if !strings.Contains(txt, want) {
			t.Errorf("setup window lacks %q:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "spawn h/g#1") || strings.Contains(txt, "look there") || !o.WindowSetup {
		t.Errorf("setup window lists spawns or sends the reader to them:\n%s", txt)
	}
	if o, txt = whyOf(b, windowAnswer(100, 130)); o.WindowSetup || strings.Contains(txt, "setup's draws") {
		t.Errorf("a later window is called setup:\n%s", txt)
	}
}

// Verifies: [why-not-stable]
// Fails if: "certain from the start" is said for a curve where only some
// futures failed at step 0 without saying how many of the futures forked
// at step 0 did and that it concerns this seed's configuration (not other
// seeds'); a scripted run (every future fails at every measured step) isn't
// told "every future fails from step 0: ... look at the setup and the
// code" and part 2 says "nothing to try"; a curve that fell and rose again
// names a window or lacks the "not stable across futures" line with both
// steps; a window after a later fall isn't called weak evidence; a run
// under race detection lacks the note about the detector's reports; or
// (negative) a stable curve, or a run without race detection, gets any of
// those lines.
func TestWhyVerdictWording(t *testing.T) {
	b := &bundle.Bundle{Manifest: bundle.Manifest{Steps: 500, Failure: bundle.Failure{Step: 500}, Replay: "go test -run ^TestX$ -dst.seed=8 ."}}
	for range 500 {
		b.Steps = append(b.Steps, bundle.Step{Goroutine: "h/g#1"})
	}
	curve := func(verdict string, pts ...why.Point) why.Answer {
		a := why.Answer{Path: "8", Kind: "fail", Message: "boom", Key: "signature", Signature: "boom"}
		a.Curve = why.Curve{F: 500, Verdict: verdict, Points: pts}
		return a
	}
	pt := func(step uint64, same int) why.Point {
		return why.Point{Step: step, K: 16, Same: same, Pass: 16 - same}
	}
	// 15 of 16 at the start: certain from the start, said about this seed's configuration.
	_, txt := whyOf(b, curve(why.CertainFromStart, pt(0, 15), pt(100, 16)))
	for _, want := range []string{"certain from the start: 15 of 16 futures forked at step 0", "this seed's configuration", "says nothing about them"} {
		if !strings.Contains(txt, want) {
			t.Errorf("certain from the start lacks %q:\n%s", want, txt)
		}
	}
	// Scripted.
	a := curve(why.CertainFromStart, pt(0, 16), pt(100, 16))
	a.Changes = &why.Changes{Verdict: why.NotSearchedScripted}
	_, txt = whyOf(b, a)
	if !strings.Contains(txt, "every future fails from step 0: the failure doesn't depend on scheduling or faults; look at the setup and the code") || strings.Contains(txt, "nothing to try") || strings.Contains(txt, "certain from the start:") {
		t.Errorf("a scripted run:\n%s", txt)
	}
	// A fall and a recovery: no window.
	a = curve(why.NotStable, pt(0, 14), pt(100, 6), pt(300, 16))
	a.Curve.Unstable = &why.Gap{From: 0, To: 100, PFrom: 0.875, PTo: 0.375}
	_, txt = whyOf(b, a)
	if !strings.Contains(txt, "not stable across futures: the share of futures that fail this way fell from 14 of 16 at step 0 to 6 of 16 at step 100") || strings.Contains(txt, "certain after") || strings.Contains(txt, "look there") {
		t.Errorf("a fall and a recovery:\n%s", txt)
	}
	// A window, then a fall: weak evidence.
	a = curve(why.CertainAfter, pt(0, 0), pt(100, 16), pt(300, 6))
	a.Curve.Window = &why.Gap{From: 0, To: 100, PFrom: 0, PTo: 1}
	a.Curve.Unstable = &why.Gap{From: 100, To: 300, PFrom: 1, PTo: 0.375}
	_, txt = whyOf(b, a)
	if !strings.Contains(txt, "so the window is weak evidence") {
		t.Errorf("a window before a fall:\n%s", txt)
	}
	// Negative: stable, no race.
	a = curve(why.CertainAfter, pt(0, 0), pt(100, 16))
	a.Curve.Window = &why.Gap{From: 0, To: 100, PFrom: 0, PTo: 1}
	if _, txt = whyOf(b, a); strings.Contains(txt, "weak evidence") || strings.Contains(txt, "not stable") || strings.Contains(txt, "race detection") {
		t.Errorf("a stable curve:\n%s", txt)
	}
	// Race detection, by the replay line's flag or the failure kind.
	for _, replay := range []string{"go test -race -run ^TestX$ -dst.seed=8 .", "go test -run ^TestX$ -dst.seed=8 -dst.race ."} {
		rb := *b
		rb.Manifest.Replay = replay
		o, txt := whyOf(&rb, a)
		if !o.Race || strings.Count(txt, "race detection") != 1 || !strings.Contains(txt, "vary between runs") {
			t.Errorf("%q: race note missing or repeated:\n%s", replay, txt)
		}
	}
}

// Verifies: [why-wall-budget]
// Fails if: dst why with a wall budget that ends the search at once (-wall
// 1ns on a small fixture) prints an answer without saying it stopped,
// which part is not complete, and the command that continues with a bigger
// budget (the bundle, the flags given, -wall); marks a part complete that
// didn't run; gives that command for a search that finished; or accepts a
// negative -wall.
func TestWhyWallFlag(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a test binary")
	}
	dir := bundleFor(t, "TestFixtureCounter", counter)
	t.Setenv("DST_FIXTURE", "1")
	var out, errw bytes.Buffer
	if code := run([]string{"why", dir, "-wall", "1ns", "-k", "2", "-grid", "2", "-dir", "."}, &out, &errw); code != 0 {
		t.Fatalf("exit %d\n%s", code, errw.String())
	}
	txt := out.String()
	for _, want := range []string{"Stopped at the wall budget: this answer is partial.", "what it needs: NOT complete: not run", "to continue with a bigger budget: dst why", "-k=2", "-grid=2", "-wall 3ns"} {
		if !strings.Contains(txt, want) {
			t.Errorf("lacks %q:\n%s", want, txt)
		}
	}
	// A search that finishes says nothing about a budget.
	out.Reset()
	errw.Reset()
	if code := run([]string{"why", dir, "-wall", "10m", "-k", "2", "-grid", "2", "-when-only", "-dir", "."}, &out, &errw); code != 0 {
		t.Fatalf("exit %d\n%s", code, errw.String())
	}
	if strings.Contains(out.String(), "wall budget") || strings.Contains(out.String(), "NOT complete") {
		t.Errorf("a finished search mentions the budget:\n%s", out.String())
	}
	out.Reset()
	errw.Reset()
	if code := run([]string{"why", dir, "-wall", "-1s"}, &out, &errw); code == 0 || !strings.Contains(errw.String(), "-wall") {
		t.Errorf("a negative -wall: exit %d %s", code, errw.String())
	}
}

// Verifies: [why-wall-budget]
// Fails if dst why, for a search whose "what it needs" stopped at the run
// limit (-needs) and not at the wall budget, says it stopped at the wall
// budget or suggests -wall (never "-wall 0s"); doesn't suggest a bigger
// -needs in its place; or, for a search the wall budget stopped, stops
// suggesting a bigger -wall.
func TestWhyRerunNamesTheLimitThatStopped(t *testing.T) {
	newFS := func(args ...string) *flag.FlagSet {
		fs := flag.NewFlagSet("why", flag.ContinueOnError)
		fs.Duration("wall", 0, "")
		fs.Int("needs", 20, "")
		fs.Int("k", 16, "")
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		return fs
	}
	show := func(fs *flag.FlagSet, wall time.Duration, secs ...why.Section) (cmd, text string) {
		o := WhyOutput{Bundle: "B"}
		o.Sections = secs
		o.Rerun = rerunCommand(fs, o, wall)
		var b bytes.Buffer
		writeSections(&b, o)
		return o.Rerun, b.String()
	}
	done := why.Section{Name: "when", Complete: true}
	cmd, text := show(newFS("-needs=5"), 0, done, why.Section{Name: "needs", Limit: "needs", Note: "the run budget (-needs) ran out"})
	if strings.Contains(cmd, "-wall") || strings.Contains(text, "Stopped at the wall budget") || !strings.Contains(cmd, "-needs=15") || !strings.Contains(text, "(-needs)") {
		t.Errorf("stopped by -needs: rerun %q\n%s", cmd, text)
	}
	cmd, text = show(newFS("-k=2", "-wall=1m"), time.Minute, why.Section{Name: "when", Limit: "wall"}, why.Section{Name: "needs", Limit: "wall"})
	if !strings.Contains(cmd, "-wall 3m0s") || strings.Contains(cmd, "-needs") || !strings.Contains(text, "Stopped at the wall budget") || !strings.Contains(cmd, "-k=2") {
		t.Errorf("stopped by -wall: rerun %q\n%s", cmd, text)
	}
	cmd, _ = show(newFS(), 0, done, why.Section{Name: "needs", Limit: "wall"})
	if strings.Contains(cmd, "-wall 0s") {
		t.Errorf("rerun with no wall budget set suggests %q", cmd)
	}
}

// Verifies: [why-needs-own-faults]
// Fails if "what it needs" says "no fault of its own takes effect" for a
// search the wall budget stopped before it looked at the reduced run's own
// faults (it must say it was not checked), or stops saying it for one that
// did look.
func TestWhyNeedsOwnFaultsNotClaimedUnchecked(t *testing.T) {
	text := func(n *why.Needs) string {
		var b bytes.Buffer
		writeNeeds(&b, WhyOutput{Bundle: "B"}, n)
		return b.String()
	}
	got := text(&why.Needs{Of: 4, Dropped: 4, Rounds: 1, Path: "1~1", Wall: true, OwnUnchecked: true})
	if strings.Contains(got, "no fault of its own takes effect") || !strings.Contains(got, "was not checked") {
		t.Errorf("wall stopped before the own-faults check:\n%s", got)
	}
	got = text(&why.Needs{Of: 4, Dropped: 4, Rounds: 1, Path: "1~1"})
	if !strings.Contains(got, "no fault of its own takes effect") {
		t.Errorf("settled answer lost its claim:\n%s", got)
	}
}
