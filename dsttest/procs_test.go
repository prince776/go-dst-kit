package dsttest

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Verifies: [procs-drawn-per-seed]
// Fails if: a simulated World's GOMAXPROCS or NumCPU isn't its seed's
// draw (Settings), isn't one of 1, 2, 4, 8 (NumCPU at least it), differs
// between machines or between a run and its replay, follows the
// process's own count, misses one of the four values across seeds, or
// isn't in the seed's report.
func TestProcsDrawnPerSeed(t *testing.T) {
	seen := map[int]bool{}
	setup := func(got map[string][2]int) func(h *Harness) {
		return func(h *Harness) {
			for _, name := range []string{"a", "b"} {
				h.Host(name, func(w *dst.World) {
					got[name] = [2]int{w.GOMAXPROCS(), w.NumCPU()}
				})
			}
		}
	}
	opts := Options{Seeds: 1, FaultPhase: time.Second, RecoveryPhase: time.Second}
	for seed := uint64(1); seed <= 40; seed++ {
		got := map[string][2]int{}
		r := RunSeed(seed, opts, setup(got), nil)
		if r.Err != nil {
			t.Fatalf("seed %d: %v", seed, r.Err)
		}
		p, c := r.Settings.GOMAXPROCS, r.Settings.NumCPU
		if (p != 1 && p != 2 && p != 4 && p != 8) || c < p {
			t.Errorf("seed %d drew GOMAXPROCS %d, NumCPU %d", seed, p, c)
		}
		for name, g := range got {
			if g != [2]int{p, c} {
				t.Errorf("seed %d: machine %s reports %v, the seed drew %d/%d", seed, name, g, p, c)
			}
		}
		if !strings.Contains(r.Settings.String(), fmt.Sprintf("GOMAXPROCS %d, NumCPU %d", p, c)) {
			t.Errorf("seed %d: the report lacks the draw: %s", seed, r.Settings)
		}
		again := map[string][2]int{}
		if RunSeed(seed, opts, setup(again), nil); fmt.Sprint(again) != fmt.Sprint(got) {
			t.Errorf("seed %d: replay reports %v, first run %v", seed, again, got)
		}
		seen[p] = true
	}
	if len(seen) != 4 {
		t.Errorf("GOMAXPROCS values across 40 seeds: %v, want all of 1, 2, 4, 8", seen)
	}
	// Whatever the process's own count is: the draws are the same with
	// it at 1 and at 3 (a count no seed draws).
	draws := func() string {
		var all []string
		for seed := uint64(1); seed <= 10; seed++ {
			got := map[string][2]int{}
			r := RunSeed(seed, opts, setup(got), nil)
			all = append(all, fmt.Sprint(r.Settings.GOMAXPROCS, r.Settings.NumCPU, got))
		}
		return strings.Join(all, "; ")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	at1 := draws()
	runtime.GOMAXPROCS(3)
	if at3 := draws(); at3 != at1 {
		t.Errorf("the draws follow the process's own GOMAXPROCS:\n at 1: %s\n at 3: %s", at1, at3)
	}
}
