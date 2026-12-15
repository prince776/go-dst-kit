package moment

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/internal/bundle"
)

// run is a hand-built bundle: 10 steps, taken by a, b, a, c, b, a, c, c,
// b, a. b is woken by a at step 1 (listed in step 2's record), c by b at
// step 2... as the Woke fields say; a log line, two fault events.
func run() *bundle.Bundle {
	g := []string{"h/a#1", "h/b#2", "h/a#1", "h/c#3", "h/b#2", "h/a#1", "h/c#3", "h/c#3", "h/b#2", "h/a#1"}
	woke := []string{"+h/a#1 +h/b#2", "", "", "h/c#3", "", "h/b#2", "", "", "", "h/a#1"}
	var steps []bundle.Step
	for i := range g {
		steps = append(steps, bundle.Step{Time: int64(i) * int64(time.Millisecond), Goroutine: g[i], Woke: woke[i]})
	}
	ev := func(step uint64, kind, msg string) bundle.Event {
		return bundle.Event{Step: step, Kind: kind, Msg: msg}
	}
	return &bundle.Bundle{
		Manifest: bundle.Manifest{Steps: 10, Failure: bundle.Failure{Step: 9}},
		Steps:    steps,
		Events: []bundle.Event{
			ev(0, "sched", "spawn h/a#1"),
			ev(3, "user", "applied 1"),
			ev(4, "fault", "inject: fault event 1 at 3ms: link.cut"),
			ev(6, "user", "applied 2"),
			ev(7, "fault", "inject: fault event 2 at 6ms: link.cut"),
			ev(2, "fault", "inject: call fault 1 at 1ms: disk.power-loss-in-io on h/root, dropped"),
			ev(3, "fault", "inject: call fault 2 at 2ms: link.reset on fabric"),
			ev(6, "fault", "inject: call fault 3 at 5ms: disk.power-loss-in-io on h/root"),
			{Step: 2, Kind: "mark", Msg: `mark "elected" #1`, Attrs: map[string]string{"name": "elected", "count": "1"}},
			{Step: 5, Kind: "mark", Msg: `mark "elected" #2`, Attrs: map[string]string{"name": "elected", "count": "2"}},
			{Step: 5, Kind: "watch", Msg: "total: 0 -> 1", Attrs: map[string]string{"name": "total", "old": "0", "new": "1"}},
			{Step: 8, Kind: "watch", Msg: "total: 1 -> 2", Attrs: map[string]string{"name": "total", "old": "1", "new": "2"}},
		},
		Timeline: []bundle.Entry{
			{N: 1, Fault: "link.reset", What: "link", Target: "h–g"},
			{N: 2, Fault: "disk.full", What: "disk", Target: "h"},
		},
	}
}

func step(t *testing.T, b *bundle.Bundle, m string, here uint64) uint64 {
	t.Helper()
	r, err := Resolve(b, m, here)
	if err != nil {
		t.Fatalf("%q: %v", m, err)
	}
	return r.Step
}

// Verifies: [moment-names-its-step]
// Fails if: a kind of moment resolves to another step than the bundle's
// own record gives: fail, a step number, t= (the first step at or after
// the time), a fault event, a log line, a marker or a watch's change and
// its #2 (the step after the one its event was logged in), prev and next of a goroutine, a waker (the step before
// the record that lists the goroutine as woken), an offset, or one moment
// followed by an offset; or a relative moment isn't relative to here.
func TestMomentNamesItsStep(t *testing.T) {
	b := run()
	for _, c := range []struct {
		m    string
		here uint64
		want uint64
	}{
		{"", 0, 9}, {"fail", 0, 9}, {"7", 0, 7}, {"fail -2", 0, 7}, {"fail-1", 0, 8},
		{"t=3ms", 0, 4}, {"t=2.5ms", 0, 4}, {"t=0s", 0, 1},
		// An event moment is just after the event: the step after its.
		{"fault 1", 0, 5}, {"fault 2", 0, 8}, {"fault 2 +1", 0, 9}, {"fault 1 -1", 0, 4},
		{"fault c2", 0, 4}, {"fault c3", 0, 7}, {"fault c3 +1", 0, 8},
		{`log "applied"`, 0, 4}, {`log "applied" #2`, 0, 7}, {"log applied", 0, 4}, {`log "applied 2"`, 0, 7},
		{`mark "elected"`, 0, 3}, {`mark "elected" #2`, 0, 6}, {`mark elected#2`, 0, 6},
		{"watch total", 0, 6}, {`watch "total" #2`, 0, 9},
		{"prev h/b#2", 0, 5}, {"prev h/b#2", 5, 2}, {"next h/c#3", 4, 7}, {"next h/b#2", 6, 9},
		{"waker", 4, 3}, // step 4 is c's, listed as woken in record 4 (made by step 3)
		{"-1", 5, 4}, {"+3", 5, 8}, {"-1", 0, 8},
	} {
		if got := step(t, b, c.m, c.here); got != c.want {
			t.Errorf("%q from step %d: step %d, want %d", c.m, c.here, got, c.want)
		}
	}
	// Relative moments compose: each starts from the step the one before
	// gave: the waker of step 4 is step 3, and the step b took before that
	// is 2.
	// An event moment says it is just after the event, names the fault's
	// class and target, and keeps the event's step; the others are just
	// before a step.
	r, err := Resolve(b, "fault 2", 0)
	if err != nil || !r.After || r.Event != 7 || r.Step != 8 || !strings.Contains(r.How, "fault event 2 (disk.full h) fired in step 7") {
		t.Errorf("fault 2: %+v, %v", r, err)
	}
	if r, err := Resolve(b, "fault c3", 0); err != nil || !r.After || r.Event != 6 || !strings.Contains(r.How, "call fault 3 (disk.power-loss-in-io on h/root) fired in step 6") {
		t.Errorf("fault c3: %+v, %v", r, err)
	}
	if r, _ := Resolve(b, "fault 2 +1", 0); r.After || r.Event != 0 {
		t.Errorf("fault 2 +1 is a step, not an event moment: %+v", r)
	}
	for _, m := range []string{"fail", "5", "t=3ms", "prev h/b#2", "waker"} {
		if r, err := Resolve(b, m, 4); err != nil || r.After {
			t.Errorf("%q is just before a step: %+v, %v", m, r, err)
		}
	}
	w := step(t, b, "waker", 4)
	if got := step(t, b, "prev h/b#2", w); w != 3 || got != 2 {
		t.Errorf("waker then prev: %d then %d, want 3 then 2", w, got)
	}
}

// Verifies: [moment-never-guesses]
// Fails if: an unknown kind, a missing fault, an absent log text, a
// goroutine no step took, a name that several goroutines have, a marker
// or a watch that doesn't exist or happened fewer times, an event in the
// run's last step (nothing follows it), a step outside the run, or the waker of a
// goroutine that yielded isn't an *Error; or the error for a fault, a log
// line or an ambiguous name lists nothing close.
func TestMomentNeverGuesses(t *testing.T) {
	b := run()
	b.Steps = append(b.Steps, bundle.Step{Goroutine: "h/c#4"}) // makes "h/c" ambiguous at 11
	b.Manifest.Steps = 11
	b.Events = append(b.Events, bundle.Event{Step: 11, Kind: "user", Msg: "late line"})
	for _, c := range []struct {
		m      string
		here   uint64
		in     string // the message says
		listed bool
	}{
		{"nonsense", 0, "unknown moment", false},
		{"fault 9", 0, "no fault event 9", true},
		{"fault x", 0, "want a fault event number", false},
		{"fault c1", 0, "no call fault 1", true}, // dropped: it fired nothing
		{"fault c9", 0, "numbered 1 to 3", true},
		{"fault cx", 0, "want a call fault's number", false},
		{`log "nothing like it"`, 0, "no log line contains", true},
		{`log "applied" #3`, 0, "only 2 log lines", false},
		{"prev h/zzz", 0, "no goroutine of this run is named", true},
		{"prev h/c", 5, "names 2 goroutines", true},
		{`mark "nothing"`, 0, `no marker is named "nothing"`, true},
		{`mark "elected" #3`, 0, "happened only 2 times", false},
		{"watch other", 0, "no watch is named", true},
		{`watch "total" #3`, 0, "happened only 2 times", false},
		{"fault 3 +0", 0, "no fault event 3", true},
		{"99", 0, "outside the run", false},
		{"fail +5", 0, "outside the run", false},
		{"t=1h", 0, "last step is at", false},
		{"prev h/a#1", 1, "took no step before", false},
		{"waker", 3, "it yielded", false}, // a#1 at step 3 ran at step 1 since it was woken
	} {
		_, err := Resolve(b, c.m, c.here)
		var e *Error
		if !errors.As(err, &e) {
			t.Errorf("%q: %v, want an *Error", c.m, err)
			continue
		}
		if !strings.Contains(e.Error(), c.in) {
			t.Errorf("%q: %q doesn't say %q", c.m, e.Error(), c.in)
		}
		if c.listed && len(e.Candidates) == 0 {
			t.Errorf("%q: lists nothing close", c.m)
		}
	}
}

// Verifies: [moment-names-its-step]
// Fails if: log "TEXT" doesn't find the kit's own lines (a fault's
// "inject: ..." line, the ones trace prints) as well as the program's, or
// matches a line of another kind (a scheduler event); or its not-found
// error reads "the first ones are; close:" (two lead-ins for one list).
func TestLogMomentMatchesTheKitsLines(t *testing.T) {
	b := run()
	if got := step(t, b, `log "link.cut"`, 0); got != 5 {
		t.Errorf(`log "link.cut" is step %d, want 5 (just after the fault line of step 4)`, got)
	}
	if _, err := Resolve(b, `log "spawn"`, 0); err == nil {
		t.Errorf(`log "spawn" matched a scheduler event`)
	}
	_, err := Resolve(b, `log "zzz"`, 0)
	if err == nil || strings.Contains(err.Error(), "are; close:") || !strings.Contains(err.Error(), "the first ones are:\n") {
		t.Errorf("the not-found error: %v", err)
	}
}

// Verifies: [moment-names-its-step]
// Fails if: wake-step (and woken, which is the same moment) doesn't
// resolve to the step before the record that lists the goroutine as woken,
// or its text claims that the goroutine of that step woke it, where a timer
// or callback right after it could have.
func TestWakeStepSaysItCannotTellWho(t *testing.T) {
	b := run()
	for _, m := range []string{"wake-step", "woken"} {
		r, err := Resolve(b, m, 4)
		if err != nil || r.Step != 3 {
			t.Fatalf("%s at 4: step %d, %v", m, r.Step, err)
		}
		if !strings.Contains(r.How, "or a timer or callback that ran right after it") || !strings.Contains(r.How, "doesn't say which") {
			t.Errorf("%s says %q", m, r.How)
		}
	}
}

// Verifies: [moment-names-its-step]
// Fails if: wake-step, on a bundle whose steps record how each goroutine
// was woken, still says it can't tell, or says the step's goroutine woke
// it when a callback, timer or spin did, or doesn't say so when it did.
func TestWakeStepUsesWokeHow(t *testing.T) {
	for how, want := range map[string]string{
		"t": "the goroutine that took step 3 woke it",
		"c": "a timer or callback did, right after step 3; the goroutine of step 3 didn't wake it",
		"z": "its own Sleep timer did, right after step 3",
		"y": "it was spinning",
	} {
		b := run()
		b.Steps[3].WokeHow = how
		r, err := Resolve(b, "wake-step", 4)
		if err != nil || r.Step != 3 {
			t.Fatalf("%q: step %d, %v", how, r.Step, err)
		}
		if !strings.Contains(r.How, want) || strings.Contains(r.How, "doesn't say which") {
			t.Errorf("WokeHow %q: %q, want %q", how, r.How, want)
		}
	}
}

// Verifies: [moment-never-guesses]
// Fails if: a negative simulated time resolves; #0 blames the name; or an
// offset's text says "1 steps" or loses its sign.
func TestMomentEdgeMessages(t *testing.T) {
	b := run()
	for m, in := range map[string]string{"t=-1s": "can't be negative", `watch "total" #0`: "count from #1"} {
		if _, err := Resolve(b, m, 0); err == nil || !strings.Contains(err.Error(), in) {
			t.Errorf("%q: %v, want %q", m, err, in)
		}
	}
	for m, in := range map[string]string{"+1": "+1 step from step 5", "-2": "-2 steps from step 5"} {
		r, err := Resolve(b, m, 5)
		if err != nil || r.How != in {
			t.Errorf("%q: %q, %v; want %q", m, r.How, err, in)
		}
	}
}

// Verifies: [moment-quoted-goroutine]
// Fails if: prev or next, given a goroutine whose name has a space (a
// service's "serve call") in quotes, as log, mark and watch take theirs,
// refuses it or resolves it to another step than the unquoted form does.
func TestGoroutineNameWithSpaceMayBeQuoted(t *testing.T) {
	b := run()
	b.Steps[3].Goroutine = "h/serve get key#7"
	b.Steps[6].Goroutine = "h/serve get key#7"
	for _, m := range []string{`prev h/serve get key#7`, `prev "h/serve get key#7"`, `prev "serve get key"`, `prev serve get key`} {
		if got := step(t, b, m, 9); got != 7 {
			t.Errorf("%s from 9: step %d, want 7", m, got)
		}
	}
	if got := step(t, b, `next "serve get key" +1`, 3); got != 5 {
		t.Errorf("next quoted +1 from 3: step %d, want 5 (step 4 plus one)", got)
	}
	// Negative: a quoted name that names nothing is still refused.
	if _, err := Resolve(b, `prev "serve nothing"`, 9); err == nil {
		t.Error("an unknown quoted name resolved")
	}
}

// Verifies: [moment-last-step]
// Fails if: an event in the run's last step is refused (the old "no step
// follows it") instead of resolving to the start of that step with a note
// that says the run ends there; resolves to a step past the run; keeps
// After set (the state shown would have the event in effect, which no step
// shows); or a moment past the run (an event the bundle doesn't hold, or a
// step beyond it) is no longer an error.
func TestMomentInLastStep(t *testing.T) {
	b := run()
	b.Steps = append(b.Steps, bundle.Step{Goroutine: "h/c#4"})
	b.Manifest.Steps = 11
	b.Events = append(b.Events, bundle.Event{Step: 11, Kind: "user", Msg: "late line"})
	r, err := Resolve(b, `log "late line"`, 0)
	if err != nil {
		t.Fatalf("an event in the last step: %v", err)
	}
	if r.Step != 11 || r.After || r.Event != 11 || !strings.Contains(r.How, "the run ends in this step, so this is its start") {
		t.Errorf("resolved %+v, want step 11 (its start, not After), event step 11, a note", r)
	}
	// An event before the last step still resolves to the step after it.
	if r, err := Resolve(b, "fault 2", 0); err != nil || r.Step != r.Event+1 || !r.After || strings.Contains(r.How, "run ends") {
		t.Errorf("an earlier event: %+v, %v", r, err)
	}
	for _, m := range []string{"12", "fail +5", `log "late line" +1`} {
		if _, err := Resolve(b, m, 0); err == nil {
			t.Errorf("%q beyond the run resolved", m)
		}
	}
}
