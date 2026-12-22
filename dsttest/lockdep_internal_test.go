package dsttest

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/lockdep"
	"github.com/prince776/go-dst-kit/sim"
)

// The planted tests and safe twins of lock-order detection (Options.Lockdep,
// -dst.lockdep), end to end: the laws are declared in this package's doc;
// the detector's bookkeeping itself is unit-tested in internal/lockdep.
// Each planted inversion is sequenced with channels so the run itself
// never really deadlocks: the finding is of an order a schedule between
// the run's steps could take, not one this schedule took.

func lockdepOpts(on bool) Options {
	return Options{Lockdep: on, Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}
}

// excusedState and excusedRecv are the two locks of the excused 2-cycle
// tests: package-level, so the two order-taking functions below have
// stable, excusable names (a closure's name is the test's func literal,
// which an entry can't spell readably).
var excusedState, excusedRecv dst.Mutex

func excusedReader() { // takes state -> recv
	excusedState.Lock()
	excusedRecv.Lock()
	excusedRecv.Unlock()
	excusedState.Unlock()
}

func excusedSender() { // takes recv -> state (the opposite order)
	excusedRecv.Lock()
	excusedState.Lock()
	excusedState.Unlock()
	excusedRecv.Unlock()
}

// excusedThird takes the same two locks in the sender's order from a
// third function the entry doesn't name. The nop gives its body a
// different shape from excusedSender's: the compiler merges two
// functions with identical bodies into one program counter, and the
// site must resolve to this function's own name.
func excusedThird() {
	excusedRecv.Lock()
	excusedState.Lock()
	excusedState.Unlock()
	excusedRecv.Unlock()
	thirdNop()
}

//go:noinline
func thirdNop() {}

// lockdepTwoCycleSetup runs the reader then the sender (sequenced, so the
// run itself never waits), then the third function when third is true.
func lockdepTwoCycleSetup(third bool) func(h *Harness) {
	return func(h *Harness) {
		done := dst.MakeChan[bool](h.World(), 0)
		h.Go(func(w *dst.World) {
			excusedReader()
			done.Send(true)
		})
		h.Go(func(w *dst.World) {
			done.Recv()
			excusedSender()
			if third {
				excusedThird()
			}
		})
	}
}

// twoCycleExcuse excuses the reader/sender cycle above by a suffix name
// (the package path is left off, so the matching at a package boundary is
// exercised), or "" for none.
const twoCycleExcuse = "dsttest.excusedReader <-> dsttest.excusedSender"

// Verifies: [lockdep-excuse-passes]
// Fails if: a cycle every one of whose orders' sites the entry names
// still fails its seed, the summary doesn't count it excused, or the
// same cycle without the entry passes.
func TestLockdepExcusePasses(t *testing.T) {
	// With the excuse the seed passes; without it the same cycle fails.
	opts := lockdepOpts(true)
	opts.LockdepExcuse = []string{twoCycleExcuse}
	if res := RunSeed(1, opts, lockdepTwoCycleSetup(false), nil); res.Err != nil {
		t.Fatalf("the excused cycle failed the seed: %v", res.Err)
	}
	if res := RunSeed(1, lockdepOpts(true), lockdepTwoCycleSetup(false), nil); res.Err == nil {
		t.Fatalf("the same cycle without the excuse passed")
	}
	// The summary counts it: 0 findings, 1 excused. RunSeed parses the
	// excuse itself, but a Sweep checks the summary line over workers.
	opts.Seeds = 1
	rep := Sweep(t, opts, lockdepTwoCycleSetup(false))
	if len(rep.Failed) != 0 {
		t.Fatalf("the sweep's seed failed: %v", rep.Failed[0].Err)
	}
	lines := lockdepLines(rep)
	if len(lines) != 1 || !strings.Contains(lines[0], "0 findings, 1 excused") {
		t.Errorf("the summary line doesn't count the excused cycle:\n%s", strings.Join(lines, "\n"))
	}
}

// hideA, hideB and hideC are the three locks of the hidden-cycle test:
// one goroutine takes A->B, A->C, C->B and then B->A, the last order
// closing both the 2-cycle A->B->A and the 3-cycle A->C->B->A. The
// entry below names the 2-cycle's two sites; the 3-cycle's must still
// be reported -- an excuse never hides another cycle the same orders
// close.
var hideA, hideB, hideC dst.Mutex

func hideAB() { hideA.Lock(); hideB.Lock(); hideB.Unlock(); hideA.Unlock() } // A->B (the entry's site)
func hideAC() { hideA.Lock(); hideC.Lock(); hideC.Unlock(); hideA.Unlock() } // A->C
func hideCB() { hideC.Lock(); hideB.Lock(); hideB.Unlock(); hideC.Unlock() } // C->B
func hideBA() { hideB.Lock(); hideA.Lock(); hideA.Unlock(); hideB.Unlock() } // B->A (the entry's site), closes both

// shared-first-hop shape: A->X, X->B, X->Y, Y->B, then B->A closes the
// 3-cycle A->X->B->A (the entry's) and the 4-cycle A->X->Y->B->A through
// X->Y and Y->B, which the entry doesn't name; both leave A through X.
var hopA, hopB, hopX, hopY dst.Mutex

func hopAX() { hopA.Lock(); hopX.Lock(); hopX.Unlock(); hopA.Unlock() }
func hopXB() { hopX.Lock(); hopB.Lock(); hopB.Unlock(); hopX.Unlock() }
func hopXY() { hopX.Lock(); hopY.Lock(); hopY.Unlock(); hopX.Unlock() }
func hopYB() { hopY.Lock(); hopB.Lock(); hopB.Unlock(); hopY.Unlock() }
func hopBA() { hopB.Lock(); hopA.Lock(); hopA.Unlock(); hopB.Unlock() }

// Verifies: [lockdep-excuse-every-site]
// Fails if: an entry covering one cycle excuses the new order although
// another cycle through it, leaving the same lock through the same first
// hop, takes orders the entry doesn't name (the seed must fail, naming
// the 4-cycle), or the same entry doesn't excuse the 3-cycle alone.
func TestLockdepExcuseSharedFirstHop(t *testing.T) {
	opts := lockdepOpts(true)
	opts.LockdepExcuse = []string{"dsttest.hopAX <-> dsttest.hopXB <-> dsttest.hopBA"}
	var lo *LockOrderError
	res := RunSeed(1, opts, func(h *Harness) {
		h.Go(func(w *dst.World) { hopAX(); hopXB(); hopXY(); hopYB(); hopBA() })
	}, nil)
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the covered 3-cycle hid the 4-cycle that shares its first hop: %v (kind %q), %d excused", res.Err, res.Kind, res.lockdep.Excused)
	}
	if n := strings.Count(res.Err.Error(), "->"); n != 4 {
		t.Errorf("the report names %d orders, want the 4-cycle's 4: %v", n, res.Err)
	}
	// Without the uncovered orders the same entry excuses the 3-cycle.
	res = RunSeed(1, opts, func(h *Harness) {
		h.Go(func(w *dst.World) { hopAX(); hopXB(); hopBA() })
	}, nil)
	if res.Err != nil || res.lockdep.Excused != 1 {
		t.Fatalf("the entry covering the whole region did not excuse it: %v, %d excused", res.Err, res.lockdep.Excused)
	}
}

// Verifies: [lockdep-excuse-every-site]
// Fails if: a cycle whose order is also taken from a function the entry
// doesn't name is excused (the entry must cover every site of every
// order, so the same two locks taken in the same order from elsewhere
// still fail the seed); an entry covering the first cycle an order
// closes hides another cycle the same order closes (the entry must cover
// the whole region); or an excused cycle in one process marks
// the same locks' cycle through functions the entry doesn't name, in
// another process or after a restart, as seen.
func TestLockdepExcuseEverySite(t *testing.T) {
	opts := lockdepOpts(true)
	opts.LockdepExcuse = []string{twoCycleExcuse}
	res := RunSeed(1, opts, lockdepTwoCycleSetup(true), nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the cycle with a site outside the entry was excused: %v (kind %q)", res.Err, res.Kind)
	}
	// One order closes an excused 2-cycle and an uncovered 3-cycle: the
	// region isn't covered and the 3-cycle is reported.
	two := lockdepOpts(true)
	two.LockdepExcuse = []string{"dsttest.hideAB <-> dsttest.hideBA"}
	res = RunSeed(1, two, func(h *Harness) {
		h.Go(func(w *dst.World) { hideAB(); hideAC(); hideCB(); hideBA() })
	}, nil)
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the covered 2-cycle hid the 3-cycle through the same order: %v (kind %q)", res.Err, res.Kind)
	}
	if n := strings.Count(res.Err.Error(), "->"); n != 3 {
		t.Errorf("the report names %d orders, want the 3-cycle's 3: %v", n, res.Err)
	}
	// The same locks' cycle in other processes: through a function the
	// entry doesn't name it is reported (p2) -- the repeat is deduplicated
	// per graph and per recorded pairs, so an excused cycle never marks an
	// uncovered one as seen -- while the entry's own cycle, taken again in
	// a third process (p3), is excused per process: each incarnation
	// judges its own graph, so both are counted.
	res = RunSeed(1, opts, func(h *Harness) {
		h.Host("p1", func(w *dst.World) { excusedReader(); excusedSender(); w.Sleep(time.Hour) })
		h.Host("p2", func(w *dst.World) {
			w.Sleep(500 * time.Millisecond)
			excusedReader()
			excusedThird()
			w.Sleep(time.Hour)
		})
		h.Host("p3", func(w *dst.World) { w.Sleep(time.Second); excusedReader(); excusedSender(); w.Sleep(time.Hour) })
	}, nil)
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the excused cycle in p1 silenced the same locks' cycle through a third function in p2: %v (kind %q)", res.Err, res.Kind)
	}
	if st := res.lockdep; st.Findings != 1 || st.Excused != 2 {
		t.Errorf("p2's cycle through the unnamed function and p3's repeat of it: %d findings, %d excused (want 1, 2)", st.Findings, st.Excused)
	}
}

// pairState and pairRecv are the two locks of the both-ends test: the
// second order goes through a helper, and two different functions hold
// the first lock and call it (the guide's sendFlags shape: a helper
// with many callers).
var pairState, pairRecv dst.Mutex

//go:noinline
func pairTakeState() { // the helper: takes the state lock
	pairState.Lock()
	pairState.Unlock()
}

func pairReader() { // takes state -> recv
	pairState.Lock()
	pairRecv.Lock()
	pairRecv.Unlock()
	pairState.Unlock()
}

func pairSender() { // takes recv -> state, through the helper
	pairRecv.Lock()
	pairTakeState()
	pairRecv.Unlock()
}

// pairOther takes the same order from a different holder of recv. The
// nop gives its body a different shape from pairSender's: the compiler
// merges two functions with identical bodies into one program counter,
// and the holder must resolve to this function's own name.
func pairOther() {
	pairRecv.Lock()
	pairTakeState()
	pairRecv.Unlock()
	pairNop()
}

//go:noinline
func pairNop() {}

// Verifies: [lockdep-excuse-every-site]
// Fails if: an entry naming one caller of the helper and the helper
// itself excuses the other caller's path through the same order (an
// order records where the held lock was taken as well as where the new
// one was, so an entry naming only the taker would excuse any function
// that holds the first lock and reaches the helper), or the entry
// naming every function of the cycle's pairs still fails the seed.
func TestLockdepExcuseNamesBothEnds(t *testing.T) {
	setup := func(h *Harness) {
		h.Go(func(w *dst.World) { pairReader(); pairSender(); pairOther() })
	}
	// The entry naming one caller and the helper: the other caller's path
	// through the same order is outside it, and the cycle is reported.
	one := lockdepOpts(true)
	one.LockdepExcuse = []string{"dsttest.pairReader <-> dsttest.pairTakeState"}
	res := RunSeed(1, one, setup, nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the entry naming one caller excused the other's path: %v (kind %q)", res.Err, res.Kind)
	}
	// The entry naming every function of the cycle's pairs: excused, the
	// seed passes. (Without this the test above could pass on a shape no
	// entry could ever excuse.)
	all := lockdepOpts(true)
	all.LockdepExcuse = []string{"dsttest.pairReader <-> dsttest.pairSender <-> dsttest.pairOther <-> dsttest.pairTakeState"}
	if res := RunSeed(1, all, setup, nil); res.Err != nil {
		t.Fatalf("the entry naming every function was not excused: %v", res.Err)
	}
}

// threeA, threeB and threeC take the locks of a 3-cycle, each one order.
var three1, three2, three3 dst.Mutex

func threeA() { // 1 -> 2
	three1.Lock()
	three2.Lock()
	three2.Unlock()
	three1.Unlock()
}

func threeB() { // 2 -> 3
	three2.Lock()
	three3.Lock()
	three3.Unlock()
	three2.Unlock()
}

func threeC() { // 3 -> 1, closing the cycle
	three3.Lock()
	three1.Lock()
	three1.Unlock()
	three3.Unlock()
}

func lockdepThreeCycleExcuseSetup(h *Harness) {
	s1 := dst.MakeChan[bool](h.World(), 0)
	s2 := dst.MakeChan[bool](h.World(), 0)
	h.Go(func(w *dst.World) { threeA(); s1.Send(true) })
	h.Go(func(w *dst.World) { s1.Recv(); threeB(); s2.Send(true) })
	h.Go(func(w *dst.World) { s2.Recv(); threeC() })
}

// Verifies: [lockdep-excuse-every-site]
// Fails if: a 3-cycle is excused by an entry naming only two of its
// three sites (the unnamed order is outside the entry), is excused by an
// entry with a fourth name that matches nothing (every name must excuse
// something), or is not excused by the entry naming all three.
func TestLockdepExcuseThreeCycle(t *testing.T) {
	// Two of the three sites named: the cycle is not covered, reported.
	two := lockdepOpts(true)
	two.LockdepExcuse = []string{"dsttest.threeA <-> dsttest.threeB"}
	if res := RunSeed(1, two, lockdepThreeCycleExcuseSetup, nil); res.Err == nil {
		t.Fatalf("the 3-cycle was excused by an entry missing one site")
	}
	// All three named plus one that matches nothing: the extra name
	// excuses nothing, so the entry doesn't cover the cycle.
	extra := lockdepOpts(true)
	extra.LockdepExcuse = []string{"dsttest.threeA <-> dsttest.threeB <-> dsttest.threeC <-> dsttest.noSuch"}
	if res := RunSeed(1, extra, lockdepThreeCycleExcuseSetup, nil); res.Err == nil {
		t.Fatalf("the 3-cycle was excused by an entry with an unmatched name")
	}
	// All three: excused, the seed passes.
	all := lockdepOpts(true)
	all.LockdepExcuse = []string{"dsttest.threeA <-> dsttest.threeB <-> dsttest.threeC"}
	if res := RunSeed(1, all, lockdepThreeCycleExcuseSetup, nil); res.Err != nil {
		t.Fatalf("the fully named 3-cycle was not excused: %v", res.Err)
	}
}

// Verifies: [lockdep-excuse-stale]
// Fails if: an entry that excused nothing in the sweep is not reported,
// is reported as a failure or more than once, or the sweep fails for it;
// or an entry some seeds used but others never reached is reported stale
// (the note is over the whole sweep, including the seeds that ran in
// workers).
func TestLockdepExcuseStale(t *testing.T) {
	opts := lockdepOpts(true)
	opts.LockdepExcuse = []string{"dsttest.noSuchReader <-> dsttest.noSuchSender"}
	opts.Seeds = 1
	rep := Sweep(t, opts, lockdepTwoCycleSetup(false)) // the cycle is real, so the run fails on it; the stale note rides alongside
	if len(rep.Failed) != 1 {
		t.Fatalf("the run didn't fail on the (unexcused) cycle: %d failed", len(rep.Failed))
	}
	var stale []string
	for _, l := range lockdepLines(rep) {
		if strings.Contains(l, "stale") {
			stale = append(stale, l)
		}
	}
	if len(stale) != 1 {
		t.Fatalf("the stale entry reported %d times, want once:\n%s", len(stale), strings.Join(lockdepLines(rep), "\n"))
	}
	if !strings.Contains(stale[0], "dsttest.noSuchReader <-> dsttest.noSuchSender") {
		t.Errorf("the stale note doesn't name the entry:\n%s", stale[0])
	}
	// An entry only some seeds reach is not stale: the seeds that never
	// take the cycle don't make it stale, and the seeds that did count
	// their use -- across the worker pipe, where the sweep runs seeds in
	// worker processes.
	multi := lockdepOpts(true)
	multi.LockdepExcuse = []string{twoCycleExcuse}
	multi.Seeds = 4
	rep = Sweep(t, multi, func(h *Harness) {
		if h.Seed()%2 == 1 {
			lockdepTwoCycleSetup(false)(h)
		}
	})
	if len(rep.Failed) != 0 {
		t.Fatalf("the excused cycle failed a seed: %d failed", len(rep.Failed))
	}
	lines := lockdepLines(rep)
	for _, l := range lines {
		if strings.Contains(l, "stale") {
			t.Errorf("an entry the odd seeds excused was reported stale:\n%s", l)
		}
	}
	if joined := strings.Join(lines, "\n"); !strings.Contains(joined, "0 findings, 2 excused") {
		t.Errorf("the sweep's counts are wrong, want \"0 findings, 2 excused\":\n%s", joined)
	}
}

// Verifies: [lockdep-cycle-canonical]
// Fails if: two runs of the same cycle that take its locks in a
// different order (the reader's order first in one, the sender's in the
// other, so the lock numbers differ) give different Signatures; or the
// cycle isn't reported in both.
func TestLockdepSignatureCanonical(t *testing.T) {
	var sigs []string
	for _, readerFirst := range []bool{true, false} {
		res := RunSeed(1, lockdepOpts(true), func(h *Harness) {
			done := dst.MakeChan[bool](h.World(), 0)
			h.Go(func(w *dst.World) {
				if readerFirst {
					excusedReader()
				} else {
					excusedSender()
				}
				done.Send(true)
			})
			h.Go(func(w *dst.World) {
				done.Recv()
				if readerFirst {
					excusedSender()
				} else {
					excusedReader()
				}
			})
		}, nil)
		if res.Err == nil {
			t.Fatalf("readerFirst=%v: the cycle was not reported", readerFirst)
		}
		sigs = append(sigs, Signature(res.Err))
	}
	if sigs[0] != sigs[1] {
		t.Errorf("one cycle, two signatures:\n%s\n%s", sigs[0], sigs[1])
	}
}

// Verifies: [replay-command]
// Fails if: a seed run by a worker process comes back without the
// detection flags it had by flag (the replay lines of a worker's
// failures would then omit -dst.lockdep and replay a different run), or
// a record round trip drops them.
func TestDetectionFlagsCrossTheWorkerPipe(t *testing.T) {
	needWorkers(t)
	if err := flag.Set("dst.lockdep", "true"); err != nil {
		t.Fatal(err)
	}
	defer flag.Set("dst.lockdep", "false")
	opts := lockdepOpts(false) // on by the flag alone
	opts.Seeds = 3
	rep := Sweep(t, opts, lockdepTwoCycleSetup(false))
	if len(rep.Results) != 3 {
		t.Fatalf("%d results, want 3", len(rep.Results))
	}
	for _, r := range rep.Results {
		if !slices.Equal(r.detection, []string{"-dst.lockdep"}) {
			t.Errorf("seed %d: detection flags %v after the pipe, want [-dst.lockdep]", r.Seed, r.detection)
		}
	}
	if len(rep.Failed) != 3 {
		t.Errorf("the flag did not turn detection on in the workers: %d of 3 seeds failed", len(rep.Failed))
	}
}

// Verifies: [lockdep-excuse-malformed]
// Fails if: an entry with fewer than two names, or an empty one, runs a
// seed instead of failing the sweep with the entry named.
func TestLockdepExcuseMalformed(t *testing.T) {
	for _, entry := range []string{"justonename", "a <-> ", " <-> b"} {
		func() {
			defer func() {
				r := recover()
				if r == nil {
					t.Errorf("the malformed entry %q ran a seed", entry)
					return
				}
				if !strings.Contains(fmt.Sprint(r), "LockdepExcuse") {
					t.Errorf("the malformed entry %q's error doesn't name LockdepExcuse: %v", entry, r)
				}
			}()
			opts := lockdepOpts(true)
			opts.LockdepExcuse = []string{entry}
			RunSeed(1, opts, lockdepTwoCycleSetup(false), nil)
		}()
	}
}

// Verifies: [lockdep-excuse-malformed]
// Fails if: a Sweep that runs its seeds in worker processes starts them
// with a malformed LockdepExcuse entry or a negative LockdepMaxOrders:
// the sweep must fail once, before any seed, with the entry or the knob
// named -- not return a report whose every seed ended with the worker's
// panic.
func TestLockdepConfigRejectedBeforeWorkers(t *testing.T) {
	needWorkers(t)
	for _, c := range []struct {
		name string
		set  func(o *Options)
		want string
	}{
		{"entry", func(o *Options) { o.LockdepExcuse = []string{"justonename"} }, `"justonename"`},
		{"cap", func(o *Options) { o.LockdepMaxOrders = -3 }, "LockdepMaxOrders"},
	} {
		opts := lockdepOpts(true)
		opts.Seeds = 3
		c.set(&opts)
		ft := &fatalTB{TB: t}
		var rep Report
		func() {
			defer func() {
				if r := recover(); r != nil && r != ft {
					panic(r)
				}
			}()
			rep = Sweep(ft, opts, lockdepTwoCycleSetup(false))
		}()
		if !strings.Contains(ft.fatal, c.want) {
			t.Errorf("%s: the sweep did not fail up front naming %s: fatal=%q, %d seeds failed", c.name, c.want, ft.fatal, len(rep.Failed))
		}
		for _, f := range rep.Failed {
			t.Errorf("%s: a seed ran and failed (%s): %.200v", c.name, f.Kind, f.Err)
		}
	}
}

// Verifies: [lockdep-no-schedule-change]
// Fails if: the same seed's fingerprint, steps or simulated time differ
// with an excuse and without (the excuse must not draw, yield, log or
// touch the schedule; it only reads what detection already recorded).
func TestLockdepExcuseNoScheduleChange(t *testing.T) {
	setup := lockdepTwoCycleSetup(false)
	plain := RunSeed(1, lockdepOpts(true), setup, nil)
	opts := lockdepOpts(true)
	opts.LockdepExcuse = []string{twoCycleExcuse}
	excused := RunSeed(1, opts, setup, nil)
	if plain.Fingerprint != excused.Fingerprint || plain.Steps != excused.Steps || plain.SimTime != excused.SimTime {
		t.Errorf("the excuse changed the schedule: plain (%016x, %d steps, %v), excused (%016x, %d steps, %v)",
			plain.Fingerprint, plain.Steps, plain.SimTime, excused.Fingerprint, excused.Steps, excused.SimTime)
	}
	if plain.Err == nil || excused.Err != nil {
		t.Errorf("the excuse's effect is wrong: plain err %v, excused err %v", plain.Err, excused.Err)
	}
}

// Verifies: [lockdep-reports-inversions]
// Fails if: two goroutines taking two locks in opposite orders pass
// without a finding, the finding doesn't name the cycle and where each
// order was first taken, the Kind isn't "lockorder" (over the result's
// encoding, as a worker's is), or the consistent-order twin reports.
func TestLockdepPlantedInversion(t *testing.T) {
	setup := func(planted bool) func(h *Harness) {
		return func(h *Harness) {
			var mu1, mu2 dst.Mutex
			g1done := dst.MakeChan[bool](h.World(), 0)
			h.Go(func(w *dst.World) {
				mu1.Lock()
				mu2.Lock()
				mu2.Unlock()
				mu1.Unlock()
				g1done.Send(true)
			})
			h.Go(func(w *dst.World) {
				g1done.Recv()
				if planted {
					mu2.Lock() // the opposite order: a schedule between the
					mu1.Lock() // two goroutines' steps deadlocks
				} else {
					mu1.Lock()
					mu2.Lock()
				}
				mu1.Unlock()
				mu2.Unlock()
			})
		}
	}
	res := RunSeed(1, lockdepOpts(true), setup(true), nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the inversion not reported: %v (kind %q)", res.Err, res.Kind)
	}
	if res.Kind != "lockorder" {
		t.Errorf("kind %q, want lockorder", res.Kind)
	}
	// "where each order was first taken" is this test file's own lines
	// (the locks are taken here), so the finding must name them: a
	// capture-machinery frame instead (runtime/debug.Stack) would fail
	// this.
	for _, want := range []string{"lock order inversion", "L0 -> L1", "first taken by", "lockdep_internal_test.go:"} {
		if !strings.Contains(lo.Error(), want) {
			t.Errorf("the finding doesn't say %q:\n%s", want, lo)
		}
	}
	// The safe twin: the same goroutines in a consistent order pass.
	if res := RunSeed(1, lockdepOpts(true), setup(false), nil); res.Err != nil {
		t.Fatalf("the consistent-order twin reported: %v", res.Err)
	}
}

// Verifies: [lockdep-shared-reads]
// Fails if: one of two goroutines read-locking one RWMutex at once
// releasing disturbs the other's bookkeeping: the releaser's later B
// recorded as taken under rw (a false cycle, via the planted B->rw
// order), or the other's C taken under the shared read lock not recorded
// (its planted C->rw cycle then unreported). The rendezvouses pin the
// dangerous order whatever the scheduler interleaves: R1 read-locks
// first, R2 holds rw while R1 releases, and R2 takes C only after R1's
// RUnlock -- so a release that disturbs the other's set shows in both
// directions.
func TestLockdepSharedReads(t *testing.T) {
	setup := func(plantC bool) func(h *Harness) {
		return func(h *Harness) {
			var rw dst.RWMutex
			var muB, muC dst.Mutex
			r1holds := dst.MakeChan[bool](h.World(), 0)
			bothHold := dst.MakeChan[bool](h.World(), 0)
			relReleased := dst.MakeChan[bool](h.World(), 0)
			g2done := dst.MakeChan[bool](h.World(), 0)
			h.Go(func(w *dst.World) { // R1: read-locks rw at the same time as R2
				rw.RLock()
				r1holds.Send(true) // R1's hold is the first: R2's comes after
				bothHold.Recv()    // R2 holds it too before R1 lets go
				rw.RUnlock()
				relReleased.Send(true)
				muB.Lock() // R1 no longer holds rw: this is not under rw
				muB.Unlock()
			})
			h.Go(func(w *dst.World) { // R2: read-locks rw, takes C under it
				r1holds.Recv() // R1 holds rw before R2 takes it
				rw.RLock()
				bothHold.Send(true)
				relReleased.Recv() // C only after R1's RUnlock
				muC.Lock()         // the real edge rw->C
				muC.Unlock()
				g2done.Send(true)
				rw.RUnlock()
			})
			h.Go(func(w *dst.World) {
				g2done.Recv()
				if plantC {
					muC.Lock() // C->rw: closes rw->C->rw, a cycle a
					rw.RLock() // schedule between the steps could reach
					rw.RUnlock()
					muC.Unlock()
				} else {
					muB.Lock() // B->rw: a false alarm only if the false
					rw.RLock() // edge rw->B exists (it must not)
					rw.RUnlock()
					muB.Unlock()
				}
			})
		}
	}
	// The planted twin: the real cycle rw->C->rw is reported.
	res := RunSeed(1, lockdepOpts(true), setup(true), nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the cycle rw->C->rw not reported: %v (kind %q)", res.Err, res.Kind)
	}
	// The false-alarm probe: B->rw with no real rw->B is clean.
	if res := RunSeed(1, lockdepOpts(true), setup(false), nil); res.Err != nil {
		t.Fatalf("a false cycle from the released read lock: %v", res.Err)
	}
}

// Verifies: [lockdep-reads-are-locks]
// Fails if: a cycle taken through an RWMutex's RLocker (its Lock and
// Unlock are RLock and RUnlock behind a sync.Locker) is not reported.
func TestLockdepRLocker(t *testing.T) {
	res := RunSeed(1, lockdepOpts(true), func(h *Harness) {
		var rw dst.RWMutex
		var mu1 dst.Mutex
		done := dst.MakeChan[bool](h.World(), 0)
		h.Go(func(w *dst.World) {
			l := rw.RLocker()
			l.Lock()   // a read lock through the Locker
			mu1.Lock() // the order rw -> mu1
			mu1.Unlock()
			l.Unlock()
			done.Send(true)
		})
		h.Go(func(w *dst.World) {
			done.Recv()
			mu1.Lock()
			rw.RLock() // the opposite order: mu1 -> rw closes the cycle
			rw.RUnlock()
			mu1.Unlock()
		})
	}, nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the cycle through the RLocker not reported: %v (kind %q)", res.Err, res.Kind)
	}
}

// Verifies: [lockdep-reports-inversions]
// Fails if: a cycle of three locks (each taken under the next) is not
// reported with all three orders, or is reported when the third goroutine
// follows the first two's order.
func TestLockdepThreeCycle(t *testing.T) {
	setup := func(closed bool) func(h *Harness) {
		return func(h *Harness) {
			var mu1, mu2, mu3 dst.Mutex
			s1 := dst.MakeChan[bool](h.World(), 0)
			s2 := dst.MakeChan[bool](h.World(), 0)
			h.Go(func(w *dst.World) {
				mu1.Lock()
				mu2.Lock()
				mu2.Unlock()
				mu1.Unlock()
				s1.Send(true)
			})
			h.Go(func(w *dst.World) {
				s1.Recv()
				mu2.Lock()
				mu3.Lock()
				mu3.Unlock()
				mu2.Unlock()
				s2.Send(true)
			})
			h.Go(func(w *dst.World) {
				s2.Recv()
				if closed {
					mu3.Lock()
					mu1.Lock() // closes the cycle mu1->mu2->mu3->mu1
					mu1.Unlock()
					mu3.Unlock()
				} else {
					mu2.Lock()
					mu3.Lock()
					mu3.Unlock()
					mu2.Unlock()
				}
			})
		}
	}
	res := RunSeed(1, lockdepOpts(true), setup(true), nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the 3-cycle not reported: %v", res.Err)
	}
	if n := strings.Count(lo.Error(), "->"); n != 3 {
		t.Errorf("the finding names %d orders, want 3:\n%s", n, lo)
	}
	if res := RunSeed(1, lockdepOpts(true), setup(false), nil); res.Err != nil {
		t.Fatalf("the consistent-order twin reported: %v", res.Err)
	}
}

// Verifies: [lockdep-reports-inversions]
// Fails if: the gate-lock pattern (A->B and B->A both always taken under
// a third lock G) is not reported -- DESIGN's L4, a known false alarm
// until an excuse mechanism lands -- or the gated workload deadlocks on
// its own (with detection off it must pass: the run is safe).
func TestLockdepGateLockFalseAlarm(t *testing.T) {
	setup := func(h *Harness) {
		var muA, muB, gate dst.Mutex
		done := dst.MakeChan[bool](h.World(), 0)
		h.Go(func(w *dst.World) {
			gate.Lock()
			muA.Lock()
			muB.Lock()
			muB.Unlock()
			muA.Unlock()
			gate.Unlock()
			done.Send(true)
		})
		h.Go(func(w *dst.World) {
			done.Recv()
			gate.Lock()
			muB.Lock()
			muA.Lock()
			muA.Unlock()
			muB.Unlock()
			gate.Unlock()
		})
	}
	// The gate serialises the two orders, so no schedule deadlocks: with
	// detection off the run passes ...
	if res := RunSeed(1, lockdepOpts(false), setup, nil); res.Err != nil {
		t.Fatalf("the gated workload deadlocked on its own: %v", res.Err)
	}
	// ... and with it on the cycle is still reported: the known false
	// alarm (L4) until O1's excuse mechanism.
	res := RunSeed(1, lockdepOpts(true), setup, nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the gate-lock pattern not reported (a known false alarm, L4): %v", res.Err)
	}
}

// Verifies: [lockdep-reads-are-locks]
// Fails if: two goroutines read-locking two RWMutexes in opposite orders
// (a writer for one of them in the run) are not reported. The report is
// conservative (DESIGN's L10): it would report this even with no writer,
// a writer queueing between the two read locks deadlocking.
func TestLockdepReadReadWithWriter(t *testing.T) {
	res := RunSeed(1, lockdepOpts(true), func(h *Harness) {
		var rw1, rw2 dst.RWMutex
		done := dst.MakeChan[bool](h.World(), 2) // two waiters: the writer and the cycler
		h.Go(func(w *dst.World) {
			rw1.RLock()
			rw2.RLock()
			rw2.RUnlock()
			rw1.RUnlock()
			done.Send(true)
			done.Send(true)
		})
		h.Go(func(w *dst.World) { // the writer: rw1 does see write locks
			done.Recv()
			rw1.Lock()
			rw1.Unlock()
		})
		h.Go(func(w *dst.World) {
			done.Recv()
			rw2.RLock()
			rw1.RLock() // the opposite order under read locks
			rw1.RUnlock()
			rw2.RUnlock()
		})
	}, nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the read-read cycle not reported: %v", res.Err)
	}
	if res.Kind != "lockorder" {
		t.Errorf("kind %q, want lockorder", res.Kind)
	}
}

// Verifies: [lockdep-recursive-read]
// Fails if: a goroutine read-locking an RWMutex it already read-locks is
// not reported as its own finding, is reported once per goroutine rather
// than once per lock, or read-locking a second instance -- or re-locking
// after an unlock -- or a successful TryRLock (which could not have
// blocked) is.
func TestLockdepRecursiveRead(t *testing.T) {
	res := RunSeed(1, lockdepOpts(true), func(h *Harness) {
		var rw1, rw2, rw3 dst.RWMutex
		h.Go(func(w *dst.World) {
			rw1.RLock()
			rw1.RLock()   // recursive: a writer arriving between the two
			rw1.RUnlock() // deadlocks the goroutine
			rw1.RUnlock()
		})
		h.Go(func(w *dst.World) { // safe twin: a second instance, and not nested
			rw2.RLock()
			rw2.RUnlock()
			rw2.RLock()
			rw2.RUnlock()
		})
		h.Go(func(w *dst.World) { // the same recursion again: one finding per lock
			rw1.RLock()
			rw1.RLock()
			rw1.RUnlock()
			rw1.RUnlock()
		})
		h.Go(func(w *dst.World) { // safe twin: a successful TryRLock under an
			rw3.RLock()         // RLock could not have blocked, so no writer arriving
			if rw3.TryRLock() { // between the two deadlocks it: not recursion
				rw3.RUnlock()
			}
			rw3.RUnlock()
		})
	}, nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the recursive read lock not reported: %v", res.Err)
	}
	if !strings.Contains(lo.Error(), "recursive read lock") {
		t.Errorf("not the recursive-read finding:\n%s", lo)
	}
	if n := strings.Count(lo.Error(), "recursive read lock"); n != 1 {
		t.Errorf("the finding not deduped to one per lock (%d mentions):\n%s", n, lo)
	}
}

// Verifies: [lockdep-tryleaves-no-edge]
// Fails if: an order closed only through a successful TryLock (which
// could not have blocked) is reported, or an order taken under a
// try-locked lock's outgoing edge is not.
func TestLockdepTryLockSafe(t *testing.T) {
	setup := func(blocking bool) func(h *Harness) {
		return func(h *Harness) {
			var mu1, mu2 dst.Mutex
			var ok1 bool
			done := dst.MakeChan[bool](h.World(), 0)
			h.Go(func(w *dst.World) {
				ok1 = mu1.TryLock()
				if !ok1 {
					h.Failf("TryLock failed where the lock was free")
				}
				mu2.Lock() // the edge out of the try-held mu1
				mu2.Unlock()
				if ok1 {
					mu1.Unlock()
				}
				done.Send(true)
			})
			h.Go(func(w *dst.World) {
				done.Recv()
				mu2.Lock()
				if blocking {
					mu1.Lock() // closes a->b->a: a deadlock a schedule reaches
				} else if !mu1.TryLock() { // free: succeeds, no edge into it
					h.Failf("TryLock failed where the lock was free")
				} else {
					mu1.Unlock()
				}
				mu2.Unlock()
			})
		}
	}
	// The twin: both sides try or block only where the lock is free --
	// no order closes through a try, and the run passes.
	if res := RunSeed(1, lockdepOpts(true), setup(false), nil); res.Err != nil {
		t.Fatalf("the TryLock-only order reported: %v", res.Err)
	}
	// The blocking twin: the same, but the last take blocks -- reported.
	res := RunSeed(1, lockdepOpts(true), setup(true), nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the cycle through the try-held lock not reported: %v", res.Err)
	}
	if res.Kind != "lockorder" {
		t.Errorf("kind %q, want lockorder", res.Kind)
	}
}

// Verifies: [lockdep-tryleaves-no-edge]
// Fails if: a successful TryRLock's hold is not tracked -- the outgoing
// order taken under it goes unrecorded and the cycle through it is missed
// -- or an order closed only into a successful TryRLock is reported.
func TestLockdepTryRLockOutgoing(t *testing.T) {
	setup := func(blocking bool) func(h *Harness) {
		return func(h *Harness) {
			var rw dst.RWMutex
			var mu1 dst.Mutex
			done := dst.MakeChan[bool](h.World(), 0)
			h.Go(func(w *dst.World) {
				if !rw.TryRLock() {
					h.Failf("TryRLock failed where the lock was free")
				}
				mu1.Lock() // the order out of the try-held rw
				mu1.Unlock()
				rw.RUnlock()
				done.Send(true)
			})
			h.Go(func(w *dst.World) {
				done.Recv()
				mu1.Lock()
				if blocking {
					rw.Lock() // closes rw->mu1->rw: a deadlock a schedule reaches
				} else if !rw.TryRLock() { // free: succeeds, no edge into it
					h.Failf("TryRLock failed where the lock was free")
				} else {
					rw.RUnlock()
				}
				mu1.Unlock()
			})
		}
	}
	// The twin: the closing take is itself a try -- no order closes
	// through it, and the run passes.
	if res := RunSeed(1, lockdepOpts(true), setup(false), nil); res.Err != nil {
		t.Fatalf("the TryRLock-only order reported: %v", res.Err)
	}
	// The blocking twin: the last take blocks -- reported, the cycle
	// running through the try-held lock's outgoing order.
	res := RunSeed(1, lockdepOpts(true), setup(true), nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the cycle through the try-read-held lock not reported: %v", res.Err)
	}
}

// Verifies: [lockdep-joins-seed-failure]
// Fails if: a seed that failed on its own takes the lock-order Kind, the
// findings don't travel with it (Unwrap reaches the *LockOrderError, the
// message shows both, the seed's own failure first), the joined failure's
// Signature stops being the seed's own failure's, or the record's
// encoding loses either side or the *LockOrderError's type -- over the
// wire, errors.As must find it as in-process.
func TestLockdepJoinSeedFailure(t *testing.T) {
	setup := func(h *Harness) {
		var mu1, mu2 dst.Mutex
		done := dst.MakeChan[bool](h.World(), 0)
		h.Go(func(w *dst.World) {
			mu1.Lock()
			mu2.Lock()
			mu2.Unlock()
			mu1.Unlock()
			done.Send(true)
		})
		h.Go(func(w *dst.World) {
			done.Recv()
			mu2.Lock()
			mu1.Lock()
			mu1.Unlock()
			mu2.Unlock()
		})
		h.Final("boom", func(w *dst.World) error { return errors.New("boom") })
	}
	res := runSeed(1, lockdepOpts(true), setup, nil)
	var lo *LockOrderError
	var fe *FinalError
	if !errors.As(res.Err, &lo) || !errors.As(res.Err, &fe) {
		t.Fatalf("the failure and the findings must both be reachable: %v", res.Err)
	}
	if res.Kind != "final" {
		t.Errorf("kind %q, want the seed's own failure's (final)", res.Kind)
	}
	msg := res.Err.Error()
	for _, want := range []string{"lock order inversion", "boom", "The seed also made lock-order findings"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the message doesn't show %q:\n%s", want, msg)
		}
	}
	// The seed's own failure comes first: the findings' part follows the
	// joiner, so the failure's first line -- its Signature -- is its own.
	iBoom, iFind := strings.Index(msg, "boom"), strings.Index(msg, "The seed also made lock-order findings")
	if iBoom < 0 || iFind < iBoom {
		t.Errorf("the seed's own failure doesn't come first:\n%s", msg)
	}
	if s, j := Signature(fe), Signature(res.Err); s != j {
		t.Errorf("the joined failure's signature %q, the seed's own %q:\n%s", j, s, msg)
	}
	// Over the record's encoding (a worker's Result crosses it): the
	// joined error keeps the real failure's Kind and both texts, and
	// errors.As finds the *LockOrderError as in-process -- the guide
	// promises it either way.
	joined := encodeErr(res.Err).decode()
	if failureOf(joined).Kind != "final" {
		t.Errorf("the encoded joined error's kind %q, want final", failureOf(joined).Kind)
	}
	if m := joined.Error(); !strings.Contains(m, "lock order inversion") || !strings.Contains(m, "boom") {
		t.Errorf("the encoded joined error lost a side:\n%s", m)
	}
	var jlo *LockOrderError
	if !errors.As(joined, &jlo) {
		t.Errorf("the encoded joined error lost the *LockOrderError's type: %v", joined)
	}
	// And the crossing for real: RunSeed's Result arrives through the
	// same encoding (RunPath), as a worker's does.
	wire := RunSeed(1, lockdepOpts(true), setup, nil)
	var wlo *LockOrderError
	if !errors.As(wire.Err, &wlo) {
		t.Errorf("over the wire the joined failure lost the *LockOrderError's type: %v (kind %q)", wire.Err, wire.Kind)
	}
	if !strings.Contains(wire.Err.Error(), "lock order inversion") || wire.Kind != "final" {
		t.Errorf("over the wire the joined failure lost a side: kind %q\n%s", wire.Kind, wire.Err)
	}
	// A program-wrapped real failure under the join: the wrapper's text
	// stays whole, and both types are still found.
	wrapJoined := &LockOrderError{Message: "the findings", err: fmt.Errorf("ctx: %w", &InvariantError{Name: "n", Err: errors.New("inner")})}
	wj := encodeErr(wrapJoined).decode()
	var wjlo *LockOrderError
	var wjin *InvariantError
	if !errors.As(wj, &wjlo) || !errors.As(wj, &wjin) {
		t.Errorf("the wrapped joined failure lost a type: %v", wj)
	}
	if m := wj.Error(); !strings.Contains(m, "ctx: ") || !strings.Contains(m, "inner") || !strings.Contains(m, "the findings") {
		t.Errorf("the wrapped joined failure lost a text:\n%s", m)
	}
	clean := RunSeed(1, lockdepOpts(true), func(h *Harness) {
		var mu1, mu2 dst.Mutex
		done := dst.MakeChan[bool](h.World(), 0)
		h.Go(func(w *dst.World) {
			mu1.Lock()
			mu2.Lock()
			mu2.Unlock()
			mu1.Unlock()
			done.Send(true)
		})
		h.Go(func(w *dst.World) {
			done.Recv()
			mu2.Lock()
			mu1.Lock()
			mu1.Unlock()
			mu2.Unlock()
		})
	}, nil)
	encoded := encodeErr(clean.Err).decode()
	var clo *LockOrderError
	if !errors.As(encoded, &clo) || clean.Kind != "lockorder" {
		t.Fatalf("the clean seed's error didn't survive the encoding: %v (%q)", encoded, clean.Kind)
	}
	// A real failure with no type of its own (h.Fail's, say) decides the
	// kind in-process and over the encoding alike: "fail", not
	// "lockorder" -- the wrapper doesn't take a failure that isn't its.
	plain := &LockOrderError{Message: "m", err: errors.New("x")}
	if k := failureOf(plain).Kind; k != "fail" {
		t.Errorf("the plain failure's in-process kind %q, want fail", k)
	}
	if k := failureOf(encodeErr(plain).decode()).Kind; k != "fail" {
		t.Errorf("the plain failure's encoded kind %q, want fail", k)
	}
}

// Verifies: [lockdep-joins-seed-failure]
// Fails if: the lockdep report hijacks a signature: a joined failure's
// Signature is the findings' rather than the seed's own failure's
// (exploration closes roots on signatures, shrink and dstbench count
// them: a finding would fold every joined failure into one), or a
// lockdep-only failure's first line carries a count, splitting one bug's
// signatures by how many findings the seed happened to make.
func TestLockdepSignatureStable(t *testing.T) {
	inv := &InvariantError{Name: "one leader", Err: errors.New("term 4 has two leaders")}
	joined := &LockOrderError{
		Message: "1. lock order inversion: L0 -> L1, first taken by g at f.go:3; L1 -> L0, first taken by h at g.go:4",
		err:     inv,
	}
	if s, j := Signature(inv), Signature(joined); s != j {
		t.Errorf("the finding hijacked the signature: joined %q, the seed's own %q", j, s)
	}
	// A lockdep-only failure's first line names the first finding's
	// sites, with no count: the same bug, found with one finding or ten,
	// has the same signature.
	one := &LockOrderError{Message: "1. lock order inversion: L0 -> L1, first taken by g at f.go:3; L1 -> L0, first taken by h at g.go:4"}
	many := &LockOrderError{Message: one.Message +
		"\n2. recursive read lock: L2 was read-locked by i at h.go:5" +
		"\n3. lock order inversion: L3 -> L4, first taken by j at i.go:6; L4 -> L3, first taken by k at j.go:7"}
	if s, m := Signature(one), Signature(many); s != m {
		t.Errorf("the finding count splits the signature: one %q, many %q", s, m)
	}
	first, _, _ := strings.Cut(one.Message, "\n")
	if !strings.Contains(first, "L0 -> L1") || strings.Contains(first, "findings") {
		t.Errorf("the first line doesn't name the first finding's sites without a count:\n%s", first)
	}
}

// Verifies: [lockdep-kills-drop-state]
// Fails if: a machine crashed while its goroutine holds locks (power
// loss), or a process killed while one does, leaves the run failing: a
// false cycle mixing the dead incarnation's orders with the restarted
// one's, or corrupted bookkeeping; or leaves the dead incarnation's
// order in the run's counts (the graph's edge count goes with it, and
// the crash hook has to call the detector at all). (The dropping itself
// -- the graph and held sets going with the machine -- is also
// internal/lockdep's TestMachineCrashedDrops.)
func TestLockdepKillAndCrash(t *testing.T) {
	for _, power := range []bool{false, true} { // a process kill; a machine crash
		res := RunSeed(1, lockdepOpts(true), func(h *Harness) {
			var muX, muY, muZ dst.Mutex
			boots := 0
			subject := func(w *dst.World) {
				boots++
				if boots == 1 {
					muX.Lock()
					muY.Lock()
					muY.Unlock()
					muX.Unlock() // the order X->Y, recorded
					muZ.Lock()   // held at the crash: its goroutine runs no defers
					w.Sleep(time.Hour)
				} else {
					muY.Lock() // the restarted incarnation's own order,
					muX.Lock() // the opposite of the dead one's
					muX.Unlock()
					muY.Unlock()
					w.Sleep(time.Hour)
				}
			}
			if power {
				a := h.Host("db1", subject)
				h.Go(func(w *dst.World) {
					w.Sleep(10 * time.Millisecond)
					a.PowerOff()
					a.PowerOn()
					w.Sleep(10 * time.Millisecond)
				})
			} else {
				a := h.Host("db1", func(w *dst.World) { w.Sleep(time.Hour) })
				side := h.Process(a, "side", subject)
				h.Go(func(w *dst.World) {
					w.Sleep(10 * time.Millisecond)
					side.Kill()
					side.Restart()
					w.Sleep(10 * time.Millisecond)
				})
			}
		}, nil)
		if res.Err != nil {
			t.Errorf("power loss %v: the run failed: %v", power, res.Err)
		}
		// The dead incarnation's X->Y went with its graph: the run counts
		// the restarted one's Y->X alone (the crash hook called the
		// detector, and the drop took the edge count with it).
		if s := res.lockdep; !s.On || s.Orders != 1 {
			t.Errorf("power loss %v: lockdep counts %d orders (On %v), want the restarted one's alone", power, s.Orders, s.On)
		}
	}
}

// Verifies: [lockdep-kills-drop-state]
// Fails if: a process crashed while it read-locks a lock another process
// also read-locks takes the survivor's hold with it -- the survivor's
// next order under the shared read lock goes unrecorded and the cycle
// through it is missed -- or invents an order from the dead one's read
// hold.
func TestLockdepCrashWhileOtherReadHolds(t *testing.T) {
	res := RunSeed(1, lockdepOpts(true), func(h *Harness) {
		var shared dst.RWMutex // read-held by both processes, as a package-level lock is
		var mu1 dst.Mutex
		n1held := dst.MakeChan[bool](h.World(), 0)
		n2held := dst.MakeChan[bool](h.World(), 0)
		killed := dst.MakeChan[bool](h.World(), 0)
		h.Host("n1", func(w *dst.World) {
			shared.RLock() // held across n2's crash
			n1held.Send(true)
			killed.Recv()
			mu1.Lock() // the order shared->mu1: only if n1's hold survived the crash
			mu1.Unlock()
			w.Go(func() { // the same machine: the order closes the cycle
				mu1.Lock()
				shared.RLock() // the order mu1->shared
				shared.RUnlock()
				mu1.Unlock()
			})
			w.Sleep(time.Hour)
		})
		a := h.Host("n2", func(w *dst.World) {
			shared.RLock()
			n2held.Send(true)
			w.Sleep(time.Hour) // read-locked at the crash
		})
		h.Go(func(w *dst.World) {
			n1held.Recv()
			n2held.Recv()
			a.PowerOff() // n2's machine crashes; it is not restarted
			killed.Send(true)
			w.Sleep(10 * time.Millisecond)
		})
	}, nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the cycle through the survivor's read hold not reported: %v (kind %q)", res.Err, res.Kind)
	}
}

// Verifies: [lockdep-holder-ends]
// Fails if: the end-of-goroutine wiring acts on the wrong goroutine's
// bookkeeping and the run fails or reports a finding it shouldn't -- a
// canary for the wiring, not a proof of the cleanup: an ending
// goroutine's own leftover entries are read by no later bookkeeping (a
// fresh goroutine is a fresh task), so no run can observe them. What
// the cleanup does -- the held entries and the owner index going with
// the goroutine -- is proven where a test can fail, in internal/lockdep's
// TestTaskEndDrops.
func TestLockdepHolderEnds(t *testing.T) {
	res := RunSeed(1, lockdepOpts(true), func(h *Harness) {
		var mu1, mu2 dst.Mutex
		done := dst.MakeChan[bool](h.World(), 0)
		h.Go(func(w *dst.World) {
			mu1.Lock()
			done.Send(true) // and returns holding it: the goroutine ends
		})
		h.Go(func(w *dst.World) {
			done.Recv()  // the holder has returned by the time this runs on
			mu1.Unlock() // another goroutine releases what it took
			mu2.Lock()
			mu2.Unlock()
		})
	}, nil)
	if res.Err != nil {
		t.Fatalf("the ending holder corrupted the run: %v", res.Err)
	}
}

// Verifies: [lockdep-unlock-by-other]
// Fails if: an unlock by another goroutine than the holder leaves the
// lock in the holder's held set: the old holder's next acquisition then
// adds a stale edge, and with the other goroutine's real mu2->mu1 order
// a false cycle is reported. (Go allows the unlock; the held set must
// drop the lock -- DESIGN's L8.)
func TestLockdepUnlockByOther(t *testing.T) {
	res := RunSeed(1, lockdepOpts(true), func(h *Harness) {
		var mu1, mu2 dst.Mutex
		handoff := dst.MakeChan[*dst.Mutex](h.World(), 0)
		ack := dst.MakeChan[bool](h.World(), 0)
		h.Go(func(w *dst.World) {
			mu1.Lock()
			handoff.Send(&mu1) // hand the lock to another goroutine
			ack.Recv()
			mu2.Lock()   // with stale bookkeeping (mu1 still in this
			mu2.Unlock() // goroutine's held set) this adds mu1->mu2:
		}) // with g2's mu2->mu1 below, a false cycle
		h.Go(func(w *dst.World) {
			m, _ := handoff.Recv()
			m.Unlock() // another goroutine unlocks: the held set must drop it
			mu2.Lock()
			mu1.Lock() // free: g2 just unlocked it. The real mu2->mu1 order.
			mu1.Unlock()
			mu2.Unlock()
			ack.Send(true)
		})
	}, nil)
	if res.Err != nil {
		t.Fatalf("the unlock by another goroutine corrupted the bookkeeping: %v", res.Err)
	}
}

// Verifies: [lockdep-reports-inversions]
// Fails if: a Cond.Wait's unlock-and-relock loses the goroutine's hold
// (the re-acquisition after the wake is not recorded): the order taken
// under the re-acquired lock goes unrecorded and the cycle through it is
// missed.
func TestLockdepCondWaitReacquire(t *testing.T) {
	res := RunSeed(1, lockdepOpts(true), func(h *Harness) {
		var mA, mC dst.Mutex
		c := dst.NewCond(&mA)
		gate := dst.MakeChan[bool](h.World(), 0)
		h.Go(func(w *dst.World) {
			mA.Lock()
			gate.Send(true) // the waiter is on, holding mA, before the signaler runs past its Recv
			c.Wait()        // releases mA and re-locks it on the wake: the hold must survive the round trip
			mC.Lock()       // the order mA->mC under the re-acquired hold: recorded only if it survived
			mC.Unlock()
			mA.Unlock()
		})
		h.Go(func(w *dst.World) {
			gate.Recv()
			mC.Lock()
			mA.Lock() // free once the first goroutine has parked: the order mC->mA
			mA.Unlock()
			mC.Unlock()
			c.Signal() // the waiter has parked (Wait's unlock and park are one step), so this wakes it
		})
	}, nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the cycle through the re-acquired lock not reported: %v (kind %q)", res.Err, res.Kind)
	}
}

// Verifies: [lockdep-callback-releases]
// Fails if: an Always check that read-locks and unlocks rw hides the
// goroutines' real cycle: the check's own RUnlock reported as a release
// of a lock it never took clears g1's read hold, so the rw->mu order --
// taken while g1 read-holds rw -- is never recorded, only mu->rw remains
// and the seed passes. The no-check twin proves the cycle is there to
// report.
func TestLockdepCheckReadLockKeepsCycle(t *testing.T) {
	setup := func(withCheck bool) func(h *Harness) {
		return func(h *Harness) {
			var rw dst.RWMutex
			var mu dst.Mutex
			if withCheck {
				h.Always("reads under rw", func() error {
					rw.RLock()
					rw.RUnlock()
					return nil
				})
			}
			step := dst.MakeChan[bool](h.World(), 0)
			h.Go(func(w *dst.World) {
				rw.RLock()
				w.Sleep(time.Millisecond) // lets steps (and checks) run while rw is read-held
				mu.Lock()                 // rw -> mu
				mu.Unlock()
				rw.RUnlock()
				step.Send(true)
			})
			h.Go(func(w *dst.World) {
				step.Recv()
				mu.Lock()
				rw.RLock() // mu -> rw: the real cycle closes
				rw.RUnlock()
				mu.Unlock()
			})
		}
	}
	for _, withCheck := range []bool{false, true} {
		res := RunSeed(1, lockdepOpts(true), setup(withCheck), nil)
		var lo *LockOrderError
		if !errors.As(res.Err, &lo) {
			t.Fatalf("with an Always check reading under rw=%v: the cycle not reported: %v (kind %q)", withCheck, res.Err, res.Kind)
		}
		if res.Kind != "lockorder" {
			t.Errorf("with an Always check reading under rw=%v: kind %q, want lockorder", withCheck, res.Kind)
		}
	}
}

// Verifies: [lockdep-per-process-graphs]
// Fails if: a package-level lock shared by two hosts' processes records
// the two processes' orders in one graph, mixing them into a false cycle
// (each acquisition belongs to the acquiring task's own incarnation's
// graph; no edge crosses hosts).
func TestLockdepSharedLockAcrossProcesses(t *testing.T) {
	res := RunSeed(1, lockdepOpts(true), func(h *Harness) {
		var muA, muB dst.Mutex // shared by the two processes, as a package-level lock is
		done := dst.MakeChan[bool](h.World(), 0)
		h.Host("n1", func(w *dst.World) {
			muA.Lock()
			muB.Lock()
			muB.Unlock()
			muA.Unlock() // the order A->B in n1's process
			done.Send(true)
			w.Sleep(time.Hour)
		})
		h.Host("n2", func(w *dst.World) {
			done.Recv()
			muB.Lock()
			muA.Lock()   // the opposite order in n2's process: sequenced
			muA.Unlock() // after n1's, so neither really waits
			muB.Unlock()
			w.Sleep(time.Hour)
		})
	}, nil)
	if res.Err != nil {
		t.Fatalf("the two processes' orders mixed into a false cycle: %v", res.Err)
	}
}

// lockdepStream is the shape the raw addresses came from (yamux's
// *Stream): a struct whose pointer-receiver methods lock a field, so the
// finding's first frame is a method call. A stack dump's frame line shows
// the receiver and the arguments as raw hex; the finding must not carry
// them.
type lockdepStream struct {
	mu dst.Mutex
	n  int
}

func (s *lockdepStream) bump() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	return s.n
}

// Verifies: [lockdep-stable-text]
// Fails if: a finding's text carries an address or an argument value (a
// "0x" anywhere), or the same seed's finding is not byte-identical across
// processes (the two Sweeps run their seed in fresh worker processes,
// each with its own address space; the in-process RunSeed is the third
// telling), or the finding doesn't name the method the locks were taken
// in.
func TestLockdepStableFindingText(t *testing.T) {
	setup := func(h *Harness) {
		s1, s2 := &lockdepStream{}, &lockdepStream{}
		done := dst.MakeChan[bool](h.World(), 0)
		h.Go(func(w *dst.World) {
			s1.mu.Lock()
			s2.bump() // the order s1.mu -> s2.mu, taken inside bump
			s1.mu.Unlock()
			done.Send(true)
		})
		h.Go(func(w *dst.World) {
			done.Recv()
			s2.mu.Lock()
			s1.bump() // the opposite order: a finding
			s2.mu.Unlock()
		})
	}
	res := RunSeed(1, lockdepOpts(true), setup, nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the inversion not reported: %v (kind %q)", res.Err, res.Kind)
	}
	texts := []string{lo.Error()}
	for range 2 { // fresh worker processes each time
		opts := lockdepOpts(true)
		opts.Seeds = 1
		opts.DeterminismChecks = 1
		rep := Sweep(t, opts, setup)
		if len(rep.Failed) != 1 {
			t.Fatalf("the sweep's seed didn't fail with the inversion: %d failed of %d runs", len(rep.Failed), rep.Runs)
		}
		var slo *LockOrderError
		if !errors.As(rep.Failed[0].Err, &slo) {
			t.Fatalf("the sweep's seed didn't fail with the inversion: %v", rep.Failed[0].Err)
		}
		texts = append(texts, slo.Error())
	}
	for i, txt := range texts[1:] {
		if txt != texts[0] {
			t.Errorf("the finding text isn't byte-identical across processes (run %d vs in-process):\n%s\n---\n%s", i+1, texts[0], txt)
		}
	}
	if strings.Contains(texts[0], "0x") {
		t.Errorf("the finding carries a raw address:\n%s", texts[0])
	}
	if !strings.Contains(texts[0], "bump") {
		t.Errorf("the finding doesn't name the method the locks were taken in:\n%s", texts[0])
	}
}

// lockdepFreshPairs is n goroutines each taking their own fresh mutex
// pair in the same order: n distinct orders, no cycle -- the edge cap's
// fodder.
func lockdepFreshPairs(n int) func(h *Harness) {
	return func(h *Harness) {
		for range n {
			h.Go(func(w *dst.World) {
				a, b := &dst.Mutex{}, &dst.Mutex{}
				a.Lock()
				b.Lock()
				b.Unlock()
				a.Unlock()
			})
		}
	}
}

// Verifies: [lockdep-report-caps]
// Fails if: a seed past the edge cap with no findings fails or goes
// unremarked (its Stats must say Capped, however its report stays
// empty), the sweep's note is missing from the lines Run prints (built
// here from the results, the cap hit in a seed that had no findings, so
// no report ever carried it), the note doesn't name the knob to raise
// (Options.LockdepMaxOrders, -dst.lockdepmax), the summary line's
// numbers are wrong, or a capped seed with findings loses the note from
// its report.
func TestLockdepCapNote(t *testing.T) {
	// The cap through the option (the flag's and the knob's own rules are
	// TestLockdepCapKnob's).
	opts := lockdepOpts(true)
	opts.LockdepMaxOrders = 8
	// Each goroutine takes its own fresh pair in the same order: 20
	// distinct orders, no cycle, past the cap of 8.
	clean := RunSeed(1, opts, lockdepFreshPairs(20), nil)
	if clean.Err != nil {
		t.Fatalf("the edge cap alone failed the seed: %v", clean.Err)
	}
	st := clean.lockdep
	if !st.On || !st.Capped || st.Cap != 8 || st.Orders != 8 || st.Findings != 0 || st.Locks != 40 {
		t.Errorf("the capped seed's record: %+v", st)
	}
	lines := lockdepLines(Report{Runs: 1, Results: []Result{clean}})
	if len(lines) != 2 {
		t.Fatalf("the sweep printed %d lockdep lines, want 2 (the summary and the cap's note):\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[0], "1 seeds: max 40 locks, 8 orders in a seed; 0 findings") {
		t.Errorf("the summary line is off:\n%s", lines[0])
	}
	if !strings.Contains(lines[1], "1 of 1 seeds hit the cap of 8 orders") || !strings.Contains(lines[1], "raise it with Options.LockdepMaxOrders or -dst.lockdepmax") {
		t.Errorf("the cap's note is missing, doesn't name the knob, or is off:\n%s", lines[1])
	}
	// The same, with a finding: the cycle first (its two orders must be
	// in before the cap fills), then enough further orders to reach the
	// cap. The report carries the note itself, and the summary counts the
	// finding.
	found := RunSeed(1, opts, func(h *Harness) {
		var mu1, mu2 dst.Mutex
		sequenced := dst.MakeChan[bool](h.World(), 0)
		gates := make([]dst.Chan[bool], 20) // one per pad: one Send wakes one Recv
		for i := range gates {
			gates[i] = dst.MakeChan[bool](h.World(), 0)
		}
		h.Go(func(w *dst.World) {
			mu1.Lock()
			mu2.Lock()
			mu2.Unlock()
			mu1.Unlock()
			sequenced.Send(true)
		})
		h.Go(func(w *dst.World) {
			sequenced.Recv()
			mu2.Lock()
			mu1.Lock() // the cycle: two orders in
			mu1.Unlock()
			mu2.Unlock()
			for _, g := range gates {
				g.Send(true)
			}
		})
		for _, g := range gates {
			h.Go(func(w *dst.World) {
				g.Recv() // the cycle is in before any pad order
				a, b := &dst.Mutex{}, &dst.Mutex{}
				a.Lock()
				b.Lock()
				b.Unlock()
				a.Unlock()
			})
		}
	}, nil)
	var lo *LockOrderError
	if !errors.As(found.Err, &lo) {
		t.Fatalf("the inversion not reported: %v", found.Err)
	}
	if !strings.Contains(lo.Error(), "reached its cap of 8 edges") {
		t.Errorf("the capped seed's report lost the cap's note:\n%s", lo)
	}
	if st := found.lockdep; !st.On || !st.Capped || st.Findings != 1 || st.Orders != 8 {
		t.Errorf("the capped seed with a finding's record: %+v", st)
	}
	lines = lockdepLines(Report{Runs: 1, Results: []Result{clean, found}})
	if len(lines) != 2 || !strings.Contains(lines[0], "2 seeds") || !strings.Contains(lines[0], "1 findings") || !strings.Contains(lines[1], "2 of 2 seeds") {
		t.Errorf("the sweep's lines over both seeds are off:\n%s", strings.Join(lines, "\n"))
	}
}

// Verifies: [lockdep-report-caps]
// Fails if: a process at the edge cap, crashed and restarted, has the
// dead incarnation's edges still counting against the cap -- the
// restarted incarnation's orders go unrecorded (the run counts none of
// them) -- or the crash invents orders. The cap counts the live
// bookkeeping: the crash frees its places.
func TestLockdepCapFreedByRestart(t *testing.T) {
	opts := lockdepOpts(true)
	opts.LockdepMaxOrders = 4
	res := RunSeed(1, opts, func(h *Harness) {
		boots := 0
		a := h.Host("p1", func(w *dst.World) { w.Sleep(time.Hour) })
		side := h.Process(a, "side", func(w *dst.World) {
			boots++
			if boots == 1 {
				// Five fresh pairs: the fifth order is past the cap of
				// 4, so the seed says so (Capped).
				for range 5 {
					x, y := &dst.Mutex{}, &dst.Mutex{}
					x.Lock()
					y.Lock()
					y.Unlock()
					x.Unlock()
				}
				w.Sleep(time.Hour) // nothing held at the kill
			} else {
				x, y := &dst.Mutex{}, &dst.Mutex{}
				x.Lock()
				y.Lock() // the restarted incarnation's order: recorded
				y.Unlock()
				x.Unlock()
				w.Sleep(time.Hour)
			}
		})
		h.Go(func(w *dst.World) {
			w.Sleep(10 * time.Millisecond)
			side.Kill() // the cap frees with its graph
			side.Restart()
			w.Sleep(10 * time.Millisecond)
		})
	}, nil)
	if res.Err != nil {
		t.Fatalf("the run failed: %v", res.Err)
	}
	st := res.lockdep
	if !st.On || !st.Capped || st.Cap != 4 {
		t.Errorf("the capped seed's record: %+v", st)
	}
	// The dead incarnation's five attempts went with its graph (four
	// edges recorded, the fifth refused); the restarted one's order
	// records into the freed places.
	if st.Orders != 1 {
		t.Errorf("lockdep counts %d orders after the restart, want the restarted one's alone", st.Orders)
	}
}

// Verifies: [lockdep-report-caps], [replay-command]
// Fails if: the cap's knob misbehaves -- 0 doesn't take the default cap,
// the flag (-dst.lockdepmax) doesn't set it or doesn't win over the
// option when both are set, or a negative one (by option or by flag)
// runs a seed instead of failing the sweep with the knob named; or a
// run's record doesn't carry the detection flags it had by flag for the
// replay lines.
func TestLockdepCapKnob(t *testing.T) {
	// 0 -- the zero value, and what the flag defaults to -- takes the
	// default cap, and the record carries no flag.
	res := RunSeed(1, lockdepOpts(true), lockdepFreshPairs(2), nil)
	if st := res.lockdep; !st.On || st.Cap != 32768 || st.Capped {
		t.Errorf("no cap set: the run's record: %+v (want On, the default cap 32768, uncapped)", st)
	}
	if len(res.detection) != 0 {
		t.Errorf("the run's record carries flags it didn't have: %v", res.detection)
	}
	// The flag sets the cap, and wins over the option when both are set.
	// Both detection flags on by flag, the record carries them both for
	// the replay lines ([replay-command]).
	old, oldLd := *flagLockdepMax, *flagLockdep
	*flagLockdepMax = 8
	*flagLockdep = true
	defer func() { *flagLockdepMax, *flagLockdep = old, oldLd }()
	opts := lockdepOpts(true)
	opts.LockdepMaxOrders = 64
	res = RunSeed(1, opts, lockdepFreshPairs(20), nil)
	if st := res.lockdep; !st.On || !st.Capped || st.Cap != 8 || st.Orders != 8 {
		t.Errorf("the flag's cap not taken: %+v (want On, Capped, cap 8, 8 orders)", st)
	}
	if !slices.Contains(res.detection, "-dst.lockdep") || !slices.Contains(res.detection, "-dst.lockdepmax=8") {
		t.Errorf("the run's record doesn't carry the flags it had for the replay lines: %v", res.detection)
	}
	// A negative cap fails the sweep before a seed runs, naming the knob:
	// by option, and by flag (which wins over it).
	*flagLockdepMax = 0
	for _, by := range []string{"option", "flag"} {
		func() {
			defer func() {
				r := recover()
				if r == nil {
					t.Errorf("the negative cap by %s ran a seed", by)
					return
				}
				if !strings.Contains(fmt.Sprint(r), "LockdepMaxOrders") {
					t.Errorf("the negative cap by %s's error doesn't name the knob: %v", by, r)
				}
			}()
			opts := lockdepOpts(true)
			opts.LockdepMaxOrders = -1
			if by == "flag" {
				*flagLockdepMax = -1
			}
			RunSeed(1, opts, lockdepFreshPairs(2), nil)
		}()
	}
}

// Verifies: [lockdep-no-schedule-change]
// Fails if: the same seed's run differs with detection on and off -- a
// different fingerprint, step count or simulated time (the detector must
// not draw, yield, log or touch the schedule; the golden check is the
// determinism suite's, step 3).
func TestLockdepNoScheduleChange(t *testing.T) {
	setup := func(h *Harness) {
		var muA, muB dst.Mutex
		done := dst.MakeChan[bool](h.World(), 0)
		h.Go(func(w *dst.World) {
			for range 5 {
				muA.Lock()
				muB.Lock()
				muB.Unlock()
				muA.Unlock()
			}
			done.Send(true)
		})
		h.Go(func(w *dst.World) {
			done.Recv()
			for range 5 {
				muA.Lock()
				muB.Lock()
				muB.Unlock()
				muA.Unlock()
			}
		})
	}
	off := RunSeed(1, lockdepOpts(false), setup, nil)
	on := RunSeed(1, lockdepOpts(true), setup, nil)
	if off.Err != nil || on.Err != nil {
		t.Fatalf("the workload failed: off %v, on %v", off.Err, on.Err)
	}
	if on.Fingerprint != off.Fingerprint || on.Steps != off.Steps || on.SimTime != off.SimTime {
		t.Errorf("the schedule changed: off (%016x, %d steps, %v), on (%016x, %d steps, %v)",
			off.Fingerprint, off.Steps, off.SimTime, on.Fingerprint, on.Steps, on.SimTime)
	}
}

// yamuxStream mimics yamux's *Stream (the false alarm of FINDINGS.md):
// Read takes the state lock then the recv lock; sendWindowUpdate takes
// the recv lock then calls sendFlags, which takes the state lock. The
// two orders on one instance form the cycle state -> recv -> state, safe
// only by yamux's ownership contract (one Read goroutine; the rest
// before handoff), which the detector can't see.
type yamuxStream struct {
	stateLock dst.Mutex
	recvLock  dst.Mutex
}

// Read takes state -> recv, as yamux's (*Stream).Read does in its close
// branch.
func (s *yamuxStream) Read() {
	s.stateLock.Lock()
	s.recvLock.Lock()
	s.recvLock.Unlock()
	s.stateLock.Unlock()
}

// sendFlags takes the state lock, as yamux's (*Stream).sendFlags does.
func (s *yamuxStream) sendFlags() {
	s.stateLock.Lock()
	s.stateLock.Unlock()
}

// sendWindowUpdate takes the recv lock then calls sendFlags: recv ->
// state.
func (s *yamuxStream) sendWindowUpdate() {
	s.recvLock.Lock()
	s.sendFlags()
	s.recvLock.Unlock()
}

// Verifies: [lockdep-excuse-passes]
// Fails if: the yamux shape (Read's state->recv against
// sendWindowUpdate's recv->state on one stream) is not reported without
// an excuse, or with the excuse naming both ends of every order still
// fails the seed or isn't counted excused in the sweep's summary, or an
// excuse naming only the two takers (Read and sendFlags -- all the old
// rule recorded) excuses the cycle: the recv->state order is taken by
// sendFlags but held under sendWindowUpdate, and naming only the takers
// would excuse any other function that holds recv and calls sendFlags.
// The excusing entry's taker names come from the report's own finding,
// so a capture change that moved the sites would fail this.
func TestLockdepYamuxShape(t *testing.T) {
	setup := func(h *Harness) {
		s := &yamuxStream{}
		done := dst.MakeChan[bool](h.World(), 0)
		h.Go(func(w *dst.World) { // the stream's one Read goroutine
			s.Read()
			done.Send(true)
		})
		h.Go(func(w *dst.World) { // before handoff: sendWindowUpdate
			done.Recv()
			s.sendWindowUpdate()
		})
	}
	// Unexcused, the cycle is reported; its finding names the two sites.
	res := RunSeed(1, lockdepOpts(true), setup, nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the yamux shape's cycle not reported: %v (kind %q)", res.Err, res.Kind)
	}
	read, flags := "dsttest.(*yamuxStream).Read", "dsttest.(*yamuxStream).sendFlags"
	if !strings.Contains(lo.Error(), read) || !strings.Contains(lo.Error(), flags) {
		t.Fatalf("the finding doesn't name the two sites %q and %q:\n%s", read, flags, lo)
	}
	// The takers-only entry -- the functions that took the second lock,
	// all the old rule recorded -- must not excuse: the holder of the
	// recv->state order is sendWindowUpdate, and the entry has to name it.
	takers := lockdepOpts(true)
	takers.LockdepExcuse = []string{read + " <-> " + flags}
	if res := RunSeed(1, takers, setup, nil); res.Err == nil {
		t.Errorf("the takers-only entry %q hid the cycle", takers.LockdepExcuse[0])
	}
	// Excused by the names covering both ends of every order (by suffix,
	// the package path left off), the seed passes and the sweep counts it.
	window := "dsttest.(*yamuxStream).sendWindowUpdate"
	opts := lockdepOpts(true)
	opts.LockdepExcuse = []string{read + " <-> " + window + " <-> " + flags}
	opts.Seeds = 1
	rep := Sweep(t, opts, setup)
	if len(rep.Failed) != 0 {
		t.Fatalf("the excused yamux cycle failed: %v", rep.Failed[0].Err)
	}
	lines := lockdepLines(rep)
	if len(lines) != 1 || !strings.Contains(lines[0], "0 findings, 1 excused") {
		t.Errorf("the sweep's summary doesn't count the excused yamux cycle:\n%s", strings.Join(lines, "\n"))
	}
	t.Logf("the yamux sweep's summary: %s", lines[0])
}

// retentionBig is a per-request object with a lock of its own: the shape
// that pinned memory when the detector keyed its bookkeeping on the lock
// object (a package-level lock's scheduler cache kept the detector, the
// detector the locks, the locks the objects).
type retentionBig struct {
	mu  dst.Mutex
	pad [1 << 20]byte
}

// Verifies: [lockdep-no-lock-retention]
// Fails if: the detector's bookkeeping keeps a run's lock objects alive
// past the run: an object the run locked and dropped, with a package-level
// lock in the run (its scheduler cache outliving the run), is still
// retained after the seed ends, and its finalizer never runs -- with
// detection on as well as off.
func TestLockdepNoLockRetention(t *testing.T) {
	for _, on := range []bool{false, true} {
		var pkgMu dst.Mutex // a real user's package-level lock: it caches the run's scheduler
		freed := make(chan bool, 1)
		res := RunSeed(1, lockdepOpts(on), func(h *Harness) {
			b := &retentionBig{}
			runtime.SetFinalizer(b, func(*retentionBig) { freed <- true })
			h.Go(func(w *dst.World) {
				pkgMu.Lock()
				b.mu.Lock()
				b.mu.Unlock()
				pkgMu.Unlock()
			})
		}, nil)
		if res.Err != nil {
			t.Fatalf("lockdep=%v: the run failed: %v", on, res.Err)
		}
		got := false
		deadline := time.Now().Add(5 * time.Second)
		for !got && time.Now().Before(deadline) {
			runtime.GC()
			select {
			case <-freed:
				got = true
			case <-time.After(10 * time.Millisecond):
			}
		}
		if !got {
			t.Fatalf("lockdep=%v: the run's locked-and-dropped object is still retained after the run (a package-level lock's scheduler cache keeps the detector, which kept the lock)", on)
		}
	}
}

// Verifies: [lockdep-no-lock-retention]
// Fails if: a run taking many short-lived locks' own locks pins their
// objects for the run: 200 dropped 1 MiB objects, each locked and
// unlocked once, leave the heap at the run's end holding them (hundreds
// of MiB) instead of the run's own small footprint.
func TestLockdepHeapNotPinnedByLocks(t *testing.T) {
	// The budget is for what this run adds to the heap, measured from its
	// start: the process's heap also holds what earlier tests of the
	// package left (it grows with the package, not with this run).
	const budget = 64 << 20 // the 200 objects alone are 200 MiB: pinning them is the failure
	heapNow := func() uint64 {
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return ms.HeapAlloc
	}
	for _, on := range []bool{false, true} {
		var start, heap uint64
		res := RunSeed(1, lockdepOpts(on), func(h *Harness) {
			start = heapNow()
			h.Go(func(w *dst.World) {
				for range 200 {
					b := &retentionBig{} // a per-request object with its own lock, dropped after use
					b.mu.Lock()
					b.mu.Unlock()
				}
			})
			h.Final("heap", func(w *dst.World) error {
				heap = heapNow()
				return nil
			})
		}, nil)
		if res.Err != nil {
			t.Fatalf("lockdep=%v: the run failed: %v", on, res.Err)
		}
		grew := int64(heap) - int64(start)
		if grew > budget {
			t.Fatalf("lockdep=%v: the run grew the heap by %d MiB after 200 dropped 1 MiB objects (budget %d MiB): the run's locks pinned their objects", on, grew>>20, budget>>20)
		}
		t.Logf("lockdep=%v: the run grew the heap by %d MiB (from %d MiB)", on, grew>>20, start>>20)
	}
}

// lockdepFS is a device written outside the kit -- like examples/blobfs,
// an ordinary dst.FS over a map -- whose own code carries the bug a
// user's device would: two dst.Mutexes (meta for the tree, data for a
// file's bytes) taken in opposite orders by two of its methods. The
// detector watches its locks like any code's.
type lockdepFS struct {
	meta  dst.Mutex // the tree: the dirs and files maps
	data  dst.Mutex // a file's bytes
	dirs  map[string]bool
	files map[string]*lockdepFile
}

// lockdepFile is an open file: the caller's until Close, so its methods
// take no lock.
type lockdepFile struct {
	name string
	buf  []byte
	pos  int64
}

func (f *lockdepFile) Read(p []byte) (int, error) {
	if f.pos >= int64(len(f.buf)) {
		return 0, io.EOF
	}
	n := copy(p, f.buf[f.pos:])
	f.pos += int64(n)
	return n, nil
}

func (f *lockdepFile) Write(p []byte) (int, error) { return f.WriteAt(p, f.pos) }

func (f *lockdepFile) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= int64(len(f.buf)) {
		return 0, io.EOF
	}
	n := copy(p, f.buf[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *lockdepFile) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("lockdepFS: negative offset")
	}
	if end := off + int64(len(p)); end > int64(len(f.buf)) {
		f.buf = append(f.buf, make([]byte, end-int64(len(f.buf)))...)
	}
	copy(f.buf[off:], p)
	f.pos = off + int64(len(p))
	return len(p), nil
}

func (f *lockdepFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		f.pos = offset
	case io.SeekCurrent:
		f.pos += offset
	case io.SeekEnd:
		f.pos = int64(len(f.buf)) + offset
	}
	return f.pos, nil
}

func (f *lockdepFile) Close() error { return nil }
func (f *lockdepFile) Name() string { return f.name }
func (f *lockdepFile) Sync() error  { return nil }

func (f *lockdepFile) Stat() (fs.FileInfo, error) {
	return lockdepInfo{name: f.name, size: int64(len(f.buf))}, nil
}

func (f *lockdepFile) Truncate(size int64) error {
	if size < 0 {
		return errors.New("lockdepFS: negative size")
	}
	if int64(len(f.buf)) > size {
		f.buf = f.buf[:size]
	} else if size > int64(len(f.buf)) {
		f.buf = append(f.buf, make([]byte, size-int64(len(f.buf)))...)
	}
	return nil
}

func (f *lockdepFile) ReadDir(int) ([]fs.DirEntry, error) {
	return nil, &fs.PathError{Op: "readdir", Path: f.name, Err: errors.New("not a directory")}
}

// lockdepInfo is the device's file info.
type lockdepInfo struct {
	name string
	size int64
	dir  bool
}

func (i lockdepInfo) Name() string       { return i.name }
func (i lockdepInfo) Size() int64        { return i.size }
func (i lockdepInfo) ModTime() time.Time { return time.Time{} }
func (i lockdepInfo) IsDir() bool        { return i.dir }
func (i lockdepInfo) Sys() any           { return nil }
func (i lockdepInfo) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}

// OpenFile is (*lockdepFS).OpenFile: it creates the file under O_CREATE
// and empties it under O_TRUNC. Every method but Stat takes the device's
// locks meta then data -- Stat's opposite order is the device's own
// bug, the kind this test plants.
func (d *lockdepFS) OpenFile(name string, flag int, perm fs.FileMode) (dst.File, error) {
	d.meta.Lock()
	defer d.meta.Unlock()
	d.data.Lock()
	defer d.data.Unlock()
	f, ok := d.files[name]
	switch {
	case flag&os.O_CREATE != 0 && !ok:
		f = &lockdepFile{name: name}
		d.files[name] = f
	case !ok:
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if flag&os.O_TRUNC != 0 {
		f.buf = nil
	}
	return f, nil
}

func (d *lockdepFS) Mkdir(name string, perm fs.FileMode) error {
	d.meta.Lock()
	defer d.meta.Unlock()
	d.data.Lock()
	defer d.data.Unlock()
	if d.dirs[name] {
		return &fs.PathError{Op: "mkdir", Path: name, Err: fs.ErrExist}
	}
	d.dirs[name] = true
	return nil
}

func (d *lockdepFS) MkdirAll(path string, perm fs.FileMode) error {
	d.meta.Lock()
	defer d.meta.Unlock()
	d.data.Lock()
	defer d.data.Unlock()
	for p := path; p != ""; {
		d.dirs[p] = true
		i := strings.LastIndex(p, "/")
		if i <= 0 {
			break
		}
		p = p[:i]
	}
	return nil
}

func (d *lockdepFS) Remove(name string) error {
	d.meta.Lock()
	defer d.meta.Unlock()
	d.data.Lock()
	defer d.data.Unlock()
	if _, ok := d.files[name]; ok {
		delete(d.files, name)
		return nil
	}
	if d.dirs[name] {
		delete(d.dirs, name)
		return nil
	}
	return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
}

func (d *lockdepFS) RemoveAll(name string) error {
	d.meta.Lock()
	defer d.meta.Unlock()
	d.data.Lock()
	defer d.data.Unlock()
	pre := name + "/"
	for k := range d.dirs { // deletions only: no iteration order is observable
		if k == name || strings.HasPrefix(k, pre) {
			delete(d.dirs, k)
		}
	}
	for k := range d.files {
		if k == name || strings.HasPrefix(k, pre) {
			delete(d.files, k)
		}
	}
	return nil
}

func (d *lockdepFS) Rename(oldpath, newpath string) error {
	d.meta.Lock()
	defer d.meta.Unlock()
	d.data.Lock()
	defer d.data.Unlock()
	if f, ok := d.files[oldpath]; ok {
		delete(d.files, oldpath)
		f.name = newpath
		d.files[newpath] = f
		return nil
	}
	if d.dirs[oldpath] {
		delete(d.dirs, oldpath)
		d.dirs[newpath] = true
		return nil
	}
	return &fs.PathError{Op: "rename", Path: oldpath, Err: fs.ErrNotExist}
}

// Stat takes the device's locks data then meta -- the opposite of every
// other method's order: the device's own lock-order bug.
func (d *lockdepFS) Stat(name string) (fs.FileInfo, error) {
	d.data.Lock()
	defer d.data.Unlock()
	d.meta.Lock()
	defer d.meta.Unlock()
	if d.dirs[name] {
		return lockdepInfo{name: name, dir: true}, nil
	}
	if f, ok := d.files[name]; ok {
		return lockdepInfo{name: f.name, size: int64(len(f.buf))}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
}

func (d *lockdepFS) ReadDir(name string) ([]fs.DirEntry, error) {
	d.meta.Lock()
	defer d.meta.Unlock()
	d.data.Lock()
	defer d.data.Unlock()
	pre := name + "/"
	var names []string
	for k := range d.dirs {
		if strings.HasPrefix(k, pre) && !strings.Contains(k[len(pre):], "/") {
			names = append(names, k)
		}
	}
	for k := range d.files {
		if strings.HasPrefix(k, pre) && !strings.Contains(k[len(pre):], "/") {
			names = append(names, k)
		}
	}
	slices.Sort(names) // the listing is the map's order made observable: sort it
	out := make([]fs.DirEntry, 0, len(names))
	for _, n := range names {
		info := lockdepInfo{name: n}
		if d.dirs[n] {
			info.dir = true
		} else if f, ok := d.files[n]; ok {
			info.size = int64(len(f.buf))
		}
		out = append(out, fs.FileInfoToDirEntry(info))
	}
	return out, nil
}

// Verifies: [lockdep-reports-inversions]
// Fails if: a cycle taken through a user-written device's own locks (a
// dst.FS whose methods take its two mutexes in opposite orders) is not
// reported, or is reported without the device's methods as the orders'
// sites; or the consistent-order twin is reported.
func TestLockdepUserDeviceFS(t *testing.T) {
	setup := func(plant bool) func(h *Harness) {
		return func(h *Harness) {
			d := &lockdepFS{dirs: map[string]bool{"/": true}, files: map[string]*lockdepFile{}}
			db := h.Host("n1", func(w *dst.World) { w.Sleep(time.Hour) },
				Device("memfs", func(sim.Env) *lockdepFS { return d }))
			done := dst.MakeChan[bool](h.World(), 0)
			h.Go(func(w *dst.World) {
				mfs := dst.Device[dst.FS](db.World(), "memfs")
				mfs.MkdirAll("a/b", 0o755) // the device's order: meta -> data
				done.Send(true)
			})
			h.Go(func(w *dst.World) {
				done.Recv()
				mfs := dst.Device[dst.FS](db.World(), "memfs")
				if plant {
					mfs.Stat("a/b") // the device's opposite order: data -> meta
				} else {
					mfs.MkdirAll("c/d", 0o755) // the same order: no cycle
				}
			})
		}
	}
	// The consistent-order twin passes.
	if res := RunSeed(1, lockdepOpts(true), setup(false), nil); res.Err != nil {
		t.Fatalf("the device's same-order calls reported: %v", res.Err)
	}
	// The planted one: the cycle through the device's own locks is
	// reported, with the device's methods as the orders' sites.
	res := RunSeed(1, lockdepOpts(true), setup(true), nil)
	var lo *LockOrderError
	if !errors.As(res.Err, &lo) {
		t.Fatalf("the cycle through the device's own locks not reported: %v (kind %q)", res.Err, res.Kind)
	}
	for _, want := range []string{"MkdirAll", "Stat"} {
		if !strings.Contains(lo.Error(), want) {
			t.Errorf("the finding doesn't name the device's %s as an order's site:\n%s", want, lo)
		}
	}
}

// deadGraphHeap runs a process that takes `pairs` fresh lock pairs (a
// graph of that many orders) and, when cycle, the excused reader/sender
// 2-cycle, and is killed and restarted `restarts` times; it returns the
// heap in use after a GC at the run's end, and the run's record.
func deadGraphHeap(t *testing.T, restarts, pairs int, cycle, excuse bool) (uint64, lockdep.Stats) {
	t.Helper()
	opts := lockdepOpts(true)
	opts.ExactTime = true // each incarnation takes its 3000 orders before the kill
	if excuse {
		opts.LockdepExcuse = []string{twoCycleExcuse}
	}
	var heap uint64
	res := RunSeed(1, opts, func(h *Harness) {
		a := h.Host("p1", func(w *dst.World) { w.Sleep(time.Hour) })
		side := h.Process(a, "side", func(w *dst.World) {
			for range pairs {
				x, y := &dst.Mutex{}, &dst.Mutex{}
				x.Lock()
				y.Lock()
				y.Unlock()
				x.Unlock()
			}
			if cycle {
				excusedReader()
				excusedSender()
			}
			w.Sleep(time.Hour)
		})
		h.Go(func(w *dst.World) {
			for range restarts {
				w.Sleep(10 * time.Millisecond)
				side.Kill()
				side.Restart()
			}
		})
		h.Final("heap", func(w *dst.World) error {
			runtime.GC()
			runtime.GC()
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			heap = ms.HeapAlloc
			return nil
		})
	}, nil)
	return heap, res.lockdep
}

// Verifies: [lockdep-report-caps]
// Fails if: a crashed incarnation's graph stays reachable once a cycle
// was judged in it -- a finding's or an excused cycle's key holding the
// graph, or a held cycle holding it past the crash -- so that restarts
// of a process with a recurring cycle grow the heap by the dead graphs
// (about 800 KB each at 3000 orders: tens of MB over 40 restarts), while
// the order cap's count says they were freed. The heap at the end of 40
// restarts must not exceed the heap of 5 by more than a few graphs'
// worth, with a cycle per incarnation found (a finding) or excused.
func TestLockdepDeadGraphsFreed(t *testing.T) {
	for _, excuse := range []bool{false, true} {
		short, _ := deadGraphHeap(t, 5, 3000, true, excuse)
		long, st := deadGraphHeap(t, 40, 3000, true, excuse)
		t.Logf("excuse=%v: heap after 5 restarts %d KiB, after 40 %d KiB (live orders %d)", excuse, short>>10, long>>10, st.Orders)
		if long > short+3<<20 {
			t.Errorf("excuse=%v: the heap grew %d KiB from 5 to 40 restarts: dead incarnations' graphs are retained", excuse, (long-short)>>10)
		}
		// Settling a dead graph's held cycles at its crash keeps them
		// counted: one per incarnation, 41 in all.
		if excuse && (st.Excused != 41 || st.Findings != 0) {
			t.Errorf("the excused cycle of each of 41 incarnations: %d excused, %d findings (want 41, 0)", st.Excused, st.Findings)
		}
	}
}

// Verifies: [lockdep-reports-inversions]
// Fails if: one cycle is reported once per process or per incarnation
// that took it (two processes running the same code give two findings,
// 21 restarts 21), or the run-wide dedup merges what is not the same
// cycle: a cycle through other functions in another process is its own
// finding.
func TestLockdepOneFindingPerCycle(t *testing.T) {
	// Two processes, one cycle's code: one finding.
	res := RunSeed(1, lockdepOpts(true), func(h *Harness) {
		h.Host("p1", func(w *dst.World) { excusedReader(); excusedSender(); w.Sleep(time.Hour) })
		h.Host("p2", func(w *dst.World) { w.Sleep(time.Second); excusedReader(); excusedSender(); w.Sleep(time.Hour) })
	}, nil)
	if res.lockdep.Findings != 1 {
		t.Errorf("two processes took the same cycle: %d findings, want 1", res.lockdep.Findings)
	}
	// 21 incarnations of one process, each taking it: one finding.
	res = RunSeed(1, lockdepOpts(true), func(h *Harness) {
		a := h.Host("p1", func(w *dst.World) { w.Sleep(time.Hour) })
		side := h.Process(a, "side", func(w *dst.World) {
			excusedReader()
			excusedSender()
			w.Sleep(time.Hour)
		})
		h.Go(func(w *dst.World) {
			for range 20 {
				w.Sleep(10 * time.Millisecond)
				side.Kill()
				side.Restart()
			}
		})
	}, nil)
	if res.lockdep.Findings != 1 {
		t.Errorf("21 incarnations took the same cycle: %d findings, want 1", res.lockdep.Findings)
	}
	// The same locks' order through another function (excusedThird) in a
	// second process is a different cycle: its own finding.
	res = RunSeed(1, lockdepOpts(true), func(h *Harness) {
		h.Host("p1", func(w *dst.World) { excusedReader(); excusedSender(); w.Sleep(time.Hour) })
		h.Host("p2", func(w *dst.World) { w.Sleep(time.Second); excusedReader(); excusedThird(); w.Sleep(time.Hour) })
	}, nil)
	if res.lockdep.Findings != 2 {
		t.Errorf("two processes took cycles through different functions: %d findings, want 2", res.lockdep.Findings)
	}
}

// Verifies: [lockdep-excuse-stale]
// Fails if: Plants' per-sweep summary (surface with stale false) prints
// the stale-excuse note -- each plant's sweep runs a different plant, so
// an excuse only a planted cycle uses would be called stale in the base
// sweep -- or Sweep's (stale true) leaves it out.
func TestSurfacePlantsOmitStale(t *testing.T) {
	rep := Report{Results: []Result{{Seed: 1, lockdep: lockdep.Stats{On: true}, lockdepStale: []string{"pkg.a <-> pkg.b"}}}}
	has := func(lines []string) bool {
		for _, l := range lines {
			if strings.HasPrefix(l, lockdepStalePrefix) {
				return true
			}
		}
		return false
	}
	if !has(surfaceLines(rep, true)) {
		t.Errorf("Sweep's summary lost the stale note:\n%s", strings.Join(surfaceLines(rep, true), "\n"))
	}
	if has(surfaceLines(rep, false)) {
		t.Errorf("Plants' summary prints the stale note:\n%s", strings.Join(surfaceLines(rep, false), "\n"))
	}
	if len(surfaceLines(rep, false)) == 0 {
		t.Errorf("Plants' summary dropped the lockdep line too")
	}
}
