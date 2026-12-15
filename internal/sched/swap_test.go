package sched_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// busy is a program with many steps several goroutines could take: four
// workers ("w 1".."w 4", the names hold a space) each draw, take a shared
// lock and yield 30 times; one of them naps, so a timer wakes it.
func busy(w *dst.World) {
	var mu dst.Mutex
	var wg dst.WaitGroup
	total := 0
	for i := 1; i <= 4; i++ {
		wg.Add(1)
		w.GoNamed(fmt.Sprintf("w %d", i), func() {
			defer wg.Done()
			for range 30 {
				n := w.Rand().IntN(10)
				mu.Lock()
				total += n
				mu.Unlock()
				w.Gosched()
				if i == 4 && n == 0 {
					w.Sleep(time.Millisecond)
				}
			}
		})
	}
	wg.Wait()
}

type swapRun struct {
	r     simworld.Result
	steps []sched.StepRecord
}

func runSwaps(seed uint64, pct int, swaps []sched.Swap, from, to uint64) swapRun {
	s := simworld.New(simworld.Options{Seed: seed, RecordSteps: true, PCTDepth: pct, PCTHorizon: 200, Swaps: swaps, RunnableFrom: from, RunnableTo: to})
	r := s.Run(busy)
	out := swapRun{r, s.S.StepLog()}
	s.Release()
	return out
}

// Verifies: [swap-changes-one-pick] [runnable-recorded]
// Fails if, for each step of a run where another goroutine could have
// run (under uniform scheduling and under PCT, depths 1 and 3), a run
// swapping that goroutine in doesn't take steps 1..s-1 exactly as the
// run without it, or step s's record doesn't name it, keep the
// original's Streams and differ in Hash; or a run listing the runnable
// goroutines over a range differs in any decision from one that doesn't,
// lists them outside the range, or leaves the picked one out of a step's
// list; or a run with no swaps (and no list) differs from one recording
// nothing (its fingerprint and steps).
func TestSwapChangesOnePick(t *testing.T) {
	checked := 0
	for _, pct := range []int{0, 1, 3} {
		for seed := uint64(1); seed <= 3; seed++ {
			plain := simworld.New(simworld.Options{Seed: seed, PCTDepth: pct, PCTHorizon: 200})
			pr := plain.Run(busy)
			plain.Release()
			base := runSwaps(seed, pct, nil, 0, 0)
			if base.r.Err != nil || pr.Fingerprint != base.r.Fingerprint || pr.Steps != base.r.Steps {
				t.Fatalf("pct %d seed %d: recording moved the run: %v %x/%d vs %x/%d", pct, seed, base.r.Err, pr.Fingerprint, pr.Steps, base.r.Fingerprint, base.r.Steps)
			}
			n := uint64(len(base.steps))
			listed := runSwaps(seed, pct, nil, 10, n-10)
			if listed.r.Fingerprint != base.r.Fingerprint || listed.r.Steps != base.r.Steps {
				t.Fatalf("pct %d seed %d: listing the runnable goroutines moved the run", pct, seed)
			}
			var at []uint64
			for k, rec := range listed.steps {
				s := uint64(k + 1)
				if (s < 10 || s > n-10) != (len(rec.Runnable) == 0) {
					t.Fatalf("pct %d seed %d step %d: runnable list %v outside or missing inside 10..%d", pct, seed, s, rec.Runnable, n-10)
				}
				found := false
				for _, g := range rec.Runnable {
					found = found || g.Task == rec.Task
					if g.At == "" {
						t.Fatalf("step %d: %s has no site", s, g.Task)
					}
				}
				if len(rec.Runnable) > 0 && !found {
					t.Fatalf("pct %d seed %d step %d: the picked %s isn't among %v", pct, seed, s, rec.Task, rec.Runnable)
				}
				if len(rec.Runnable) > 1 && k%7 == 0 {
					at = append(at, s)
				}
			}
			for _, s := range at {
				rec := listed.steps[s-1]
				g := rec.Runnable[0].Task
				if g == rec.Task {
					g = rec.Runnable[1].Task
				}
				sw := runSwaps(seed, pct, []sched.Swap{{Step: s, Task: g}}, 0, 0)
				if sw.r.Err != nil && strings.Contains(sw.r.Err.Error(), "swap") {
					t.Fatalf("pct %d seed %d: swap %d=%s: %v", pct, seed, s, g, sw.r.Err)
				}
				for k := uint64(0); k+1 < s; k++ {
					if fmt.Sprint(sw.steps[k]) != fmt.Sprint(base.steps[k]) {
						t.Fatalf("pct %d seed %d swap at %d: step %d differs:\n%v\n%v", pct, seed, s, k+1, sw.steps[k], base.steps[k])
					}
				}
				got, was := sw.steps[s-1], base.steps[s-1]
				if got.Task != g || got.Streams != was.Streams || got.Hash == was.Hash {
					t.Fatalf("pct %d seed %d swap at %d to %s: record %+v, the original's %+v", pct, seed, s, g, got, was)
				}
				checked++
			}
		}
	}
	if checked < 30 {
		t.Fatalf("only %d swaps checked", checked)
	}
	t.Logf("%d swaps checked", checked)
}

// Verifies: [swap-is-checked]
// Fails if a swap naming a goroutine that can't take its step doesn't
// fail the run as misuse naming the goroutines that could (and takes the
// step anyway), or a swap after the run's end doesn't fail it, saying
// how the run ended.
func TestSwapIsChecked(t *testing.T) {
	base := runSwaps(1, 0, nil, 1, 1000)
	var s uint64
	for k, rec := range base.steps {
		if len(rec.Runnable) > 1 {
			s = uint64(k + 1)
			break
		}
	}
	r := runSwaps(1, 0, []sched.Swap{{Step: s, Task: "nobody#99"}}, 0, 0)
	var mis *sched.MisuseError
	if !errors.As(r.r.Err, &mis) || !strings.Contains(r.r.Err.Error(), `"nobody#99" can't take the step`) || !strings.Contains(r.r.Err.Error(), strings.Split(base.steps[s-1].Runnable[0].Task, "#")[0]) {
		t.Fatalf("a swap to no goroutine: %v", r.r.Err)
	}
	if uint64(len(r.steps)) != s-1 {
		t.Fatalf("the failed swap's step was taken: %d steps, the swap at %d", len(r.steps), s)
	}
	end := uint64(len(base.steps))
	r = runSwaps(1, 0, []sched.Swap{{Step: end + 5, Task: base.steps[0].Task}}, 0, 0)
	if !errors.As(r.r.Err, &mis) || !strings.Contains(r.r.Err.Error(), fmt.Sprintf("swap at step %d never came: the run ended at step %d (it passed)", end+5, end)) {
		t.Fatalf("a swap after the end: %v", r.r.Err)
	}
}
