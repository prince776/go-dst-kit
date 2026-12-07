package dsttest_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// queue is an adopter-style part with a World field and a wrapper that
// falls back, as pebble's recordQueue did.
type queue struct{ w *dst.World }

func (q *queue) world() *dst.World { return dst.Or(q.w) } // the line the warning must name

// orLine is "nilworld_test.go:N (dsttest_test.(*queue).world)", N the
// line of queue.world's call to dst.Or, found in this file's source.
func orLine(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for i, l := range strings.Split(string(src), "\n") {
		if strings.HasPrefix(l, "func (q *queue) world() *dst.World") {
			return fmt.Sprintf("%s:%d (dsttest_test.(*queue).world)", filepath.Base(file), i+1)
		}
	}
	t.Fatal("queue.world not found")
	return ""
}

// logRecorder is a testing.TB that keeps what Run logs.
type logRecorder struct {
	testing.TB
	logs []string
}

func (r *logRecorder) Helper() {}
func (r *logRecorder) Logf(format string, args ...any) {
	r.logs = append(r.logs, fmt.Sprintf(format, args...))
}

// Verifies: [or-falls-back]
// Fails if: dst.Or(nil) on a machine's goroutine isn't that machine's
// World, or the run doesn't record it at the wrapper's file:line (in
// Result.NilWorlds, Report.NilWorlds and Run's warning, never as a
// failure); or (negative) Or(nil) on a goroutine no World started, while
// the run goes on, isn't the real World or is recorded; or Or(w) isn't w;
// or a run that sets the field records anything.
func TestOrFallsBack(t *testing.T) {
	want := orLine(t)
	setup := func(set bool) func(h *dsttest.Harness) {
		return func(h *dsttest.Harness) {
			h.Host("db", func(w *dst.World) {
				q := &queue{}
				if set {
					q.w = w
				}
				for range 3 {
					if got := q.world(); got != w {
						h.Note("wrong", "the machine's goroutine got another World")
					}
				}
				// A goroutine no World started: the real World, not recorded.
				var raw *dst.World
				var wg sync.WaitGroup
				wg.Add(1)
				go func() { defer wg.Done(); raw = (&queue{}).world() }()
				wg.Wait()
				if dst.Simulated(raw) {
					h.Note("wrong", "a raw goroutine got a simulated World")
				}
			})
		}
	}
	o := dsttest.Options{Seeds: 4, DeterminismChecks: -1}
	// Every run first, then the checks (see dsttest's "Worker processes").
	rep := dsttest.Sweep(t, o, setup(false))
	r := &logRecorder{TB: t}
	dsttest.Run(r, o, setup(false))
	setRep := dsttest.Sweep(t, o, setup(true))
	if wrong := rep.Notes("wrong"); len(wrong) > 0 {
		t.Fatalf("%v", wrong)
	}
	if len(rep.Failed) > 0 {
		t.Fatalf("a nil World failed the run: %v", rep.Failed[0].Err)
	}
	for _, r := range rep.Results {
		if len(r.NilWorlds) != 1 || r.NilWorlds[0] != (dsttest.NilWorld{Site: want, Seeds: 1, Times: 3}) {
			t.Errorf("seed %d: NilWorlds %+v, want one site %q, 3 times (the raw goroutine's not counted)", r.Seed, r.NilWorlds, want)
		}
	}
	if len(rep.NilWorlds) != 1 || rep.NilWorlds[0] != (dsttest.NilWorld{Site: want, Seeds: 4, Times: 12}) {
		t.Errorf("Report.NilWorlds %+v, want %q in 4 seeds, 12 times", rep.NilWorlds, want)
	}

	warned := 0
	for _, l := range r.logs {
		if strings.Contains(l, "warning: a nil World fell back to the simulated one at "+want+" in 4 of 4 seeds") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("Run warned %d times for %s, want once; it logged:\n%s", warned, want, strings.Join(r.logs, "\n"))
	}

	// Set: nothing recorded, nothing warned.
	if len(setRep.NilWorlds) > 0 || len(setRep.Notes("wrong")) > 0 {
		t.Errorf("with the World set: NilWorlds %+v, %v", setRep.NilWorlds, setRep.Notes("wrong"))
	}
	// Outside any simulation: the real World, and Or(w) is w.
	if w := (&queue{}).world(); dst.Simulated(w) || w != dst.Current() {
		t.Errorf("outside a simulation Or(nil) is %v, want the real World", w)
	}
	real := dst.Current()
	if dst.Or(real) != real {
		t.Errorf("Or(w) isn't w")
	}
}

// Verifies: [simulated-takes-nil]
// Fails if: dst.Simulated(nil) panics; is true outside a simulation; is
// false on a simulated goroutine; or the nil isn't recorded at the call's
// file and line, as Or(nil)'s is.
func TestSimulatedTakesNil(t *testing.T) {
	if dst.Simulated(nil) {
		t.Error("outside a simulation Simulated(nil) is true, want false")
	}
	setup := func(h *dsttest.Harness) {
		h.Host("db", func(w *dst.World) {
			if !dst.Simulated(nil) { // the line the warning must name
				h.Note("wrong", "Simulated(nil) is false on a simulated goroutine")
			}
		})
	}
	o := dsttest.Options{Seeds: 2, DeterminismChecks: -1}
	r := &logRecorder{TB: t}
	dsttest.Run(r, o, setup)
	if wrong := r.logs; slices.ContainsFunc(wrong, func(l string) bool { return strings.Contains(l, "wrong") }) {
		t.Fatalf("%v", wrong)
	}
	warned := 0
	for _, l := range r.logs {
		if strings.Contains(l, "warning: a nil World fell back to the simulated one at ") &&
			strings.Contains(l, "TestSimulatedTakesNil") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("warned %d times for Simulated(nil), want once; logs:\n%s", warned, strings.Join(r.logs, "\n"))
	}
}

// Verifies: [from-context-falls-back]
// Fails if: dst.FromContext of a context carrying no World, on a simulated
// goroutine, does not fall back to that goroutine
// World, or Run does not warn that the context carried none (naming the site,
// with context.Background or TODO as the likely cause), where it warns once
// for the site however often it fell back.
func TestFromContextWarns(t *testing.T) {
	bg := context.Background()
	setup := func(h *dsttest.Harness) {
		h.Host("cli", func(w *dst.World) {
			for range 3 {
				if got := dst.FromContext(bg); got != w { // the line the warning must name
					h.Note("wrong", "FromContext is not the process World")
				}
			}
		})
	}
	o := dsttest.Options{Seeds: 2, DeterminismChecks: -1}
	r := &logRecorder{TB: t}
	dsttest.Run(r, o, setup)
	warned := 0
	for _, l := range r.logs {
		if strings.Contains(l, "warning: dst.FromContext fell back to the simulated World") &&
			strings.Contains(l, "TestFromContextWarns") && strings.Contains(l, "context.Background() or TODO()") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("warned %d times, want once; logs:\n%s", warned, strings.Join(r.logs, "\n"))
	}
}
