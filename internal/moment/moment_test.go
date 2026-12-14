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
	ev := func(step uint64, kind, msg string) bundle.Event { return bundle.Event{Step: step, Kind: kind, Msg: msg} }
	return &bundle.Bundle{
		Manifest: bundle.Manifest{Steps: 10, Failure: bundle.Failure{Step: 9}},
		Steps:    steps,
		Events: []bundle.Event{
			ev(0, "sched", "spawn h/a#1"),
			ev(3, "user", "applied 1"),
			ev(4, "fault", "inject: fault event 1 at 3ms: link.cut"),
			ev(6, "user", "applied 2"),
			ev(7, "fault", "inject: fault event 2 at 6ms: link.cut"),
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
// the time), a fault event (the step its event was logged in), a log
// line and its #2, prev and next of a goroutine, a waker (the step before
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
		{"fault 1", 0, 4}, {"fault 2", 0, 7}, {"fault 2 +1", 0, 8},
		{`log "applied"`, 0, 3}, {`log "applied" #2`, 0, 6}, {"log applied", 0, 3}, {`log "applied 2"`, 0, 6},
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
	w := step(t, b, "waker", 4)
	if got := step(t, b, "prev h/b#2", w); w != 3 || got != 2 {
		t.Errorf("waker then prev: %d then %d, want 3 then 2", w, got)
	}
}

// Verifies: [moment-never-guesses]
// Fails if: an unknown kind, a missing fault, an absent log text, a
// goroutine no step took, a name that several goroutines have, a marker
// (bundles hold none), a watch, a step outside the run, or the waker of a
// goroutine that yielded isn't an *Error; or the error for a fault, a log
// line or an ambiguous name lists nothing close.
func TestMomentNeverGuesses(t *testing.T) {
	b := run()
	b.Steps = append(b.Steps, bundle.Step{Goroutine: "h/c#4"}) // makes "h/c" ambiguous at 11
	b.Manifest.Steps = 11
	for _, c := range []struct {
		m      string
		here   uint64
		in     string // the message says
		listed bool
	}{
		{"nonsense", 0, "unknown moment", false},
		{"fault 9", 0, "no fault event 9", true},
		{"fault x", 0, "want a fault event number", false},
		{`log "nothing like it"`, 0, "no log line contains", true},
		{`log "applied" #3`, 0, "only 2 log lines", false},
		{"prev h/zzz", 0, "no goroutine of this run is named", true},
		{"prev h/c", 5, "names 2 goroutines", true},
		{`mark "elected"`, 0, "don't record marker", false},
		{"watch total", 0, "don't record watch", false},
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
