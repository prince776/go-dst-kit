package setupstate

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/prince776/go-dst-kit/dsttest"
)

var seen = map[uint64]bool{}

type stats struct{ runs int }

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
	dsttest.Sweep(dsttest.Options{}, func(h *dsttest.Harness) {
		runs++                   // want `the setup writes runs, declared outside it: a sweep runs seeds in worker processes.*h.Note\(key, value\).*dsttest.SumNotes.*\[setup-state\]`
		max = 3                  // want `the setup writes max`
		keys = append(keys, "k") // want `the setup writes keys`
		m["k"] = 1               // want `the setup writes m`
		delete(m, "k")           // want `the setup writes m`
		st.runs++                // want `the setup writes st`
		hits.Add(1)              // want `the setup writes hits`
		atomic.AddInt64(&n64, 1) // want `the setup writes n64`
		cache.Store("k", 1)      // want `the setup writes cache`
		seen[1] = true           // want `the setup writes seen`
		boots++                  // want `the setup writes boots`
		h.Go(func() { runs++ })  // want `the setup writes runs`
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
	_, _, _, _ = runs, max, st, m
}

func namedSetup(h *dsttest.Harness) {
	boots++ // want `the setup writes boots`
	n := 0  // its own: fine
	n++
}
