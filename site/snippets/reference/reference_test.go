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
		Seeds:             100,                        // seeds to run (10 with -short)
		FirstSeed:         1,                          // the first seed
		Faults:            dsttest.AllFaults,          // the faults enabled; default none
		FaultPhase:        10 * time.Second,           // simulated time with faults
		RecoveryPhase:     10 * time.Second,           // then without
		MaxSteps:          10_000_000,                 // per run
		DeterminismChecks: 5,                          // first seeds run twice; -1 for none
		Parallel:          0,                          // default GOMAXPROCS
		KeepGoing:         false,                      // report every failing seed
		StrictEscapes:     false,                      // fail on a goroutine blocked outside the World (-dst.strict)
		Clock:             dsttest.ClockOptions{},     // host clock offsets and drift
		Points:            map[string]dsttest.Point{}, // fault-point overrides by name prefix
		Features:          map[string]bool{},          // pin workload features; "*" for all
		Explore:           0,                          // guided runs instead of a sweep
		// ExploreFresh, ExploreBudget, ExploreRootBudget, ExploreStrike,
		// ExploreBatch, ExploreBy: see Finding rare bugs
	}
	// #endregion options
}

func checks(h *dsttest.Harness, c int) {
	// #region checks
	h.Always("one leader per term", func() error { return nil })          // after every scheduling step
	h.Final("replicas converge", func(w *dst.World) error { return nil }) // once, at the end
	h.Failf("client %d read a stale value", c)                            // inline, from anywhere
	h.Sometimes("leader changed")                                         // coverage: counted per seed...
	h.Expect("leader changed")                                            // ...and required across the sweep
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
	now := h.World().Now()
	quiet := h.Timeline().Without(dsttest.Slow).Quiet(time.Time{}, now, "db1", "db2", "db3")
	// #endregion quiet
	_ = quiet
}

var _ = bounded
