package dsttest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/why"
)

// addInWorker is the planted ordering bug of examples/mistakes/workerpool
// (AddInWorker) in small: the worker calls wg.Add itself, so a closer
// that waits on wg before the worker's first step closes the results
// early and the one result is lost: once main waits for the results, the
// closer and the worker are the two goroutines that can run, and the
// closer going first loses the result (about half the seeds).
func addInWorker(h *Harness) {
	h.Host("a", func(w *dst.World) {
		var wg dst.WaitGroup
		results := dst.MakeChan[int](w, 0)
		w.GoNamed("worker", func() {
			wg.Add(1)
			defer wg.Done()
			results.Send(1)
		})
		w.GoNamed("closer", func() {
			wg.Wait()
			results.Close()
		})
		got := 0
		for range results.All() {
			got++
		}
		if got != 1 {
			h.Fail(fmt.Errorf("%d results, want 1", got))
		}
		w.Sleep(time.Hour)
	})
}

// orderLuck fails on a 1 in 997 value of a number three goroutines
// update in turn, yielding between updates: which value comes depends on
// the order they ran in, so a swap in the failing step avoids it, but a
// fresh order is as likely to fail later as without the swap. (Goroutines
// woken by timers at one instant don't race: each runs before the next
// timer fires. Yields do.)
func orderLuck(h *Harness) {
	h.Host("a", func(w *dst.World) {
		seq := uint64(1)
		for i := range 3 {
			w.GoNamed(fmt.Sprintf("tick %d", i), func() {
				for range 100 {
					w.Gosched()
					seq = (seq*7 + uint64(i) + 1) % 1_000_003
					if seq%997 == 0 {
						h.Fail(fmt.Errorf("an unlucky order: %d", seq))
					}
				}
			})
		}
		w.Sleep(time.Hour)
	})
}

// changesFor is dst why's answer for the first failing seed of setup
// scheduled by PCT (pct) or uniformly.
func changesFor(t *testing.T, setup func(h *Harness), pct bool) (uint64, why.Answer) {
	t.Helper()
	o := Options{FaultPhase: 200 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1, inProcess: true, callLog: true}
	for seed := uint64(1); seed <= 300; seed++ {
		if (drawSettings(seed, 0).PCTDepth > 0) != pct || runSeed(seed, o, setup, nil).Err == nil {
			continue
		}
		run := newRunner(t, o, setup)
		defer run.Close()
		a := answerWhy(run, why.Request{Path: fmt.Sprint(seed)}, t.Logf)
		if a.Error != "" || a.Changes == nil {
			t.Fatalf("seed %d: %s", seed, a.Error)
		}
		t.Logf("seed %d (%s): fails at %d: %s; curve %+v", seed, drawSettings(seed, o.FaultPhase+o.RecoveryPhase).String(), a.Curve.F, a.Message, a.Curve.Points)
		return seed, a
	}
	t.Fatal("no failing seed in 300")
	return 0, why.Answer{}
}

// Verifies: [why-change-names-the-pair]
// The planted ordering bug, on a seed scheduled uniformly and on one by
// PCT: Fails if part 2 doesn't name, as a swap that avoids it, the
// worker (about to start: its first statement is the wg.Add) taking a
// step instead of the closer, or that swap's path doesn't replay as a
// pass.
func TestWhyChangeNamesThePair(t *testing.T) {
	if testing.Short() {
		t.Skip("about 800 runs")
	}
	for _, pct := range []bool{false, true} {
		namesThePair(t, pct)
	}
}

func namesThePair(t *testing.T, pct bool) {
	seed, a := changesFor(t, addInWorker, pct)
	cs := a.Changes
	t.Logf("seed %d: %s; range (%d, %d] %s, %d of %d tried", seed, cs.Verdict, cs.From, cs.To, cs.Range, cs.Tried, cs.InRange)
	var pair *why.Change
	for i, ch := range cs.Changes {
		t.Logf("  %s %d %s (%s) instead of %s (%s): %s %s %d/%d", ch.Kind, ch.Step, ch.Goroutine, ch.GoroutineAt, ch.Instead, ch.InsteadAt, ch.Outcome, ch.Label, ch.After, ch.Without)
		if ch.Kind == why.Swap && ch.Label == why.AvoidsIt && strings.Contains(ch.Goroutine, "worker") && strings.HasPrefix(ch.GoroutineAt, "go ") && strings.Contains(ch.Instead, "closer") {
			pair = &cs.Changes[i]
		}
	}
	if cs.Verdict != why.AvoidsIt || pair == nil {
		t.Fatalf("seed %d: verdict %q, no swap of the worker's start for the closer that avoids it", seed, cs.Verdict)
	}
	p, err := ParsePath(pair.Path)
	if err != nil {
		t.Fatal(err)
	}
	o := Options{FaultPhase: 200 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}
	if r := runPath(p, o, addInWorker, nil); r.Err != nil {
		t.Fatalf("%v: %v", p, r.Err)
	}
}

// Verifies: [why-luck-check]
// A lucky pass: the failure comes from a rare order of three goroutines
// in the failing step, so a swap there passes on this path, but futures
// fail as often with it as without it (a seed scheduled uniformly: under
// PCT a future keeps the priorities, and so the order). Fails if no
// change passes, a pass is labelled "avoids it", or the verdict isn't
// "passes on this path only".
func TestWhyLuckyPass(t *testing.T) {
	if testing.Short() {
		t.Skip("about 400 runs")
	}
	seed, a := changesFor(t, orderLuck, false)
	cs := a.Changes
	t.Logf("seed %d (%s): %s; range (%d, %d] %s, %d of %d tried", seed, a.Curve.Verdict, cs.Verdict, cs.From, cs.To, cs.Range, cs.Tried, cs.InRange)
	passes := 0
	for _, ch := range cs.Changes {
		if ch.Outcome == why.Passes {
			passes++
			t.Logf("  %s %d %s instead of %s: %s %d/%d", ch.Kind, ch.Step, ch.Goroutine, ch.Instead, ch.Label, ch.After, ch.Without)
			if ch.Label != why.ThisPathOnly {
				t.Errorf("a lucky pass labelled %q", ch.Label)
			}
		}
	}
	if passes == 0 || cs.Verdict != why.ThisPathOnly {
		t.Fatalf("seed %d: %d passes, verdict %q", seed, passes, cs.Verdict)
	}
}
