package dstkit

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/sim"
)

// toyRun is a small deterministic simulation: events traced on a loop. If
// leak is set, the order of a map iteration leaks into the trace, which is
// the most common way nondeterminism creeps into Go simulations.
func toyRun(leak bool, failEvery uint64) RunFunc {
	return func(seed uint64) Outcome {
		l := sim.NewLoop()
		l.CheckpointEvery = 10
		r := sim.NewRand(seed)
		m := map[int]bool{}
		for i := range 20 {
			m[i] = true
		}
		for i := range 100 {
			l.At(time.Duration(r.Intn(1000)), func() {
				l.Trace("e", uint64(i))
				if leak && i == 50 {
					for k := range m {
						l.Trace("k", uint64(k))
					}
				}
			})
		}
		for l.Step() {
		}
		out := Outcome{Seed: seed, Fingerprint: l.Fingerprint(), Checkpoints: l.Checkpoints(), Steps: l.Steps(), SimTime: l.Now()}
		out.Coverage.Hit("ran")
		if seed%7 == 0 {
			out.Coverage.Hit("seven")
		}
		if failEvery > 0 && seed%failEvery == 0 {
			out.Err = fmt.Errorf("seed %d fails", seed)
		}
		if seed%11 == 0 {
			out.Inconclusive = true
		}
		return out
	}
}

func TestLaw_DetectsDivergence(t *testing.T) {
	for seed := range uint64(20) {
		if _, d := CheckDeterminism(toyRun(false, 0), seed); d != nil {
			t.Fatalf("deterministic run reported: %v", d)
		}
	}
	found := 0
	for seed := range uint64(20) {
		_, d := CheckDeterminism(toyRun(true, 0), seed)
		if d == nil {
			continue
		}
		found++
		if d.FromCheckpoint >= d.ToCheckpoint && d.ToCheckpoint != -1 {
			t.Fatalf("bad window %+v", d)
		}
	}
	if found < 18 {
		t.Fatalf("map-order leak detected in only %d of 20 seeds", found)
	}
	// Differences only in step count are reported too.
	a := Outcome{Fingerprint: 1, Steps: 10}
	b := Outcome{Fingerprint: 1, Steps: 11}
	if compare(0, a, b) == nil {
		t.Fatal("different step counts not reported")
	}
	// A window points at the first differing checkpoint.
	c := Outcome{Fingerprint: 1, Checkpoints: []uint64{1, 2, 3, 4}}
	e := Outcome{Fingerprint: 2, Checkpoints: []uint64{1, 2, 9, 4}}
	if d := compare(0, c, e); d == nil || d.FromCheckpoint != 1 || d.ToCheckpoint != 2 {
		t.Fatalf("window = %+v, want 1..2", d)
	}
}

func TestLaw_SweepRunsEachSeedOnce(t *testing.T) {
	for _, par := range []int{1, 3, 16} {
		for _, det := range []bool{false, true} {
			var mu sync.Mutex
			calls := map[uint64]int{}
			run := func(seed uint64) Outcome {
				mu.Lock()
				calls[seed]++
				mu.Unlock()
				return toyRun(false, 0)(seed)
			}
			rep := Sweep(run, SweepOptions{Start: 100, Count: 50, Parallel: par, CheckDeterminism: det})
			want := 1
			if det {
				want = 2
			}
			if len(calls) != 50 || rep.Runs != 50 {
				t.Fatalf("par=%d det=%v: ran %d distinct seeds, Runs=%d", par, det, len(calls), rep.Runs)
			}
			for s := uint64(100); s < 150; s++ {
				if calls[s] != want {
					t.Fatalf("par=%d det=%v: seed %d ran %d times, want %d", par, det, s, calls[s], want)
				}
			}
		}
	}
}

func TestLaw_SweepReportIsOrdered(t *testing.T) {
	for range 5 {
		rep := Sweep(toyRun(true, 3), SweepOptions{Start: 1, Count: 60, Parallel: 8, CheckDeterminism: true})
		for i := 1; i < len(rep.Failed); i++ {
			if rep.Failed[i-1].Seed >= rep.Failed[i].Seed {
				t.Fatal("Failed not sorted by seed")
			}
		}
		for i := 1; i < len(rep.Nondeterministic); i++ {
			if rep.Nondeterministic[i-1].Seed >= rep.Nondeterministic[i].Seed {
				t.Fatal("Nondeterministic not sorted by seed")
			}
		}
		if len(rep.Failed) != 20 || rep.OK() {
			t.Fatalf("%d failures, want 20", len(rep.Failed))
		}
	}
}

func TestLaw_SweepSums(t *testing.T) {
	run := toyRun(false, 0)
	rep := Sweep(run, SweepOptions{Start: 1, Count: 77, Parallel: 5})
	var simTime time.Duration
	var steps uint64
	inc := 0
	for s := uint64(1); s <= 77; s++ {
		o := run(s)
		simTime += o.SimTime
		steps += o.Steps
		if o.Inconclusive {
			inc++
		}
	}
	if rep.SimTime != simTime || rep.Steps != steps || rep.Inconclusive != inc {
		t.Fatalf("sums: sim %v/%v steps %d/%d inconclusive %d/%d", rep.SimTime, simTime, rep.Steps, steps, rep.Inconclusive, inc)
	}
	if rep.Coverage.Count("ran") != 77 || rep.Coverage.Count("seven") != 11 {
		t.Fatalf("coverage ran=%d seven=%d", rep.Coverage.Count("ran"), rep.Coverage.Count("seven"))
	}
	if !rep.OK() || rep.Speedup() <= 0 {
		t.Fatalf("OK=%v speedup=%v", rep.OK(), rep.Speedup())
	}
}

func TestFailFastStops(t *testing.T) {
	rep := Sweep(func(seed uint64) Outcome {
		if seed == 5 {
			return Outcome{Seed: seed, Err: errors.New("boom")}
		}
		return Outcome{Seed: seed}
	}, SweepOptions{Start: 1, Count: 10000, Parallel: 1, FailFast: true})
	if rep.Runs != 5 || len(rep.Failed) != 1 {
		t.Fatalf("FailFast with one worker: Runs=%d failed=%d, want 5 and 1", rep.Runs, len(rep.Failed))
	}
}
