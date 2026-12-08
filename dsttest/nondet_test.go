package dsttest_test

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/bundle"
)

// nondetAttempts is process-wide state the workload below reads: an escape
// on the kit's own list (package-level state decided outside the World).
// Every run of the test — the sweeps', the determinism reruns' and the
// pinpoint reruns' — takes the next value, so any two runs of a seed
// disagree, at the Lock chosen from it.
var nondetAttempts atomic.Int64

// counterSetup's workload holds a lock on eight locks in a fixed order,
// then takes one of them again, chosen from nondetAttempts (a scheduling
// point: which one it waits at is the run's outcome, and where two runs
// first differ).
func counterSetup(h *dsttest.Harness) {
	locks := map[int]*dst.Mutex{}
	var took int
	h.Go(func(w *dst.World) {
		for i := range 8 { // met in a fixed order first: each gets its number
			m := &dst.Mutex{}
			m.Lock()
			m.Unlock()
			locks[i] = m
		}
		took = int(nondetAttempts.Add(1) % 8) //dst:ok setup-state: process-wide state is the nondeterminism under test
		locks[took].Lock()
		locks[took].Unlock()
		w.Sleep(time.Millisecond)
	})
	h.Final("took", func(*dst.World) error { return fmt.Errorf("took lock %d", took) })
}

// mapOrderSetup is yamux's Session.Close in small: goroutines each
// holding a lock are met in a fixed order, then one goroutine ranges
// over a map of the locks, taking each (a scheduling point): Go's map
// order decides which lock it takes first, and the order it took them
// is the run's outcome (its Final check fails with it).
func mapOrderSetup(h *dsttest.Harness) {
	locks := map[int]*dst.Mutex{}
	var order []string
	h.Go(func(w *dst.World) {
		for i := range 8 { // met in a fixed order first: each gets its number
			m := &dst.Mutex{}
			m.Lock()
			m.Unlock()
			locks[i] = m
		}
		for i, m := range locks { // the nondeterminism
			m.Lock()
			order = append(order, fmt.Sprint(i))
			m.Unlock()
		}
		w.Sleep(time.Millisecond)
	})
	h.Final("order", func(*dst.World) error { return fmt.Errorf("locked in order %s", strings.Join(order, ",")) })
}

// Verifies: [nondeterministic-bundles], [nondeterminism-located],
// [steps-name-objects]
// A seed whose outcome is decided by package-level state, in Run, Sweep
// and Plants' reports: each says where its runs first differed, naming
// the lock the goroutine took (the object, not only the code), and Run
// and Sweep name two bundles, of runs that played differently, whose
// step logs differ there. Fails if a report lacks the first difference
// or the object, Sweep logs nothing, the bundles are missing, or their
// step logs agree; against vacuity, if no seed is found nondeterministic.
func TestNondeterminismLocated(t *testing.T) {
	dir := t.TempDir()
	old := flag.Lookup("dst.bundle").Value.String()
	flag.Set("dst.bundle", dir)
	defer flag.Set("dst.bundle", old)
	opts := dsttest.InProcessForTest(dsttest.Options{Seeds: 6, KeepGoing: true, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond})
	located := regexp.MustCompile(`first difference at step \d+, in the object it waited at .*\n.*run A .*\(on dst\.Mutex#\d+\)\n.*run B .*\(on dst\.Mutex#\d+\)`)
	diff := regexp.MustCompile(`dst diff (\S+) (\S+)`)

	rec := &namedRecorder{recorder{TB: t}}
	dsttest.Run(rec, opts, counterSetup)
	var divs []string
	for _, e := range rec.errs {
		if strings.Contains(e, "is nondeterministic") {
			divs = append(divs, e)
		}
	}
	if len(divs) == 0 {
		t.Fatalf("no seed of 6 found nondeterministic: the test proves nothing\n%s", strings.Join(rec.errs, "\n"))
	}
	for _, d := range divs {
		if !located.MatchString(d) {
			t.Errorf("Run's report doesn't name the lock where the runs first differed:\n%s", d)
		}
		m := diff.FindStringSubmatch(d)
		if m == nil {
			t.Errorf("Run's report names no bundles of the two runs:\n%s", d)
			continue
		}
		a, err1 := bundle.Read(m[1])
		b, err2 := bundle.Read(m[2])
		if err1 != nil || err2 != nil {
			t.Errorf("the runs' bundles: %v, %v", err1, err2)
			continue
		}
		if text, same := bundle.FirstDifference(a.Steps, b.Steps); same || !strings.Contains(text, "dst.Mutex#") {
			t.Errorf("the two bundles' steps don't differ at a lock: same %v\n%s", same, text)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(m[1]), "run1")); err == nil {
			t.Errorf("the reruns' other bundles were left in %s", filepath.Dir(m[1]))
		}
	}

	srec := &namedRecorder{recorder{TB: t}}
	rep := dsttest.Sweep(srec, opts, counterSetup)
	if len(rep.Nondeterministic) == 0 {
		t.Fatal("Sweep found no seed nondeterministic")
	}
	logged := strings.Join(srec.logs, "\n")
	for _, d := range rep.Nondeterministic {
		if !strings.Contains(logged, d.String()) || !located.MatchString(d.String()) {
			t.Errorf("Sweep doesn't log where seed %d's runs differed, as Run does:\n%s", d.Seed, logged)
		}
	}
}

// Verifies: [nondeterminism-located] (a map's order)
// A seed whose outcome is a map's iteration order is reported
// nondeterministic. Where its runs differed is located when two pinpoint
// reruns play differently, which a map's order doesn't promise (in one
// process it usually repeats), so this test asserts only the report, not
// the location; TestNondeterminismLocated proves the location.
// Fails if map-order nondeterminism isn't reported.
func TestNondeterminismMapOrder(t *testing.T) {
	opts := dsttest.InProcessForTest(dsttest.Options{Seeds: 6, DeterminismChecks: 6, KeepGoing: true, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond})
	rec := &namedRecorder{recorder{TB: t}}
	rep := dsttest.Sweep(rec, opts, mapOrderSetup)
	if len(rep.Nondeterministic) == 0 {
		t.Fatalf("no seed of 6 found nondeterministic: the test proves nothing\n%s", strings.Join(rec.logs, "\n"))
	}
}
