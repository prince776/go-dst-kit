package bundle

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Verifies: [woke-names-read-back]
// Fails if: names holding spaces, quotes, "+" or "#" (a started one with
// "+") don't read back from WokeText's field as themselves, directly and
// through a bundle's write and read; a name with a space reads as two; or
// the field of the v0.3.0 bundle (space-separated) doesn't read as its
// names ("+test/main#0", "a/a.main#1").
func TestWokeNamesReadBack(t *testing.T) {
	names := []string{"+index/serve index.add#1233", "h/g#3", `x/it's "q" ~#4`, "+a b c#5", "++#6"}
	text := WokeText(names)
	if got := WokeNames(text); !reflect.DeepEqual(got, names) {
		t.Fatalf("%q read back as %q", text, got)
	}
	if got := WokeNames(WokeText([]string{"a b#1"})); len(got) != 1 {
		t.Fatalf("a name with a space read as %q", got)
	}
	dir := filepath.Join(t.TempDir(), "b")
	if err := Write(dir, &Bundle{Steps: []Step{{Goroutine: "g#1", Woke: text}}}, nil); err != nil {
		t.Fatal(err)
	}
	b, err := Read(dir)
	if err != nil || !reflect.DeepEqual(WokeNames(b.Steps[0].Woke), names) {
		t.Fatalf("through a bundle: %v %+v", err, b)
	}
	old, err := Read(filepath.Join("..", "compat", "testdata", "v0.3.0", "bundle"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range old.Steps {
		got = append(got, WokeNames(s.Woke)...)
	}
	if len(got) < 2 || got[0] != "+test/main#0" || got[1] != "+a/a.main#1" {
		t.Fatalf("the v0.3.0 bundle's woken: %q", got)
	}
	if !reflect.DeepEqual(WokeNames("+a#1 b#2"), []string{"+a#1", "b#2"}) || WokeNames("") != nil {
		t.Fatal("the space-separated form")
	}
}

// Verifies: [woke-how-recorded]
// Fails if a step's WokeHow doesn't write and read back through a bundle,
// WokeKind doesn't name each listed goroutine's kind (and "" for one not
// listed), or the v0.3.0 bundle (eight columns) doesn't read with WokeHow
// empty and WokeKind "".
func TestWokeHowReadBack(t *testing.T) {
	s := Step{Goroutine: "g#1", Woke: WokeText([]string{"+a/x#1", "a/y b#2", "a/z#3"}), WokeHow: "+tc"}
	dir := filepath.Join(t.TempDir(), "b")
	if err := Write(dir, &Bundle{Steps: []Step{s}}, nil); err != nil {
		t.Fatal(err)
	}
	b, err := Read(dir)
	if err != nil || len(b.Steps) != 1 || b.Steps[0] != s {
		t.Fatalf("read back: %v %+v", err, b.Steps)
	}
	for name, want := range map[string]string{"a/x#1": "spawn", "+a/x#1": "spawn", "a/y b#2": "task", "a/z#3": "callback", "a/q#9": ""} {
		if got := b.Steps[0].WokeKind(name); got != want {
			t.Errorf("WokeKind(%q) = %q, want %q", name, got, want)
		}
	}
	old, err := Read(filepath.Join("..", "compat", "testdata", "v0.3.0", "bundle"))
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range old.Steps {
		if st.WokeHow != "" || st.WokeKind("+test/main#0") != "" {
			t.Fatalf("the v0.3.0 bundle's step: %+v", st)
		}
	}
	// The offline waker tells the step's goroutine from a timer or
	// callback after it, as the replay does; an old record hedges.
	log := []Step{{Goroutine: "h/w2#5"}, {Goroutine: "h/w3#6", Woke: WokeText([]string{"h/w3#6", "h/w4#7", "h/w5#8"}), WokeHow: "czt"}}
	for task, want := range map[string]string{
		"h/w3#6": "last woken by a callback (",
		"h/w4#7": "last woken by the timer of its own Sleep (in its code, or in a device call it made, such as a disk's Sync), after step 1",
		"h/w5#8": "last woken at step 1 by h/w2#5",
	} {
		if got := WakeFromSteps(log, 1, task).Text(); !strings.HasPrefix(got, want) || strings.Contains(got, "or a timer") || task != "h/w5#8" && strings.Contains(got, "w2") {
			t.Errorf("offline waker of %s: %q, want %q...", task, got, want)
		}
	}
	log[1].WokeHow = ""
	if got := WakeFromSteps(log, 1, "h/w3#6").Text(); !strings.Contains(got, "step 1 of h/w2#5 (or a timer or callback right after it)") {
		t.Errorf("an old record's offline waker: %q", got)
	}
}

// Verifies: [steps-locate-difference]
// Fails if: a step log differing from another in any one field of one
// step (the decisions' hash, the goroutine, either site, the draws, the
// time) isn't reported as differing at that step, naming what differs;
// one that is a prefix of the other is called the same; equal logs are
// called different; the v0.3.0 bundle's steps and the same steps with
// Woke in this release's quoted form are called different (or a real
// difference after them isn't found); or a bundle's steps don't write and
// read back as themselves.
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
	// The v0.3.0 bundle (Woke space-separated) against the same steps as
	// this release writes them (quoted): the same run. A real difference
	// after them is still found, at its step.
	old, err := Read(filepath.Join("..", "compat", "testdata", "v0.3.0", "bundle"))
	if err != nil {
		t.Fatal(err)
	}
	mine := append([]Step(nil), old.Steps...)
	quoted := 0
	for i := range mine {
		if w := WokeText(WokeNames(mine[i].Woke)); w != mine[i].Woke {
			mine[i].Woke = w
			quoted++
		}
	}
	if quoted == 0 {
		t.Fatalf("the v0.3.0 bundle's steps have no woken goroutines to tell the forms apart")
	}
	if text, same := FirstDifference(old.Steps, mine); !same {
		t.Errorf("a v0.3.0 bundle and this release's text of the same steps differ:\n%s", text)
	}
	k := len(mine) - 1
	mine[k].Hash++
	if text, same := FirstDifference(old.Steps, mine); same || !strings.Contains(text, fmt.Sprintf("first difference at step %d, in the scheduling decisions", k+1)) {
		t.Errorf("a v0.3.0 bundle and a run that drifts at its last step: same %v, %q", same, text)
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

// Verifies: [callback-wake-worded-once]
// Fails if: a callback's wake is worded by two functions, so the failure
// view (the step list alone, no owner) and the moment view (the replay's
// owner) differ in more than the owner; if a host's devices' callback is
// worded "app/devices" (the kit's name for the process that runs them,
// which no program knows) instead of "the devices on app"; or if an
// owner that is no device process (a user process, the network's
// machine) isn't named as it is.
func TestCallbackWakeIsWordedOnceForBothViews(t *testing.T) {
	failure := AtWake{How: "callback", Step: 8}.Text()
	moment := AtWake{How: "callback", Step: 8, Owner: "app/devices"}.Text()
	user := AtWake{How: "callback", Step: 8, Owner: "app/kv"}.Text()
	for got, want := range map[string]string{
		failure: "last woken by a callback (a timer or a device's delivery or completion) after step 8",
		moment:  "last woken by a callback of the devices on app (a device's timer, delivery or completion) after step 8",
		user:    "last woken by a callback of app/kv (a timer or a device's delivery or completion) after step 8",
	} {
		if got != want {
			t.Errorf("got %q\nwant %q", got, want)
		}
	}
	if strings.Contains(moment, "app/devices") {
		t.Errorf("the moment view names the kit's internal process: %q", moment)
	}
	// With a wait object the same text, the owner and "from its wait on" in place.
	if got := (AtWake{How: "callback", Step: 8, Owner: "app/devices", Via: "chan#3"}).Text(); !strings.Contains(got, "from its wait on chan#3 by a callback of the devices on app") {
		t.Errorf("with Via: %q", got)
	}
}
