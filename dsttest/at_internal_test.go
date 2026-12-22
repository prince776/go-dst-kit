package dsttest

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/sim"
)

// tally is a user-written device: a named component with a Describe,
// declared with Device, nothing of the kit's built-ins.
type tally struct{ ops int }

func (t *tally) Describe() string { return fmt.Sprintf("tally: %d ops", t.ops) }

// atProgram is a small cluster: a server host with a tally device, a
// handler goroutine per connection, and clients on the test's host that
// talk to it over the network, with link faults. pause is how long the
// clients sleep between requests (a "code edit" changes it).
// Never inlined: site names carry the inlining caller's name, and runs
// built by two callers would differ at a step for that alone.
//
//go:noinline
func atProgram(pause time.Duration) func(h *Harness) {
	return func(h *Harness) {
		h.Host("db", func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "db:7")
			if err != nil {
				h.Fail(err)
				return
			}
			t := dst.Device[*tally](w, "tally")
			var mu dst.Mutex
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				w.Go(func() {
					buf := make([]byte, 1)
					for {
						if _, err := c.Read(buf); err != nil {
							return
						}
						mu.Lock()
						t.ops++
						mu.Unlock()
						c.Write(buf)
					}
				})
			}
		}, Device("tally", func(sim.Env) *tally { return &tally{} }))
		for i := range 2 {
			h.Go(func(w *dst.World) {
				for h.Phase() == Faulty {
					c, err := w.Net().Dial("tcp", "db:7")
					if err != nil {
						w.Sleep(pause)
						continue
					}
					for range 5 {
						c.Write([]byte{byte(i)})
						c.Read(make([]byte, 1))
						w.Sleep(pause)
					}
					c.Close()
				}
			})
		}
	}
}

// ExactTime: the clock may otherwise move between a step's end, where the
// in-run capture looks, and the next one's start, where the stop does.
var atOpts = Options{ExactTime: true, FaultPhase: 300 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond,
	Faults: fault.Enable("link.cut"), DeterminismChecks: -1}

// normalize makes a between-steps capture (which doesn't know who takes
// the step) and a stop's (which does) comparable: the task taking the
// step is only "runnable" in the first, and the hashes are the stop's own.
func normalize(a *bundle.At) bundle.At {
	c := *a
	c.Step, c.Next, c.Hash, c.Streams, c.Steps, c.Checked = 0, "", 0, 0, nil, ""
	c.Goroutines = append([]bundle.AtGoroutine(nil), a.Goroutines...)
	for i := range c.Goroutines {
		if c.Goroutines[i].State == "next" {
			c.Goroutines[i].State = "runnable"
		}
	}
	return c
}

// stopAt runs seed's run of setup to the start of step n.
func stopAt(seed uint64, n uint64, setup func(*Harness), chk *atCheck) (*bundle.At, Result) {
	o := atOpts
	o.atStep, o.atCheck, o.atOut = n, chk, &bundle.At{}
	r := runSeed(seed, o, setup, nil)
	return o.atOut, r
}

// Verifies: [at-is-the-step]
// Fails if: the state -dst.at captures at step N (3 seeds, 5 steps each)
// differs from what a check run between steps captures at the last call
// before step N begins; the task it names as taking the step isn't the
// step log's; the stopped run is reported as failed; the user-written
// device's description is missing; or a capture is the same whatever the
// step (the five states of a seed must be five different ones).
func TestAtIsTheStep(t *testing.T) {
	for _, seed := range []uint64{1, 2, 3} {
		full := func() Result {
			o := atOpts
			o.recordSteps = true
			return runSeed(seed, o, atProgram(2*time.Millisecond), nil)
		}()
		total := len(full.stepLog)
		if total < 100 {
			t.Fatalf("seed %d: only %d steps: too few to tell steps apart", seed, total)
		}
		var seen []string
		for _, n := range []int{total / 16, total / 4, total / 2, total * 3 / 4, total - 1} {
			a, r := stopAt(seed, uint64(n), atProgram(2*time.Millisecond), nil)
			if r.Err != nil {
				t.Errorf("seed %d step %d: the stopped run failed: %v", seed, n, r.Err)
			}
			if !a.Reached || a.Step != uint64(n) {
				t.Errorf("seed %d: stopped at step %d, capture says %+v", seed, n, a.Step)
				continue
			}
			if a.Next != full.stepLog[n-1].Task {
				t.Errorf("seed %d step %d: taken by %s, the step log says %s", seed, n, a.Next, full.stepLog[n-1].Task)
			}
			var inRun *bundle.At
			o := atOpts
			o.recordSteps = true
			runSeed(seed, o, func(h *Harness) {
				atProgram(2 * time.Millisecond)(h)
				h.Always("capture", func() error {
					if h.sim.S.Steps() == uint64(n)-1 {
						inRun = h.capture(nil)
					}
					return nil
				})
			}, nil)
			if inRun == nil {
				t.Fatalf("seed %d step %d: the check never ran at step %d", seed, n, n-1)
			}
			if x, y := normalize(a), normalize(inRun); !reflect.DeepEqual(x, y) {
				t.Errorf("seed %d step %d: the stop's state differs from the in-run capture\nstop:   %+v\nin-run: %+v", seed, n, x, y)
			}
			prog := false
			for _, g := range a.Goroutines {
				for _, fr := range g.Stack {
					prog = prog || strings.Contains(fr, "at_internal_test.go")
					if strings.Contains(fr, "go-dst-kit/internal/") || strings.Contains(fr, "go-dst-kit/dst.") {
						t.Errorf("seed %d step %d: %s's stack holds a library frame: %s", seed, n, g.Task, fr)
					}
				}
			}
			if !prog {
				t.Errorf("seed %d step %d: no goroutine's stack holds a frame of the program", seed, n)
			}
			dev := false
			for _, c := range a.Components {
				dev = dev || strings.HasPrefix(c, "db/tally: tally: ")
			}
			if !dev {
				t.Errorf("seed %d step %d: no description of the user-written device in %q", seed, n, a.Components)
			}
			seen = append(seen, fmt.Sprint(normalize(a).Goroutines, a.Components, a.Time))
		}
		for i := range seen {
			for j := i + 1; j < len(seen); j++ {
				if seen[i] == seen[j] {
					t.Errorf("seed %d: two different steps captured the same state", seed)
				}
			}
		}
	}
}

// Verifies: [at-detects-drift]
// Fails if: a run whose code is the bundle's is reported as differing; a
// run whose code was edited (the clients' pause) isn't reported as
// differing at a step at or after the first difference, or reports a step
// log from which the first differing step isn't the one a full-run
// comparison finds; or an edit that only matters after step N is reported
// at N.
func TestAtDetectsDrift(t *testing.T) {
	const seed = 2
	run := func(pause time.Duration) []bundle.Step {
		o := atOpts
		o.recordSteps = true
		return bundleSteps(runSeed(seed, o, atProgram(pause), nil).stepLog, nil)
	}
	base, edited := run(2*time.Millisecond), run(3*time.Millisecond)
	_, same := bundle.FirstDifference(base, edited)
	if same {
		t.Fatal("the edit changed nothing in the run")
	}
	first := 0
	for first < len(base) && first < len(edited) && base[first] == edited[first] {
		first++
	}
	first++ // 1-based
	chk := func(n int) *atCheck { return &atCheck{base[n-1].Hash, base[n-1].Streams} }

	// The same code: matches.
	n := len(base) * 3 / 4
	if a, _ := stopAt(seed, uint64(n), atProgram(2*time.Millisecond), chk(n)); a.Checked != "same" || a.Steps != nil {
		t.Errorf("the bundle's own code is reported as %q (%d steps)", a.Checked, len(a.Steps))
	}
	// Edited code, asked at a step past the first difference: it differs, and
	// the step log names the first difference.
	a, _ := stopAt(seed, uint64(max(first+1, first)), atProgram(3*time.Millisecond), chk(first+1))
	if a.Checked != "differs" {
		t.Fatalf("the edit's first difference is step %d: at step %d the capture says %q", first, first+1, a.Checked)
	}
	cut := min(len(a.Steps), len(base))
	text, ok := bundle.FirstDifference(base[:first+1], a.Steps[:min(cut, first+1)])
	if ok || !strings.Contains(text, fmt.Sprintf("first difference at step %d,", first)) {
		t.Errorf("the capture's step log names another step than %d:\n%s", first, text)
	}
	// Asked before the first difference, the edit isn't there yet.
	if first > 2 {
		if a, _ := stopAt(seed, uint64(first-1), atProgram(3*time.Millisecond), chk(first-1)); a.Checked != "same" {
			t.Errorf("at step %d, before the edit's first difference (%d), the capture says %q", first-1, first, a.Checked)
		}
	}
	// A run too short to reach the step says so, with its steps.
	short, _ := stopAt(seed, uint64(len(base)*10), atProgram(2*time.Millisecond), &atCheck{1, 1})
	if short.Reached || short.TotalSteps == 0 || short.Checked != "differs" {
		t.Errorf("a step past the run's end: %+v", short.Reached)
	}
}
