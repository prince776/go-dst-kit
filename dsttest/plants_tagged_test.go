//go:build dstbugs

package dsttest_test

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dst/dstbugs"
	"github.com/prince776/go-dst-kit/dsttest"
)

// counter is the system: workers add to a total under a lock, with two
// planted bugs. Each check is named, and catches its own bug only.
func counter(h *dsttest.Harness) {
	var mu dst.Mutex
	total, added := 0, 0
	h.Go(func(w *dst.World) {
		var wg dst.WaitGroup
		for range 4 {
			wg.Go(w, func() {
				for range 5 {
					mu.Lock()
					v := total
					if dstbugs.Bug("lost-update") {
						mu.Unlock()
						w.Yield()
						mu.Lock()
					}
					total = v + 1
					if dstbugs.Bug("stall") && added == 9 {
						mu.Unlock()
						dst.MakeChan[int](w, 0).Recv() // planted: waits for a send no one makes
					}
					added++
					mu.Unlock()
					w.Sleep(time.Millisecond)
				}
			})
		}
		wg.Wait()
	})
	h.Always("never negative", func() error {
		if dstbugs.Bug("goes-negative") && added == 7 {
			total = -1
		}
		if total < 0 {
			return errors.New("total < 0")
		}
		return nil
	})
	h.Final("every add counted", func(w *dst.World) error {
		if total != added {
			return fmt.Errorf("total %d, added %d", total, added)
		}
		return nil
	})
}

// Runs from TestPlantsTaggedBuild.
//
// Verifies: [worker-replays-earlier] (Plants)
// Fails if: a sweep after Plants, in the same test, fails: its workers
// meet Plants' subtests and their runs, which must be the ones the
// test's process made and return what they did there.
func TestPlantsThenSweep(t *testing.T) {
	o := dsttest.Options{Seeds: 5, KeepGoing: true}
	dsttest.Plants(t, o, counter, []dsttest.Plant{
		{Bug: "lost-update", Checks: []string{"every add counted"}, Why: "a read-modify-write across an unlock"},
	})
	if t.Failed() {
		t.Fatal("the table failed")
	}
	if rep := dsttest.Sweep(t, o, counter); !rep.OK() {
		t.Fatalf("the sweep after the table: %d of %d seeds failed", len(rep.Failed), rep.Runs)
	}
}

// Runs from TestPlantsTaggedBuild. Fails if Plants doesn't pass a
// correct table: the baseline passing, each plant caught by its check.
func TestPlantsTagged(t *testing.T) {
	dsttest.Plants(t, dsttest.Options{Seeds: 20, KeepGoing: true}, counter, []dsttest.Plant{
		{Bug: "lost-update", Checks: []string{"every add counted"}, Why: "a read-modify-write across an unlock"},
		{Bug: "goes-negative", Checks: []string{"never negative"}, Why: "the total goes below zero"},
		{Bug: "stall", Checks: []string{dsttest.WorkloadFinishes}, Why: "a worker waits forever"},
	})
}

// Runs from TestPlantsTaggedBuild, which expects it to fail: a plant
// listing the wrong check, and one whose switch the sweep never
// reaches.
func TestPlantsTaggedMisnamed(t *testing.T) {
	if os.Getenv("DSTTEST_PLANTS_MUST_FAIL") == "" {
		t.Skip("meant to fail: TestPlantsTaggedBuild runs it")
	}
	dsttest.Plants(t, dsttest.Options{Seeds: 5, KeepGoing: true}, counter, []dsttest.Plant{
		{Bug: "lost-update", Checks: []string{"never negative"}},
		{Bug: "never-placed", Checks: []string{"never negative"}},
	})
}

// Runs from TestPlantsTaggedBuild, which expects its baseline to fail:
// the system is broken with no plant.
func TestPlantsTaggedBrokenBaseline(t *testing.T) {
	if os.Getenv("DSTTEST_PLANTS_MUST_FAIL") == "" {
		t.Skip("meant to fail: TestPlantsTaggedBuild runs it")
	}
	broken := func(h *dsttest.Harness) {
		counter(h)
		h.Final("broken anyway", func(w *dst.World) error { return errors.New("always") })
	}
	dsttest.Plants(t, dsttest.Options{Seeds: 3}, broken, nil)
}

// gatedPlant fails only past six gates of 1 in 4 each, with the plant on:
// a sweep of 600 seeds expects 0.15 failures, exploring by progress finds
// several.
func gatedPlant(h *dsttest.Harness) {
	level, doomed := int64(0), false
	h.Progress("level", func() int64 { return level })
	h.Go(func(w *dst.World) {
		for round := range 80 {
			if round%10 == 9 && !doomed {
				if w.Rand().IntN(4) != 0 {
					doomed = true
				} else {
					level++
				}
			}
			w.Sleep(time.Millisecond)
		}
	})
	h.Final("gates hold", func(*dst.World) error {
		if dstbugs.Bug("past-gates") && level >= 6 {
			return errors.New("past the sixth gate")
		}
		return nil
	})
}

// Runs from TestPlantsTaggedBuild. Fails if Plants ignores
// Options.Explore.Runs: a sweep never catches this plant, exploration does.
func TestPlantsTaggedExplore(t *testing.T) {
	o := dsttest.Options{Seeds: 600, Explore: dsttest.ExploreOptions{Runs: 600, By: []string{"progress"}}, KeepGoing: true,
		FaultPhase: 200 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}
	dsttest.Plants(t, o, gatedPlant, []dsttest.Plant{
		{Bug: "past-gates", Checks: []string{"gates hold"}, Why: "a bug behind six gates"},
	})
}
