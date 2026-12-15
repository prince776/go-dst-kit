package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/bundle/htmlpage"
)

// Verifies: [timeline-serves-explain]
// Fails if: the timeline page's panel doesn't show a goroutine's cause
// (the explanation's waker.cause.text) as the link to the cause's step in
// place of the scheduler's "woken by ... at step N" when there is one, or
// follows an unknown cause to a step.
func TestTimelinePanelShowsCause(t *testing.T) {
	html := string(htmlpage.Render(&bundle.Bundle{Manifest: bundle.Manifest{Test: "T", Path: "1"}}))
	for _, want := range []string{
		"w&&w.cause&&w.cause.text",
		"a.textContent=c.text",
		"c.sure!=='unknown'&&c.by",
		"a.onclick=()=>go(String(c.step))",
		"else if(w&&w.step>0)",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the page's script doesn't have %q", want)
		}
	}
}

// Verifies: [explain-moment-is-the-step]
// Fails if: a goroutine woken by a write, a close, a dial or the end of
// its own disk call isn't described by that cause in explain's text (the
// writer's goroutine and step, on its host) and in -json's waker.cause; a
// cause the kit isn't sure of doesn't say why; an unknown one names a
// writer; a bundle with no links file doesn't say so when a goroutine was
// woken by a callback, or one that has them does; or the cause isn't taken
// from the bundle's links (by goroutine and wake step, also for one woken
// and not yet run).
func TestExplainShowsCauses(t *testing.T) {
	links := []bundle.Link{
		{Task: "test/w1#4", Ret: 61, Wake: 60, Cause: bundle.Cause{Kind: "bytes", Step: 53, By: "kv/serve#9", What: "kv:7000 -> test:40001", Bytes: []int64{0, 8}, Sure: "certain"}},
		{Task: "kv/serve#9", Ret: 70, Wake: 66, Cause: bundle.Cause{Kind: "bytes", What: "3 bytes from x -> y", Sure: "unknown", Why: "its network's addresses don't pair up"}},
		{Task: "kv/main#1", Ret: 75, Wake: 74, Cause: bundle.Cause{Kind: "io", Step: 72, By: "kv/main#1", What: "Sync of data/wal", Took: 274000, Sure: "certain"}},
	}
	b := &bundle.Bundle{Links: links}
	got := bundle.CauseFor(b.Links, "test/w1#4", 60, 50)
	if got == nil || got.Kind != "bytes" || got.Line == "" {
		t.Fatalf("w1 woken at 60, not yet run: %+v", got)
	}
	if bundle.CauseFor(b.Links, "test/w1#4", 61, 50) != nil || bundle.CauseFor(b.Links, "test/other#1", 60, 50) != nil {
		t.Fatal("a cause for another wake or goroutine")
	}
	g := func(task string, w bundle.AtWake) Goroutine {
		return Goroutine{Task: task, Where: "test", State: "waiting", Waits: "read", Waker: &w}
	}
	x := Explanation{Test: "T", Path: "1", Time: "1s", Moment: "61", MomentIs: "step 61", Step: 61, Next: "test/w1#4", Workers: []Goroutine{
		g("test/w1#4", bundle.AtWake{How: "callback", Step: 60, Owner: "network", Cause: bundle.CauseFor(b.Links, "test/w1#4", 60, 50)}),
		g("kv/serve#9", bundle.AtWake{How: "callback", Step: 66, Owner: "network", Cause: bundle.CauseFor(b.Links, "kv/serve#9", 66, 50)}),
		g("kv/main#1", bundle.AtWake{How: "timer", Step: 74, ArmedAt: 72, Cause: bundle.CauseFor(b.Links, "kv/main#1", 74, 50)}),
	}}
	var out bytes.Buffer
	writeCluster(&out, x)
	text := out.String()
	for _, want := range []string{
		"last woken by bytes 0–7 of kv:7000 -> test:40001, written at step 53 by kv/serve#9",
		"; its call returned 3 bytes from x -> y (the other side's call isn't known: its network's addresses don't pair up)",
		"last woken by the end of its own Sync of data/wal (began at step 72, took 274µs)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "timer of its own Sleep") || strings.Contains(text, "no I/O links") {
		t.Errorf("the disk call is called a Sleep timer, or the bundle is said to have no links:\n%s", text)
	}
	raw, _ := json.Marshal(x)
	if !strings.Contains(string(raw), `"cause":{"kind":"bytes","step":53,"by":"kv/serve#9"`) {
		t.Errorf("-json carries no waker.cause: %s", raw)
	}
	// An older bundle: the same wakes say so.
	old := x
	old.NoLinks = true
	for i := range old.Workers {
		w := *old.Workers[i].Waker
		w.Cause = nil
		old.Workers[i].Waker = &w
	}
	out.Reset()
	writeCluster(&out, old)
	if text := out.String(); !strings.Contains(text, "this bundle has no I/O links") || !strings.Contains(text, "a callback of network") {
		t.Errorf("a bundle without links:\n%s", text)
	}
}
