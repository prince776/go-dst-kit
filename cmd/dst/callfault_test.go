package main

import (
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/bundle/htmlpage"
)

func callBundle() *bundle.Bundle {
	return &bundle.Bundle{
		Manifest: bundle.Manifest{Test: "T", Path: "1"},
		Events: []bundle.Event{
			{Step: 3, Time: 50, Kind: "fault", Msg: "inject: call fault 3 at 50ns: disk.x on kv/root"},
			{Step: 9, Time: 100, Kind: "fault", Msg: "inject: call fault 4 at 100ns: disk.x on kv/root"},
			{Step: 9, Time: 100, Kind: "fault", Msg: "inject: call fault 5 at 100ns: disk.y on kv/root"},
		},
		Timeline: []bundle.Entry{{Fault: "disk.x", What: "down", Target: "kv", From: 100, To: -1}},
	}
}

// Verifies: [timeline-serves-explain]
// Fails if: a band a per-call fault made is numbered 0 ("event 0") in
// explain's text, or isn't named "call fault N" with the right N (the
// latest one of its class on its target at its start), or the served page
// doesn't carry the call-fault table and click handler ("fault cN") for
// it, or its tooltip still says "#undefined".
func TestCallFaultBandsAreNamed(t *testing.T) {
	b := callBundle()
	n := callFaultNumber(b.Events, "disk.x", "kv", 100)
	if n != 4 {
		t.Fatalf("call fault number %d, want 4", n)
	}
	if got := faultBy(ActiveFault{Fault: "disk.x", Call: n}); got != " (disk.x, call fault 4)" || strings.Contains(got, "event 0") {
		t.Errorf("faultBy: %q", got)
	}
	if got := faultBy(ActiveFault{Fault: "link.cut", N: 2}); got != " (link.cut, event 2)" {
		t.Errorf("faultBy for an event: %q", got)
	}
	if got := faultBy(ActiveFault{Fault: "disk.z"}); strings.Contains(got, "event 0") {
		t.Errorf("an unnumbered fault says %q", got)
	}
	page := string(servedPage(htmlpage.Render(b), b))
	for _, want := range []string{`const CALLS={"100|disk.x|kv":4}`, "go('fault c'+cn)"} {
		if !strings.Contains(page, want) {
			t.Errorf("the served page lacks %q", want)
		}
	}
	if strings.Contains(page, "' #'+e.n") {
		t.Errorf("the tooltip still prints #undefined for a call fault's band")
	}
}
