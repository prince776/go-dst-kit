package bundle

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Verifies: [steps-locate-difference]
// Fails if: a step log differing from another in any one field of one
// step (the decisions' hash, the goroutine, either site, the draws, the
// time) isn't reported as differing at that step, naming what differs;
// one that is a prefix of the other is called the same; equal logs are
// called different; or a bundle's steps don't write and read back as
// themselves.
func TestStepsLocateDifference(t *testing.T) {
	base := make([]Step, 20)
	for i := range base {
		base[i] = Step{Time: int64(i) * 1000, Goroutine: "h/g#1", Resume: "pkg.f:10", Handoff: "pkg.f:12", Woke: "h/g#2 h/g#3", On: "dst.Mutex#4", Hash: uint64(i) * 7, Streams: 3}
	}
	if text, same := FirstDifference(base, base); !same || text != "" {
		t.Fatalf("equal logs: same %v, %q", same, text)
	}
	for _, c := range []struct {
		what   string
		change func(*Step)
	}{
		{"the scheduling decisions", func(s *Step) { s.Hash++ }},
		{"the code that ran", func(s *Step) { s.Goroutine = "h/g#2" }},
		{"the code that ran", func(s *Step) { s.Resume = "pkg.f:11" }},
		{"the code that ran", func(s *Step) { s.Handoff = "pkg.f:13" }},
		{"the random draws", func(s *Step) { s.Streams++ }},
		{"the time", func(s *Step) { s.Time++ }},
		{"the goroutines woken before it", func(s *Step) { s.Woke = "h/g#3 h/g#2" }},
		{"the object it waited at", func(s *Step) { s.On = "dst.Mutex#9" }},
	} {
		b := append([]Step(nil), base...)
		c.change(&b[7])
		text, same := FirstDifference(base, b)
		if same || !strings.Contains(text, "first difference at step 8, in "+c.what) {
			t.Errorf("one step's %s changed: same %v, %q", c.what, same, text)
		}
	}
	if text, same := FirstDifference(base, base[:15]); same || !strings.Contains(text, "agree for 15 steps") {
		t.Errorf("a prefix: same %v, %q", same, text)
	}
	dir := filepath.Join(t.TempDir(), "b")
	if err := Write(dir, &Bundle{Steps: base}, nil); err != nil {
		t.Fatal(err)
	}
	b, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(b.Steps, base) {
		t.Errorf("steps read back as %+v", b.Steps[:2])
	}
}
