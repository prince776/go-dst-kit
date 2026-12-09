package reference

import (
	"fmt"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

func options() dsttest.Options {
	// #region options
	return dsttest.Options{
		Seeds:             100,                        // seeds to run; unset: 100, and 10 with -short
		FirstSeed:         1,                          // the first seed
		Faults:            dsttest.DefaultFaults(),    // the faults enabled; default none
		FaultPhase:        10 * time.Second,           // simulated time with faults
		RecoveryPhase:     10 * time.Second,           // then without
		MaxSteps:          10_000_000,                 // per run
		StallWarn:         250 * time.Millisecond,     // real time blocked outside the World before a warning
		BusyAfter:         2 * time.Second,            // real time one step may compute before a "busy" warning
		StrictEscapes:     false,                      // fail a run blocked outside the World (-dst.strict)
		DeterminismChecks: 5,                          // first seeds run twice, the second in another process; -1 for none
		FreshPools:        false,                      // empty process-wide pools before each seed: two GCs (-dst.freshpools)
		Parallel:          0,                          // worker processes; default GOMAXPROCS, capped by memory (a quarter of it at 512 MiB each)
		KeepGoing:         false,                      // report every failing seed
		Clock:             dsttest.ClockOptions{},     // host clock offsets and drift
		Points:            map[string]dsttest.Point{}, // fault-point overrides by name prefix
		Features:          map[string]bool{},          // pin workload features; "*" for all
		Explore:           dsttest.ExploreOptions{},   // Runs: guided runs instead of a sweep; By, and tuning: see Finding rare bugs
		Corpus:            "",                         // saved failing paths; default testdata/dst
		Start:             time.Time{},                // pin the clocks' start; default drawn per seed
		Network:           nil,                        // the run's network; default DefaultNetwork
	}
	// #endregion options
}

func checks(h *dsttest.Harness, c int) {
	// #region checks
	h.Always("one leader per term", func() error { return nil })          // after every scheduling step
	h.Final("replicas converge", func(w *dst.World) error { return nil }) // once, at the end
	h.Failf("client %d read a stale value", c)                            // inline, from anywhere
	changed := h.Sometimes("leader changed")                              // in setup: required across the sweep...
	changed()                                                             // ...and marked where it happens, counted per seed
	// #endregion checks
}

func waiting(t *testing.T, m *dsttest.Host) {
	// #region waiting
	for _, g := range m.Waiting() {
		t.Log(g) // "raft.(*Raft).runLeader.func3: select", "replicate: dial n0:7000", ...
	}
	// #endregion waiting
}

func TestCompiles(t *testing.T) { _, _, _ = options, checks, waiting; _ = fmt.Sprint }

func bounded(h *dsttest.Harness, db1, db2, db3 *dsttest.Host) {
	// #region quiet
	// A leader within 2s of the cluster being quiet: no host down, paused or
	// slow, no link between them cut, slow or lossy.
	for _, q := range h.Quiet(db1, db2, db3) {
		_ = q // check the leader appeared by q.From + 2s, if q lasted that long
	}
	// Or allow for some of it: ignore slowness, count everything else.
	now := h.Now() // true time: a host's World clock is skewed
	quiet := h.Timeline().Without(dsttest.Slow).Quiet(time.Time{}, now, "db1", "db2", "db3")
	// #endregion quiet
	_ = quiet
}

func covered(h *dsttest.Harness, m *dsttest.Host, bound time.Duration, op func()) error {
	// #region covered
	start := h.Now()
	op()
	// How long m was paused or its disk stalled during the operation,
	// overlaps counted once: the bound allows for that much.
	held := m.Timeline().Of(dsttest.Paused, dsttest.Stalled).Intervals().Covered(start, h.Now())
	if took := h.Now().Sub(start) - held; took > bound {
		return fmt.Errorf("took %v beyond the faults, bound %v", took, bound)
	}
	// #endregion covered
	return nil
}

var _ = covered

var _ = bounded
