// Package dstkit runs deterministic simulations over many seeds and reports
// what failed, how to replay it, and whether the simulation is still
// deterministic.
//
// go-dst-kit is a library for deterministic simulation testing (DST) in the
// style of FoundationDB and TigerBeetle:
//
//   - The component under test is a sans-IO state machine. It doesn't start
//     goroutines, read the clock or touch the OS. It is driven by method
//     calls (a tick, a message, a request), and it acts on the world only
//     through the interfaces in package platform.
//   - In production, package osplatform implements those interfaces and a
//     small driver goroutine feeds the state machine.
//   - In tests, a simulation wires them to sim (event loop and seeded
//     randomness), simfs (a crash-prone disk) and simnet (an unreliable
//     network). One seed decides every delay, fault and random choice, so a
//     failure replays exactly and an hour of cluster time runs in
//     milliseconds.
//   - Oracles in package check judge the run, and this package sweeps seeds
//     and checks that each seed replays identically.
//
// You write one function, RunFunc: build a simulated world from a seed,
// run it, check it, and return an Outcome. Sweep runs it over many seeds in
// parallel (each seed is single-threaded). Replay runs one. CheckDeterminism
// runs a seed twice and compares fingerprints.
//
// See docs/ for the method: turning goroutine code into state machines,
// adopting it incrementally, the fault model, and writing a harness.
//
// Children: Sweep, Replay, CheckDeterminism, Outcome
// Depends on: check (Coverage)
package dstkit

import (
	"fmt"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/prince776/go-dst-kit/check"
)

// Outcome is the result of simulating one seed.
type Outcome struct {
	Seed uint64
	// Err is the first violated invariant, or nil if the run passed.
	Err error
	// Fingerprint and Checkpoints come from the run's sim.Loop. Two runs
	// of the same seed must produce the same values.
	Fingerprint uint64
	Checkpoints []uint64
	// Steps and SimTime are the events run and the virtual time covered.
	Steps   uint64
	SimTime time.Duration
	// Coverage counts the behaviours the run reached.
	Coverage check.Coverage
	// Inconclusive marks a run whose oracle couldn't decide (for example a
	// linearizability search over budget). It is not a failure.
	Inconclusive bool
	// Detail is free-form extra information for reports (for example a
	// linearizability explanation).
	Detail string
}

// RunFunc simulates one seed. It must be deterministic: the same seed must
// give the same Outcome. It must not share mutable state with other calls,
// because Sweep runs it concurrently for different seeds.
type RunFunc func(seed uint64) Outcome

// Divergence describes a seed that did not replay identically.
type Divergence struct {
	Seed         uint64
	First, Again uint64 // the two fingerprints
	// FromCheckpoint and ToCheckpoint bound where the runs first differed:
	// the fingerprints agree up to checkpoint FromCheckpoint and differ at
	// ToCheckpoint (indexes into Outcome.Checkpoints). ToCheckpoint is -1
	// if every common checkpoint agrees (the runs differ after the last
	// one, or in length).
	FromCheckpoint, ToCheckpoint int
}

func (d Divergence) String() string {
	if d.ToCheckpoint < 0 {
		return fmt.Sprintf("seed %d is nondeterministic: fingerprints %016x vs %016x; all common checkpoints agree, so the runs differ after checkpoint %d",
			d.Seed, d.First, d.Again, d.FromCheckpoint)
	}
	return fmt.Sprintf("seed %d is nondeterministic: fingerprints %016x vs %016x; first difference between checkpoints %d and %d",
		d.Seed, d.First, d.Again, d.FromCheckpoint, d.ToCheckpoint)
}

// CheckDeterminism runs seed twice and compares the runs. It returns the
// first outcome, and a Divergence if the fingerprints, checkpoints or step
// counts differ.
//
// Verified:
//   - [detects-divergence] Two runs that differ in fingerprint, checkpoint
//     or step count are reported, with the checkpoint window where they
//     first differ. Two identical runs are not.
func CheckDeterminism(run RunFunc, seed uint64) (Outcome, *Divergence) {
	a, b := run(seed), run(seed)
	return a, compare(seed, a, b)
}

func compare(seed uint64, a, b Outcome) *Divergence {
	n := min(len(a.Checkpoints), len(b.Checkpoints))
	for i := range n {
		if a.Checkpoints[i] != b.Checkpoints[i] {
			return &Divergence{Seed: seed, First: a.Fingerprint, Again: b.Fingerprint, FromCheckpoint: i - 1, ToCheckpoint: i}
		}
	}
	if a.Fingerprint != b.Fingerprint || a.Steps != b.Steps || len(a.Checkpoints) != len(b.Checkpoints) {
		return &Divergence{Seed: seed, First: a.Fingerprint, Again: b.Fingerprint, FromCheckpoint: n - 1, ToCheckpoint: -1}
	}
	return nil
}

// Replay runs one seed.
func Replay(run RunFunc, seed uint64) Outcome { return run(seed) }

// SweepOptions configure Sweep.
type SweepOptions struct {
	Start uint64 // first seed
	Count int    // number of seeds; Start .. Start+Count-1
	// Parallel is the number of seeds run at once. Zero means
	// runtime.NumCPU().
	Parallel int
	// FailFast stops starting new seeds after the first failure or
	// divergence.
	FailFast bool
	// CheckDeterminism runs every seed twice and reports divergences.
	CheckDeterminism bool
	// OnOutcome, if set, is called after each seed (from multiple
	// goroutines, one call at a time).
	OnOutcome func(Outcome, *Divergence)
}

// Report summarizes a sweep.
type Report struct {
	Runs             int
	Failed           []Outcome    // sorted by seed
	Nondeterministic []Divergence // sorted by seed
	Inconclusive     int
	SimTime          time.Duration
	Steps            uint64
	Wall             time.Duration
	Coverage         check.Coverage
}

// OK reports whether every seed passed and replayed identically.
func (r Report) OK() bool { return len(r.Failed) == 0 && len(r.Nondeterministic) == 0 }

// Speedup is simulated time per wall-clock time.
func (r Report) Speedup() float64 {
	if r.Wall <= 0 {
		return 0
	}
	return r.SimTime.Seconds() / r.Wall.Seconds()
}

// Sweep runs seeds Start..Start+Count-1 and reports the failures.
//
// The report doesn't depend on Parallel or scheduling, except for which
// seeds were skipped after a FailFast stop.
//
// Verified:
//   - [sweep-runs-each-seed-once] Without FailFast every seed in the range
//     runs exactly once (twice with CheckDeterminism), whatever Parallel is.
//   - [sweep-report-is-ordered] Failed and Nondeterministic are sorted by
//     seed, so the report doesn't depend on which goroutine finished first.
//   - [sweep-sums] Runs, SimTime, Steps, Inconclusive and Coverage are the
//     sums over the seeds that ran.
func Sweep(run RunFunc, opts SweepOptions) Report {
	par := opts.Parallel
	if par <= 0 {
		par = runtime.NumCPU()
	}
	t0 := time.Now()
	var (
		mu   sync.Mutex
		rep  Report
		next = opts.Start
		end  = opts.Start + uint64(opts.Count)
		stop bool
		wg   sync.WaitGroup
	)
	for range par {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if stop || next >= end {
					mu.Unlock()
					return
				}
				seed := next
				next++
				mu.Unlock()

				var out Outcome
				var div *Divergence
				if opts.CheckDeterminism {
					out, div = CheckDeterminism(run, seed)
				} else {
					out = run(seed)
				}

				mu.Lock()
				rep.Runs++
				rep.SimTime += out.SimTime
				rep.Steps += out.Steps
				rep.Coverage.Merge(&out.Coverage)
				if out.Inconclusive {
					rep.Inconclusive++
				}
				if out.Err != nil {
					rep.Failed = append(rep.Failed, out)
				}
				if div != nil {
					rep.Nondeterministic = append(rep.Nondeterministic, *div)
				}
				if opts.FailFast && (out.Err != nil || div != nil) {
					stop = true
				}
				if opts.OnOutcome != nil {
					opts.OnOutcome(out, div)
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	rep.Wall = time.Since(t0)
	sort.Slice(rep.Failed, func(i, j int) bool { return rep.Failed[i].Seed < rep.Failed[j].Seed })
	sort.Slice(rep.Nondeterministic, func(i, j int) bool {
		return rep.Nondeterministic[i].Seed < rep.Nondeterministic[j].Seed
	})
	return rep
}
