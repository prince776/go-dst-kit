package dsttest_test

import (
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// Verifies: [kit-frames-arent-sites]
// Fails if: after explorations of a workload under the default faults
// (pairs recorded), a known site is a frame of go-dst-kit's own code
// (dsttest's harness, the injector, a fault), or (negative) the
// workload's own lines weren't sites at all.
func TestKitFramesArentSites(t *testing.T) {
	o := dsttest.InProcessForTest(dsttest.Options{Seeds: 20, FaultPhase: 300 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond,
		DeterminismChecks: -1, KeepGoing: true, Faults: dsttest.DefaultFaults()})
	o.Explore.Runs, o.Explore.By = 20, []string{"pairs"}
	dsttest.Explore(t, o, func(h *dsttest.Harness) {
		h.Host("db", func(w *dst.World) {
			for {
				w.Sleep(time.Millisecond)
			}
		})
		h.Go(func(w *dst.World) {
			var mu dst.Mutex
			for range 50 {
				mu.Lock()
				w.Sleep(time.Millisecond)
				mu.Unlock()
			}
		})
	})
	own := 0
	names, files := sched.KnownSites()
	for i, s := range names {
		if f := files[i]; strings.Contains(f, "_test.go:") && !strings.Contains(s, "TestKitFramesArentSites") {
			continue // another test's program (a kit package's internal test included)
		}
		if strings.Contains(s, "dsttest_test.TestKitFramesArentSites") {
			own++
			continue
		}
		pkg := s
		if i := strings.LastIndexByte(s, ':'); i >= 0 {
			pkg = s[:i]
		}
		kit := strings.HasPrefix(pkg, "github.com/prince776/go-dst-kit/") && !strings.Contains(pkg, "_test.") &&
			!strings.Contains(pkg, "/examples/") && !strings.Contains(pkg, "/internal/worldtest.") && !strings.Contains(pkg, "/device/devicetest.")
		if kit {
			t.Errorf("a site is go-dst-kit's own frame: %s", s)
		}
	}
	if own == 0 {
		t.Fatalf("vacuous: none of the workload's lines was a site (%d sites known)", len(names))
	}
}
