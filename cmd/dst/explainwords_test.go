package main

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dsttest/check"
	"github.com/prince776/go-dst-kit/internal/bundle"
)

// A linearizability report from the real checker: 30 operations of two
// clients in turn, put then get, and the get at index 14 reads a value
// nobody wrote.
func linearReport(t *testing.T) string {
	t.Helper()
	var ops []check.Op[check.KVInput, check.KVOutput]
	for i := 0; i < 30; i++ {
		at := time.Duration(i) * time.Millisecond
		if i%2 == 0 {
			ops = append(ops, check.Op[check.KVInput, check.KVOutput]{Client: 0, Call: at, Return: at + 100*time.Microsecond,
				Input: check.KVInput{Op: check.KVPut, Key: "x", Value: fmt.Sprint("v", i)}})
			continue
		}
		out := check.KVOutput{Value: fmt.Sprint("v", i-1), Found: true}
		if i == 15 {
			out.Value = "never written"
		}
		ops = append(ops, check.Op[check.KVInput, check.KVOutput]{Client: 1, Call: at, Return: at + 100*time.Microsecond,
			Input: check.KVInput{Op: check.KVGet, Key: "x"}, Output: out})
	}
	err := check.Linearizable(check.KVModel(), ops, check.Options{}).Err()
	if err == nil {
		t.Fatal("the history is linearizable")
	}
	return err.Error()
}

// Verifies: [explain-failure-says-where-it-is]
// Fails if: explain's text for a linearizability failure prints the whole
// history (every operation, as the report has it), instead of the
// operations around the violating one with a pointer to the whole
// report; if it drops the violating operation, or marks another; or if
// the violating operation's times are not given as moments that `dst
// explain DIR t=...` takes. (A message that is no such report must come
// back as it was.)
func TestExplainCutsALongHistory(t *testing.T) {
	msg := linearReport(t)
	if n := strings.Count(msg, "client "); n < 30 {
		t.Fatalf("the report has %d client lines, want the 30 operations at least:\n%s", n, msg)
	}
	var out bytes.Buffer
	writeExplanation(&out, Explanation{Test: "T", Path: "1", Kind: "final", Check: "lin", Message: msg, Step: 60, Time: "20s", dir: "/b/T/1", Workers: []Goroutine{}})
	text := out.String()
	if n := strings.Count(text, "client "); n > 14 {
		t.Errorf("the text has %d client lines for a violation among 30 operations:\n%s", n, text)
	}
	for _, want := range []string{
		"never written",                 // the violating operation
		"<- no order places this one",   // marked
		"earlier operations",            // what was cut says so
		"later operations",              //
		"dst explain -json /b/T/1",      // where the whole report is
		"as moments: t=15ms, t=15.1ms",  // times a moment takes
		"(dst explain /b/T/1 t=15ms)",   //
		"the longest valid order found", // the header stays
		"No valid order can place this", //
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the text lacks %q:\n%s", want, text)
		}
	}
	if strings.Count(text, "no order places this one") != 1 {
		t.Errorf("the mark is on %d lines:\n%s", strings.Count(text, "no order places this one"), text)
	}
	// Not a report: unchanged, and no pointer to a report that isn't cut.
	out.Reset()
	writeExplanation(&out, Explanation{Test: "T", Path: "1", Kind: "fail", Message: "plain failure", Workers: []Goroutine{}})
	if strings.Contains(out.String(), "cut to the operations") || !strings.Contains(out.String(), "plain failure") {
		t.Errorf("a plain message:\n%s", out.String())
	}
	// The JSON's message is the whole report: -json is where the pointer goes.
	if x := explain(&bundle.Bundle{Manifest: bundle.Manifest{Failure: bundle.Failure{Message: msg}}}, time.Second, 3); x.Message != msg {
		t.Errorf("explain's message was changed")
	}
}

// Verifies: [explain-failure-says-where-it-is]
// Fails if: explain at a moment before the failure prints the failure
// as "the run's failure" (the check's whole message, its state at the end
// of the run, shown at a moment long before it), instead of saying the run
// fails later, at which step and time, with the message's first line only
// and where the rest is; or, when the moment is at or after the failing
// step, calls it "later".
func TestMomentSaysTheRunFailsLater(t *testing.T) {
	msg := "final check \"state\" failed: n1: Candidate term 67\nn2: Leader term 66\nn3: Follower term 66"
	x := Explanation{Test: "T", Path: "1", Moment: "7.9s", MomentIs: "t", Step: 400, Time: "7.9s", Message: msg, FailStep: 9000, FailTime: "25s", dir: "/b/T/1", Next: "a/x#1"}
	var out bytes.Buffer
	writeCluster(&out, x)
	text := out.String()
	for _, want := range []string{
		"the run fails later, at step 9000 (25s): final check \"state\" failed: n1: Candidate term 67\n",
		"(the whole message: dst explain -json /b/T/1, its \"message\")",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "n2: Leader term 66") || strings.Contains(text, "the run's failure") {
		t.Errorf("the later state is shown as this moment's:\n%s", text)
	}
	x.Step = 9000
	out.Reset()
	writeCluster(&out, x)
	if !strings.Contains(out.String(), "the run's failure: final check") || strings.Contains(out.String(), "fails later") {
		t.Errorf("at the failing step:\n%s", out.String())
	}
	// A one-line message has no pointer.
	x.Step, x.Message = 400, "boom"
	out.Reset()
	writeCluster(&out, x)
	if strings.Contains(out.String(), "whole message") {
		t.Errorf("a one-line message points to the rest:\n%s", out.String())
	}
}

// Verifies: [explain-condenses-truthfully]
// Fails if: a watch that was turned off for a value that differed when read
// twice (or a panic) still shows a value at a moment after it was turned
// off; if it doesn't say since which step and why; if the same watch
// before that step shows its value; or if a watch that was never off is
// touched.
func TestOffWatchSaysSo(t *testing.T) {
	b := &bundle.Bundle{Events: []bundle.Event{
		{Step: 5, Kind: "user", Msg: `dsttest: warning: Watch("keys") returned [a b], then [b a], at one step: x (after step 5): the watch is off from there`, Attrs: map[string]string{"name": "keys"}},
		{Step: 9, Kind: "user", Msg: `dsttest: warning: Watch("p") panicked: boom (after step 9): the watch is off from there`, Attrs: map[string]string{"name": "p"}},
	}}
	vals := map[string]string{"keys": "[a b c]", "p": "3", "count": "7"}
	got := watchesAt(b, vals, 20)
	if got["keys"] != "(off since step 5: its value differed when read twice)" || got["p"] != "(off since step 9: it panicked)" || got["count"] != "7" {
		t.Errorf("after both: %v", got)
	}
	if got := watchesAt(b, vals, 5); got["keys"] != "[a b c]" {
		t.Errorf("at step 5 (it is turned off after step 5's end): %v", got)
	}
	if got := watchesAt(b, vals, 6); got["keys"] == "[a b c]" {
		t.Errorf("at step 6 the watch still shows a value: %v", got)
	}
	if vals["keys"] != "[a b c]" {
		t.Error("the caller's map was changed")
	}
}

// Verifies: [explain-condenses-truthfully]
// Fails if: consecutive changes of one watch (one per millisecond of a
// progress quantity) are listed one by one in a goroutine's recent
// events, pushing out what it did; if they aren't one line saying from
// which value to which, over how many changes and which steps; if the
// merge crosses another kind of event (a log line between two changes
// splits the run); or if another watch's changes between them break the
// run.
func TestRecentEventsCollapseAWatchesChanges(t *testing.T) {
	var evs []bundle.Event
	evs = append(evs, bundle.Event{Step: 1, Kind: "user", Msg: "started", Goroutine: "g"})
	for i := 0; i < 400; i++ {
		evs = append(evs, bundle.Event{Step: uint64(10 + i), Kind: "watch", Goroutine: "g", Msg: fmt.Sprintf("watch: progress ms without a leader: %d -> %d", i, i+1),
			Attrs: map[string]string{"name": "progress ms without a leader", "old": fmt.Sprint(i), "new": fmt.Sprint(i + 1)}})
		evs = append(evs, bundle.Event{Step: uint64(10 + i), Kind: "watch", Goroutine: "g", Msg: fmt.Sprintf("watch: term: %d -> %d", i, i+1), Attrs: map[string]string{"name": "term", "old": fmt.Sprint(i), "new": fmt.Sprint(i + 1)}})
	}
	evs = append(evs, bundle.Event{Step: 900, Kind: "user", Msg: "elected", Goroutine: "g"})
	evs = append(evs, bundle.Event{Step: 901, Kind: "watch", Goroutine: "g", Msg: "watch: term: y -> z", Attrs: map[string]string{"name": "term", "old": "y", "new": "z"}})
	got := lastEvents(evs, allIdx(evs), 5)
	var lines []string
	for _, e := range got {
		lines = append(lines, line(e))
	}
	text := strings.Join(lines, "\n")
	if len(got) != 5 {
		t.Fatalf("want the log line, 2 merged watches, the log line and one change, got %d:\n%s", len(got), text)
	}
	for _, want := range []string{
		"progress ms without a leader: 0 -> 400 over 400 changes, steps 10-409",
		"term: 0 -> 400 over 400 changes, steps 10-409",
		"elected",
		"term: y -> z",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
	// The input is not changed.
	if evs[1].Msg != "watch: progress ms without a leader: 0 -> 1" {
		t.Errorf("an input event was rewritten: %q", evs[1].Msg)
	}
	// One change alone is left as it was.
	if one := lastEvents(evs, []int{0, 1}, 5); one[1].Msg != evs[1].Msg {
		t.Errorf("a single change was reworded: %q", one[1].Msg)
	}
}

func allIdx(evs []bundle.Event) []int {
	var idx []int
	for i := range evs {
		idx = append(idx, i)
	}
	return idx
}

// Verifies: [explain-condenses-truthfully]
// Fails if: changes of one watch that are not one chain are merged into
// "A -> B over N changes": two 1 -> 0 changes of one goroutine with the
// watch rising in between by other goroutines (ch6 seed 6: "1 -> 0 over 2
// changes, steps 16015-23117"), a run broken by another goroutine's
// change of the watch though the values chain, or fewer than 3 changes.
func TestRecentEventsDontMergeWhatIsNotOneChain(t *testing.T) {
	w := func(step uint64, g, old, new string) bundle.Event {
		return bundle.Event{Step: step, Kind: "watch", Goroutine: g, Msg: "watch: n: " + old + " -> " + new, Attrs: map[string]string{"name": "n", "old": old, "new": new}}
	}
	for name, evs := range map[string][]bundle.Event{
		"ch6: two falls with a rise between":                    {w(16015, "g", "1", "0"), w(16016, "h", "0", "2"), w(16017, "h", "2", "1"), w(23117, "g", "1", "0")},
		"values chain but another goroutine changed it between": {w(1, "g", "0", "1"), w(2, "h", "1", "2"), w(3, "h", "2", "1"), w(4, "g", "1", "2"), w(5, "g", "2", "3")},
		"two changes alone":                                     {w(1, "g", "0", "1"), w(2, "g", "1", "2")},
	} {
		var idx []int
		for i, e := range evs {
			if e.Goroutine == "g" {
				idx = append(idx, i)
			}
		}
		for _, e := range lastEvents(evs, idx, 10) {
			if strings.Contains(e.Msg, " over ") {
				t.Errorf("%s: merged: %q", name, e.Msg)
			}
		}
		if got := lastEvents(evs, idx, 10); len(got) != len(idx) {
			t.Errorf("%s: %d events listed, want %d", name, len(got), len(idx))
		}
	}
	// A real chain of 3 by one goroutine, with nobody else between, merges.
	evs := []bundle.Event{w(1, "g", "0", "1"), w(2, "g", "1", "2"), w(3, "g", "2", "3")}
	if got := lastEvents(evs, []int{0, 1, 2}, 10); len(got) != 1 || !strings.Contains(got[0].Msg, "0 -> 3 over 3 changes, steps 1-3") {
		t.Errorf("a chain of 3: %+v", got)
	}
}

// Verifies: [explain-condenses-truthfully]
// Fails if: the active faults of one event are printed one line per
// directed link; a partition isn't one line naming its two sides "A | B, C
// (both ways)", the smaller side first; a one-way cut isn't said to be one
// way; events with different numbers are merged; faults with no number are
// merged; or a set of links that isn't a cut between two sides is
// dropped.
func TestFaultsActiveGroupsAPartition(t *testing.T) {
	var fs []ActiveFault
	cut := func(a, b string) {
		fs = append(fs, ActiveFault{N: 2, Fault: "link.cut", What: "cut", Target: a + ">" + b, From: "3s", To: "still"})
	}
	for _, o := range []string{"kv2", "test", "index"} {
		cut("kv", o)
		cut(o, "kv")
	}
	fs = append(fs, ActiveFault{N: 3, Fault: "link.cut", What: "cut", Target: "a>b", From: "3s", To: "still"})
	fs = append(fs, ActiveFault{N: 4, Fault: "link.cut", What: "cut", Target: "p>q", From: "3s", To: "still"}, ActiveFault{N: 4, Fault: "link.cut", What: "cut", Target: "p>r", From: "3s", To: "still"})
	fs = append(fs, ActiveFault{Fault: "link.slow", What: "slow", Target: "x>y", From: "1s", To: "still"}, ActiveFault{Fault: "link.slow", What: "slow", Target: "y>x", From: "1s", To: "still"})
	fs = append(fs, ActiveFault{N: 5, Fault: "link.cut", What: "cut", Target: "m>n", From: "3s", To: "still"}, ActiveFault{N: 5, Fault: "link.cut", What: "cut", Target: "n>o", From: "3s", To: "still"})
	var out bytes.Buffer
	writeCluster(&out, Explanation{Test: "T", Path: "1", Moment: "7", MomentIs: "x", Faults: fs, Next: "a/b#1"})
	text := out.String()
	for _, want := range []string{
		"cut kv | index, kv2, test (both ways) since 3s (link.cut, event 2)\n",
		"cut a>b since 3s (link.cut, event 3)\n",
		"cut p -> q, r (one way) since 3s (link.cut, event 4)\n",
		"slow x>y since 1s (link.slow)\n", // no number: not merged
		"slow y>x since 1s (link.slow)\n",
		"cut m>n, n>o since 3s (link.cut, event 5)\n", // not a cut between sides: listed
	} {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
	if n := strings.Count(text, "event 2"); n != 1 {
		t.Errorf("event 2 on %d lines:\n%s", n, text)
	}
}

// Verifies: [explain-end-reports-look-at-their-sites]
// Fails if: the look-first of a failure reported at the run's end (a
// Final check, a detector's report) is taken from the failing step: the
// harness's main goroutine, "resumed here" frames, an empty list; if a
// detector's report's file:line sites (lock orders, leaks, a race's
// stacks) aren't listed in the report's order with the kit's own frames
// left out; or if a check's own site, the sites its message names and the
// last watch changes aren't what a Final's look-first is.
func TestEndReportsLookWhereTheyPoint(t *testing.T) {
	race := "data race: read by x (c.go:5) vs write by x (c.go:5)\n" +
		"  Read at 0x1 by goroutine 14:\n    example.com/m/s.(*counter).serve\n        /w/s/c.go:5\n" +
		"    example.com/m/s.TestRace.func1.1\n        /w/s/r_test.go:17\n" +
		"    github.com/prince776/go-dst-kit/dsttest.(*Harness).Go.func1\n        /k/dsttest/harness.go:253\n" +
		"  Previous write at 0x1 by goroutine 15:\n    example.com/m/s.(*counter).serve\n        /w/s/c.go:5\n"
	lock := "1. lock order inversion: cycle: L0 -> L1, first taken by test/w#1 at example.com/m/s.T.func1.1 (/w/s/l_test.go:17); L1 -> L0, first taken by test/w#2 at example.com/m/s.T.func1.2 (/w/s/l_test.go:24)"
	for _, c := range []struct {
		kind, msg string
		want      []string
	}{
		{"race", race, []string{"/w/s/c.go:5", "/w/s/r_test.go:17"}},
		{"lockorder", lock, []string{"/w/s/l_test.go:17", "/w/s/l_test.go:24"}},
	} {
		b := &bundle.Bundle{Manifest: bundle.Manifest{Failure: bundle.Failure{Kind: c.kind, Message: c.msg, Step: 17, Task: "test/main#0"}},
			Stacks: "== the failing goroutine\ngoroutine 1 [running]:\nexample.com/m/s.Other(...)\n\t/w/s/other.go:9 +0x1\n"}
		x := explain(b, time.Second, 3)
		var got []string
		for _, s := range x.Sources {
			got = append(got, s.At)
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: look first %v, want %v", c.kind, got, c.want)
		}
		if !x.EndReport || !strings.Contains(x.Note, "the failing step is the report's, not the cause's") {
			t.Errorf("%s: note %q", c.kind, x.Note)
		}
	}
	// A Final: the check, the message's sites, then the last watch changes.
	b := &bundle.Bundle{
		Manifest: bundle.Manifest{Failure: bundle.Failure{Kind: "final", Check: "c", Site: "/w/s/c_test.go:40", Step: 60, Task: "test/main#0",
			Message: "final check \"c\" failed: bad at example.com/m/s.verify (/w/s/v.go:12)"}},
		Events: []bundle.Event{
			{Step: 3, Kind: "watch", Goroutine: "g", Msg: "watch: n: 0 -> 1", Attrs: map[string]string{"name": "n", "old": "0", "new": "1"}},
			{Step: 8, Kind: "watch", Goroutine: "g", Msg: "watch: n: 1 -> 2", Attrs: map[string]string{"name": "n", "old": "1", "new": "2"}},
			{Step: 7, Kind: "watch", Goroutine: "h", Msg: "watch: m: a -> b", Attrs: map[string]string{"name": "m", "old": "a", "new": "b"}},
			{Step: 60, Kind: "check", Msg: "failed"},
		}}
	x := explain(b, time.Second, 3)
	var got []string
	for _, s := range x.Sources {
		got = append(got, s.At)
	}
	if want := "/w/s/c_test.go:40 /w/s/v.go:12 step 7 step 8"; strings.Join(got, " ") != want {
		t.Errorf("final: look first %v, want %q", got, want)
	}
	if !strings.Contains(x.Note, "the check ran after the run (at step 60); the failing step is the check's, not the cause's") {
		t.Errorf("final note: %q", x.Note)
	}
	// Not an end report: nothing changes.
	b.Manifest.Failure.Kind = "always"
	if x := explain(b, time.Second, 3); x.EndReport || x.Note != "" {
		t.Errorf("an Always is no end report: %+v", x.Note)
	}
}

// Verifies: [trace-says-datagrams-are-not-events]
// Fails if: dst trace -h, whose -kind net doesn't list datagrams' sends
// and deliveries (they are in the bundle's links, and show in explain as a
// waker), doesn't say so: a person sees only "heal" under -kind net and
// concludes no datagram was sent.
func TestTraceHelpSaysWhereDatagramsAre(t *testing.T) {
	var out, errw bytes.Buffer
	if code := run([]string{"trace", "-h"}, &out, &errw); code != 0 {
		t.Fatalf("exit %d: %s", code, errw.String())
	}
	if !strings.Contains(out.String(), "datagrams' sends and deliveries are not events here: a goroutine woken by one says so in dst explain") {
		t.Errorf("trace -h:\n%s", out.String())
	}
}

// Verifies: [explain-condenses-truthfully]
// Fails if a goroutine's events A1 (watch a), B1 (watch b), A2 (watch a:
// old is A1's new) are listed in any order but the one they happened in:
// a chain shorter than three changes stays at its events' own positions.
func TestRecentEventsKeepShortChainsInOrder(t *testing.T) {
	w := func(step uint64, name, old, new string) bundle.Event {
		return bundle.Event{Step: step, Kind: "watch", Goroutine: "g", Msg: fmt.Sprintf("watch: %s: %s -> %s", name, old, new),
			Attrs: map[string]string{"name": name, "old": old, "new": new}}
	}
	evs := []bundle.Event{w(1, "a", "0", "1"), w(2, "b", "0", "1"), w(3, "a", "1", "2")}
	got := lastEvents(evs, allIdx(evs), 10)
	var steps []uint64
	for _, e := range got {
		steps = append(steps, e.Step)
	}
	if !slices.Equal(steps, []uint64{1, 2, 3}) {
		t.Errorf("events listed at steps %v, want [1 2 3] (as they happened)", steps)
	}
}
