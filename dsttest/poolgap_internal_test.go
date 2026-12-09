package dsttest

import (
	"flag"
	"io"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// The pool gap in small: a workload whose schedule depends on what the
// process ran before it — a pooled buffer's capacity (TestPoolsEmptied-
// BetweenSeeds), package state (TestRerunFreshProcess) — and the two
// fixes for it: the GCs before each seed, and the reruns in fresh
// workers.

// pooled is the workload's process-wide pool: what a previous run in this
// process left in it, and what the runner empties (two GCs) before each
// seed by default.
var pooled = sync.Pool{New: func() any { return make([]byte, 0, 4<<10) }}

const (
	payloadSize = 256 << 10
	coldChunk   = 4 << 10  // what pooled.New hands out
	warmChunk   = 64 << 10 // what a previous run leaves behind
)

// poolGapSetup writes a fixed payload into a dst.Pipe in chunks the size
// of the buffer pooled hands out. A run finding the pool empty (New's
// 4 KiB) writes it in 64 chunks; one finding a previous run's 64 KiB
// buffer writes it in 4. Every write is a scheduling point, so the two
// contexts give the seed a different fingerprint — the pool gap. The run
// leaves four buffers behind for the next run in its process, as an
// encoder that pools its buffers would.
func poolGapSetup(h *Harness) {
	payload := make([]byte, payloadSize)
	pr, pw := dst.Pipe(h.World())
	h.Go(func(w *dst.World) { // reader: drain the pipe
		io.Copy(io.Discard, pr)
	})
	h.Go(func(w *dst.World) { // producer: write the payload in pooled chunks
		chunk := cap(pooled.Get().([]byte))
		if chunk <= 0 {
			chunk = coldChunk
		}
		for n := 0; n < payloadSize; {
			end := min(n+chunk, payloadSize)
			pw.Write(payload[n:end])
			n = end
		}
		pw.Close()
		for range 4 { // leave buffers behind: one private slot, three shared
			pooled.Put(make([]byte, 0, warmChunk))
		}
	})
}

// Verifies: [pools-emptied-between-seeds]
// A sweep of a workload whose schedule depends on what a previous run
// left in a process-wide sync.Pool: every seed's fingerprint is the
// fresh-process one (each seed's reference, run in this process after two
// GCs emptied its pools) with Options.FreshPools, and without it (the
// default) the contamination is back: some seeds' fingerprints differ
// from their references'. Fails if a FreshPools worker's seed ran with a
// pooled buffer, or if the default showed no contamination (against
// vacuity: the FreshPools half would prove nothing).
func TestPoolsEmptiedBetweenSeeds(t *testing.T) {
	if *flagFreshPools {
		// The suite runs with -dst.freshpools: defaults() turns the GCs on
		// for every run, so the default half can't show contamination.
		t.Skip("running with -dst.freshpools: every run empties the pools")
	}
	needWorkers(t)
	const nSeeds = 8
	paths := make([]Path, nSeeds)
	refs := make([]uint64, nSeeds)
	for i := range paths {
		paths[i] = Path{Seed: uint64(i + 1)}
		runtime.GC()
		runtime.GC() // the reference runs in this process: empty its pools first
		ref := RunSeed(uint64(i+1), Options{FaultPhase: 50 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond, DeterminismChecks: -1}, poolGapSetup, nil)
		if ref.Err != nil {
			t.Fatalf("seed %d's reference run: %v", i+1, ref.Err)
		}
		refs[i] = ref.Fingerprint
	}
	// Every runner first, then the comparisons (see the package doc's
	// "Worker processes").
	gots := make([][]Result, 2)
	for k, fresh := range []bool{true, false} {
		o := Options{Seeds: nSeeds, Parallel: 2, FaultPhase: 50 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond, DeterminismChecks: -1, FreshPools: fresh}
		r := newRunner(t, o, poolGapSetup)
		res, _ := r.runAll(paths, -1, false)
		gots[k] = res
		r.Close()
	}
	for i, res := range gots[0] {
		if res.Err != nil {
			t.Fatalf("seed %d: %v", res.Seed, res.Err)
		}
		if res.Fingerprint != refs[i] {
			t.Errorf("seed %d ran with a pooled buffer: fingerprint %016x, a fresh process's %016x", res.Seed, res.Fingerprint, refs[i])
		}
	}
	differ := 0
	for i, res := range gots[1] {
		if res.Err != nil {
			t.Fatalf("default pools, seed %d: %v", res.Seed, res.Err)
		}
		if res.Fingerprint != refs[i] {
			differ++
		}
	}
	if differ == 0 {
		t.Fatal("without FreshPools no seed's run saw a pooled buffer (the FreshPools half proved nothing)")
	}
}

// lastChunk is the buffer capacity the workload's previous run in this
// process left for the next (0: none). Package state, not a pool: the
// GCs between seeds don't empty it — a seed whose chunking depends on it
// is what [rerun-fresh-process] catches, where [pools-emptied-between-
// seeds] catches the pooled-buffer case.
var lastChunk atomic.Int64

// freshWarmSetup is poolGapSetup's workload with the pooled buffer
// replaced by package state: a fresh process's first run writes the
// payload in coldChunk-sized chunks (64 of them), every run after one in
// the same process writes it in warmChunk-sized ones (4) — a different
// schedule (the run's fingerprint), decided by the process's history,
// not the seed's.
func freshWarmSetup(h *Harness) {
	payload := make([]byte, payloadSize)
	pr, pw := dst.Pipe(h.World())
	h.Go(func(w *dst.World) { // reader: drain the pipe
		io.Copy(io.Discard, pr)
	})
	h.Go(func(w *dst.World) { // producer: write the payload in chunks the process's history sizes
		chunk := int(lastChunk.Load())
		h.Note("cold", chunk == 0)
		if chunk <= 0 {
			chunk = coldChunk
		}
		for n := 0; n < payloadSize; {
			end := min(n+chunk, payloadSize)
			pw.Write(payload[n:end])
			n = end
		}
		pw.Close()
		lastChunk.Store(warmChunk) // leave this capacity for the next run in the process
	})
}

// Verifies: [rerun-fresh-process]
// A sweep whose runs differ with the process's history (package state the
// GCs between seeds don't empty): a seed whose run followed earlier runs
// in its worker is reported nondeterministic, and one whose run was its
// worker's first is not — its rerun, in a worker that has run no job,
// plays it the same. Fails if a warm seed isn't reported, a fresh one is,
// or no seed is both (against vacuity).
func TestRerunFreshProcess(t *testing.T) {
	needWorkers(t)
	old := flag.Lookup("dst.bundle").Value.String()
	flag.Set("dst.bundle", "off") // the pins write no bundles
	defer flag.Set("dst.bundle", old)
	const nSeeds = 6
	paths := make([]Path, nSeeds)
	for i := range paths {
		paths[i] = Path{Seed: uint64(i + 1)}
	}
	o := Options{Parallel: 2, FaultPhase: 50 * time.Millisecond, RecoveryPhase: 50 * time.Millisecond}
	r := newRunner(t, o, freshWarmSetup)
	results, divs := r.runAll(paths, nSeeds, false) // every seed is checked
	r.Close()
	fresh, warm := 0, 0
	for i, res := range results {
		if res.Err != nil {
			t.Fatalf("seed %d: %v", res.Seed, res.Err)
		}
		wasFresh := false
		for _, n := range res.Notes {
			if n.Key == "cold" {
				wasFresh, _ = n.Value.(bool)
			}
		}
		if wasFresh {
			fresh++
			if divs[i] != nil {
				t.Errorf("seed %d: a fresh process's run was reported nondeterministic: %v", res.Seed, divs[i])
			}
		} else {
			warm++
			if divs[i] == nil {
				t.Errorf("seed %d: a run that followed earlier runs in its worker wasn't reported nondeterministic", res.Seed)
			}
		}
	}
	if fresh == 0 || warm == 0 {
		t.Fatalf("vacuous: %d fresh, %d warm originals", fresh, warm)
	}
}
