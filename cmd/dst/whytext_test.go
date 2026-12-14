package main

import (
	"bytes"
	"strings"
	"testing"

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
