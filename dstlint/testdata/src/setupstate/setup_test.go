package setupstate

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/prince776/go-dst-kit/dsttest"
)

var seen = map[uint64]bool{}

type stats struct{ runs int }

func (s *stats) add() { s.runs++ }

func TestWrites(t *testing.T) {
	runs := 0
	var max int
	var keys []string
	m := map[string]int{}
	var st stats
	var hits atomic.Int64
	var n64 int64
	var cache sync.Map
	limit := 3
	var last *dsttest.Harness
	_ = last // read before the run only
	dsttest.Sweep(dsttest.Options{}, func(h *dsttest.Harness) {
		runs++                   // want `the setup writes runs, declared outside it, and the test reads it after the run: a sweep runs seeds in worker processes.*h.Note\(key, value\).*dsttest.SumNotes.*\[setup-state\]`
		max = 3                  // want `the setup writes max`
		keys = append(keys, "k") // want `the setup writes keys`
		m["k"] = 1               // want `the setup writes m`
		delete(m, "k")           // want `the setup writes m`
		st.runs++                // want `the setup writes st`
		st.add()                 // want `the setup writes st`
		hits.Add(1)              // want `the setup writes hits`
		atomic.AddInt64(&n64, 1) // want `the setup writes n64`
		cache.Store("k", 1)      // want `the setup writes cache`
		seen[1] = true           // want `the setup writes seen`
		boots++                  // want `the setup writes boots`
		h.Go(func() { runs++ })  // want `the setup writes runs`
		last = h                 // never read after the run: fine
		local := 0               // state made inside the setup: fine
		local++
		mine := map[string]int{}
		mine["k"] = 1
		h.Go(func() { local++ })
		_ = limit + len(keys) // reads are fine
		_ = atomic.LoadInt64(&n64)
		_ = hits.Load()
		h.Note("runs", 1)
	})
	dsttest.Run(t, dsttest.Options{}, func(h *dsttest.Harness) {
		runs = 0 // want `the setup writes runs`
	})
	dsttest.Explore(dsttest.Options{}, func(h *dsttest.Harness) {
		runs = 0 // want `the setup writes runs`
	})
	dsttest.NewRunner(dsttest.Options{}).Run(func(h *dsttest.Harness) {
		runs = 0 // want `the setup writes runs`
	})
	dsttest.Sweep(dsttest.Options{}, namedSetup)
	dsttest.RunSeed(1, dsttest.Options{}, func(h *dsttest.Harness) {
		runs = 0 // one seed, in this process: fine
	})
	dsttest.Sweep(dsttest.Options{}, func(h *dsttest.Harness) {
		//dst:ok setup-state: set before the first seed, read only by the setup
		limit = 4
	})
	_, _, _, _, _, _, _ = runs, max, st, m, keys, seen, boots
	_, _, _ = n64, hits.Load(), limit
	cache.Range(func(k, v any) bool { return true })
	runs = 7 // overwritten, not read: doesn't make the writes above count
}

func namedSetup(h *dsttest.Harness) {
	boots++ // want `the setup writes boots`
	n := 0  // its own: fine
	n++
}

// Factories and setups held in variables.
func TestFactories(t *testing.T) {
	calls, other := 0, 0
	setupFor := func(set bool) func(h *dsttest.Harness) {
		return func(h *dsttest.Harness) {
			calls++ // want `the setup writes calls`
		}
	}
	dsttest.Sweep(dsttest.Options{}, setupFor(false))
	s := func(h *dsttest.Harness) {
		other++ // want `the setup writes other`
	}
	dsttest.Sweep(dsttest.Options{}, s)
	dsttest.Sweep(dsttest.Options{}, makeSetup(3))
	_, _ = calls, other
}

var made int

func makeSetup(n int) func(h *dsttest.Harness) {
	count := 0
	return func(h *dsttest.Harness) {
		made += n // want `the setup writes made`
		count++   // the factory's own, never read by the test: fine
	}
}

func TestFactoryReads(t *testing.T) { _ = made }

func TestReadsLater(t *testing.T) {
	deferred, looped, reset, bumped := 0, 0, 0, 0
	defer func() { _ = deferred }()
	for i := 0; i < 2; i++ {
		_ = looped // the next turn reads what the run wrote
		dsttest.Sweep(dsttest.Options{}, func(h *dsttest.Harness) {
			looped++ // want `the setup writes looped`
		})
	}
	dsttest.Sweep(dsttest.Options{}, func(h *dsttest.Harness) {
		deferred++ // want `the setup writes deferred`
		reset++    // only overwritten after the run: fine
		bumped = 5 // only incremented after the run: fine
	})
	reset = 0
	bumped++
}

func TestHook(t *testing.T) {
	dsttest.Sweep(dsttest.Options{}, func(h *dsttest.Harness) {
		hook = 1 // read only by the package's code, in the run: fine
	})
}

// Writes through what the setup hands a helper of the package.
func TestHelpers(t *testing.T) {
	var dead, left, alive int
	var deadEnds sync.Map
	byName := map[string]int{}
	var ptrs []*int
	safe := 0
	dsttest.Sweep(dsttest.Options{}, func(h *dsttest.Harness) {
		bump(&dead)                    // want `the setup writes dead`
		nodeStates(h, &left, &alive)   // want `the setup writes left` `the setup writes alive`
		decoys(&deadEnds)              // want `the setup writes deadEnds`
		fill(byName)                   // want `the setup writes byName`
		outer(&dead)                   // want `the setup writes dead`
		bumpAll(&left, &alive)         // want `the setup writes left` `the setup writes alive`
		rebind(&safe)                  // rebinds its parameter, writes nothing through it: fine
		ptrs = append(ptrs, nil)[:0:0] // want `the setup writes ptrs`
		readOnly(&safe)                // reads only: fine
	})
	_, _, _, _, _, _ = dead, left, alive, byName, ptrs, safe
	deadEnds.Range(func(k, v any) bool { return true })
}

func bump(p *int)                              { *p++ }
func nodeStates(h *dsttest.Harness, l, a *int) { *l, *a = 1, 2 }
func decoys(m *sync.Map)                       { m.Store("k", 1) }
func fill(m map[string]int)                    { m["k"] = 1 }
func outer(p *int)                             { bump(p) }
func bumpAll(ps ...*int)                       { *ps[0]++ }
func rebind(p *int)                            { x := 0; p = &x; _ = p }
func readOnly(p *int) int                      { return *p }

// Writes made by the test's own helper closures the setup calls.
func TestClosures(t *testing.T) {
	var bad []string
	seen, quiet := 0, 0
	note := func(msg string) {
		local := msg + "!"       // the helper's own variable: fine
		bad = append(bad, local) // want `the setup writes bad`
	}
	count := func() { seen++ } // want `the setup writes seen`
	twice := func() { count(); count() }
	unused := func() { quiet++ } // the setup doesn't call it: fine
	dsttest.Sweep(dsttest.Options{}, func(h *dsttest.Harness) {
		inner := func() { note("in") } // a helper of the setup's, calling the test's
		inner()
		twice()
	})
	unused()
	_, _, _ = bad, seen, quiet
}

// Plants runs its sweeps in worker processes too.
func TestPlantsSetup(t *testing.T) {
	reached := 0
	dsttest.Plants(t, dsttest.Options{}, func(h *dsttest.Harness) {
		reached++ // want `the setup writes reached`
	}, nil)
	if reached == 0 {
		dsttest.Plants(t, dsttest.Options{}, setup, nil) // a condition reading no run's result: fine
	}
	if rep := dsttest.Sweep(dsttest.Options{}, setup); rep.Failed() {
		dsttest.Plants(t, dsttest.Options{}, setup, nil) // want `a run inside an if whose condition reads an earlier run's result`
	}
}
