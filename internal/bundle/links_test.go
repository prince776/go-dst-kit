package bundle

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func sampleLinks() []Link {
	return []Link{
		{Task: "test/workload1#4", Ret: 61, Wake: 60, Cause: Cause{Kind: "bytes", Step: 53, By: "kv/ch6.Serve.func1#9", What: "kv:7000 -> test:40001", Bytes: []int64{0, 8}, More: 1, Sure: "certain"}},
		{Task: "kv/ch6.Serve.func1#9", Ret: 63, Wake: 62, Cause: Cause{Kind: "eof", Step: 61, By: "test/workload3#6", What: "test:40000 -> kv:7000", Sure: "certain"}},
		{Task: "test/workload3#6", Ret: 70, Wake: 69, Cause: Cause{Kind: "reset", What: "kv:7000 -> test:40758", Step: 69, Sure: "probably", Why: "the network logged at step 69: keep-alive probe\twith a tab"}},
		{Task: "kv/kv.main#2", Ret: 27, Wake: 26, Cause: Cause{Kind: "accept", Step: 10, By: "test/workload3#6", What: "test:40000", Sure: "certain"}},
		{Task: "w/x#1", Ret: 80, Wake: 79, Cause: Cause{Kind: "io", Step: 70, By: "w/x#1", What: "Sync of data/wal", Took: 274000, Sure: "certain", Why: "call fault c4 (disk.power-loss-in-io on w/root) fired in it"}},
		{Task: "a/b#3", Ret: 90, Wake: 89, Cause: Cause{Kind: "bytes", What: "5 bytes from x -> y", Sure: "unknown", Why: "the bytes differ from what was written (a device that changes a stream?)"}},
	}
}

// Verifies: [bundle-format]
// Fails if: a bundle's links (every kind, with a tab in a reason, an
// unknown one without a step) don't write and read back as themselves, an
// empty list isn't kept as an empty file (a bundle with no links is not a
// bundle written before them), or a bundle without the file reads as one
// with none.
func TestLinksRoundTrip(t *testing.T) {
	dir := t.TempDir()
	b := &Bundle{Manifest: Manifest{Format: Format}, Links: sampleLinks()}
	if err := Write(dir, b, nil); err != nil {
		t.Fatal(err)
	}
	got, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := sampleLinks()
	want[2].Why = strings.ReplaceAll(want[2].Why, "\t", " ")
	if !reflect.DeepEqual(got.Links, want) {
		t.Fatalf("links read back as\n%+v\nwant\n%+v", got.Links, want)
	}
	empty := t.TempDir()
	if err := Write(empty, &Bundle{Links: []Link{}}, nil); err != nil {
		t.Fatal(err)
	}
	if g, _ := Read(empty); g.Links == nil || len(g.Links) != 0 {
		t.Fatalf("an empty list reads back as %#v, want an empty non-nil list", g.Links)
	}
	old := t.TempDir()
	if err := Write(old, &Bundle{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(old, "links.tsv.gz")); err == nil {
		t.Fatal("a bundle with no links list wrote a links file")
	}
	if g, _ := Read(old); g.Links != nil {
		t.Fatalf("a bundle without the file reads links: %#v", g.Links)
	}
}

// Verifies: [links-never-guess] [reset-named-once]
// Fails if: a cause's words claim more than it knows: a "probably" doesn't
// say why, an unknown one names a Write, or a certain one doesn't name its
// step and goroutine; an old-bundle wake (no cause) changes its words; or
// a reset whose What holds "a reset of A -> B" says "a reset of a reset of".
func TestCauseWords(t *testing.T) {
	ls := sampleLinks()
	for i, want := range []string{
		"woken by bytes 0–7 of kv:7000 -> test:40001, written at step 53 by kv/ch6.Serve.func1#9 (and 1 more writes)",
		"woken by the end of test:40000 -> kv:7000: test/workload3#6 closed it at step 61",
		"woken by a reset of kv:7000 -> test:40758, logged by the network at step 69 (probably: the network logged at step 69: keep-alive probe\twith a tab)",
		"woken by a dial from test:40000 (Dial at step 10 by test/workload3#6)",
		"woken by the end of its own Sync of data/wal (began at step 70, took 274µs) (call fault c4 (disk.power-loss-in-io on w/root) fired in it)",
	} {
		if got := ls[i].Cause.Text(); got != want {
			t.Errorf("link %d: %q, want %q", i, got, want)
		}
	}
	// [reset-named-once]: a reset's What as an old bundle (or an unknown
	// turned "probably") holds it, the phrase, reads once.
	st := ls[2].Cause
	st.What = "a reset of " + st.What
	if got := st.Text(); got != "woken by a reset of kv:7000 -> test:40758, logged by the network at step 69 (probably: the network logged at step 69: keep-alive probe\twith a tab)" {
		t.Errorf("a reset whose What holds the phrase: %q", got)
	}
	u := ls[5].Cause
	if got := u.Sentence(); strings.Contains(got, "written at step") || !strings.Contains(got, "the other side's call isn't known: the bytes differ") {
		t.Errorf("an unknown cause says %q", got)
	}
	w := AtWake{How: "callback", Step: 5, Owner: "network"}
	plain := w.Text()
	if !strings.Contains(plain, "a callback of network") {
		t.Fatalf("plain wake: %q", plain)
	}
	w.Cause = &ls[0].Cause
	if got := w.Text(); !strings.HasPrefix(got, "last woken by bytes 0–7") || strings.Contains(got, "callback") {
		t.Errorf("a wake with a certain cause: %q", got)
	}
	w.Cause = &u
	if got := w.Text(); !strings.HasPrefix(got, plain+"; its call returned 5 bytes") {
		t.Errorf("a wake with an unknown cause: %q (want the plain words, then what the call returned)", got)
	}
	if got := (AtWake{How: "task", Step: 9, By: "bank/serve bank.transfer#12"}).Text(); !strings.Contains(got, "the reply to its call bank.transfer") {
		t.Errorf("a service goroutine's wake: %q", got)
	}
	if got := (AtWake{How: "task", Step: 9, By: "kv/serve index.add x#3"}).Text(); strings.Contains(got, "the reply") {
		t.Errorf("a goroutine of the program named like a service's: %q", got)
	}
}

// Verifies: [moment-never-guesses]
// Fails if: LinkFor returns another goroutine's link, one of another
// wake, or doesn't prefer the call that returns at or after the step asked
// (a goroutine woken and not yet run).
func TestLinkFor(t *testing.T) {
	ls := []Link{
		{Task: "a#1", Ret: 10, Wake: 9, Cause: Cause{Kind: "bytes"}},
		{Task: "a#1", Ret: 30, Wake: 29, Cause: Cause{Kind: "eof"}},
		{Task: "b#2", Ret: 10, Wake: 9, Cause: Cause{Kind: "accept"}},
	}
	if l := LinkFor(ls, "a#1", 9, 12); l == nil || l.Kind != "bytes" {
		t.Errorf("a#1's wake at 9: %+v", l)
	}
	if l := LinkFor(ls, "a#1", 29, 25); l == nil || l.Kind != "eof" {
		t.Errorf("a#1's wake at 29, not yet run: %+v", l)
	}
	if l := LinkFor(ls, "a#1", 11, 12); l != nil {
		t.Errorf("a wake with no link: %+v", l)
	}
	if l := LinkReturning(ls, "b#2", 10); l == nil || l.Kind != "accept" {
		t.Errorf("b#2's call returning in 10: %+v", l)
	}
	if l := LinkReturning(ls, "b#2", 11); l != nil {
		t.Errorf("b#2 returning in 11: %+v", l)
	}
}
