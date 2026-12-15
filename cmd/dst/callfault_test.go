package main

import (
	"io"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/internal/bundle"
)

func callBundle() *bundle.Bundle {
	return &bundle.Bundle{
		Manifest: bundle.Manifest{Test: "T", Path: "1"},
		Events: []bundle.Event{
			{Step: 9, Time: 100, Kind: "fault", Msg: "inject: call fault 4 at 100ns: disk.x on kv/root"},
		},
		Timeline: []bundle.Entry{{Call: 4, Fault: "disk.x", What: "down", Target: "kv", From: 100, To: -1}},
	}
}

// Verifies: [timeline-serves-explain]
// Fails if: a band a per-call fault made is numbered 0 ("event 0") in
// explain's text, or isn't named "call fault N" from the entry's Call, or
// the served page's data lacks the entry's call number, or its band
// doesn't link to "fault cN" with a tooltip naming "call fault cN" (and
// not "#undefined"), or a fault event's band stops linking to "fault N".
func TestCallFaultBandsAreNamed(t *testing.T) {
	b := callBundle()
	b.Manifest.Failure.Time = 200
	x := explain(b, 0, 5)
	if len(x.Faults) != 1 || x.Faults[0].Call != 4 || x.Faults[0].N != 0 {
		t.Fatalf("explain's active faults: %+v, want one with Call 4", x.Faults)
	}
	if got := faultBy(x.Faults[0]); got != " (disk.x, call fault 4)" {
		t.Errorf("explain's text for the band: %q", got)
	}
	if got := faultBy(ActiveFault{Fault: "disk.x", Call: b.Timeline[0].Call}); got != " (disk.x, call fault 4)" || strings.Contains(got, "event 0") {
		t.Errorf("faultBy: %q", got)
	}
	if got := faultBy(ActiveFault{Fault: "link.cut", N: 2}); got != " (link.cut, event 2)" {
		t.Errorf("faultBy for an event: %q", got)
	}
	if got := faultBy(ActiveFault{Fault: "disk.z"}); strings.Contains(got, "event 0") {
		t.Errorf("an unnumbered fault says %q", got)
	}
	page := string(newTimelineServer(b, "", "", io.Discard).page)
	for _, want := range []string{
		`"call":4`,                      // the band's data carries the number
		`e.call?' call fault c'+e.call`, // the tooltip names it
		`if(e.call)r.onclick=()=>go('fault c'+e.call)`,          // the click goes to fault cN
		`else if(e.n)r.onclick=()=>go('fault '+e.n)`,            // an event's band still goes to fault N
		`(f.call?', call fault '+f.call:f.n?', event '+f.n:'')`, // the panel's active faults name a call fault, never "event undefined"
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the served page lacks %q", want)
		}
	}
	if strings.Contains(page, "' #'+e.n)") && !strings.Contains(page, "e.call?") {
		t.Errorf("the tooltip prints #undefined for a call fault's band")
	}
}
