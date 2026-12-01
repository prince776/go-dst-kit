package dsttest_test

import (
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
)

// Verifies: [intervals-covered]
// Fails if: h.Now differs from the test machine's clock (the timeline's)
// at some moment, or reads a host's skewed clock; Covered miscounts a
// window (outside, clipped, overlapping, still lasting, nested); or
// Overlaps misses or invents a meeting.
func TestIntervalsCovered(t *testing.T) {
	var bad []string
	skewed := false
	r := dsttest.RunSeed(3, dsttest.Options{Faults: fault.Mix{}, FaultPhase: 300 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}, func(h *dsttest.Harness) {
		a := h.Host("a", func(w *dst.World) {
			for {
				w.Sleep(7 * time.Millisecond)
			}
		})
		h.Go(func(w *dst.World) {
			for i := 0; i < 20; i++ {
				w.Sleep(13 * time.Millisecond)
				if !h.Now().Equal(w.Now()) {
					bad = append(bad, h.Now().String()+" != "+w.Now().String())
				}
				if !a.World().Now().Equal(h.Now()) {
					skewed = true // the host's own clock: the reason h.Now exists
				}
			}
		})
	}, nil)
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if len(bad) > 0 {
		t.Fatalf("h.Now isn't the test machine's clock: %v", bad)
	}
	if !skewed {
		t.Log("seed 3's host clock happened to read true time (no skew drawn)")
	}
	base := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(s float64) time.Time { return base.Add(time.Duration(s * float64(time.Second))) }
	iv := func(a, b float64) dsttest.Interval {
		if b < 0 {
			return dsttest.Interval{From: at(a)}
		}
		return dsttest.Interval{From: at(a), To: at(b)}
	}
	for _, c := range []struct {
		name     string
		ivs      dsttest.Intervals
		from, to float64
		covered  float64
		overlaps bool
	}{
		{"outside", dsttest.Intervals{iv(0, 1), iv(11, 12)}, 2, 10, 0, false},
		{"clipped", dsttest.Intervals{iv(0, 3), iv(9, 20)}, 2, 10, 2, true},
		{"overlapping once", dsttest.Intervals{iv(3, 6), iv(4, 8)}, 0, 10, 5, true},
		{"still lasting", dsttest.Intervals{iv(7, -1)}, 0, 10, 3, true},
		{"nested", dsttest.Intervals{iv(2, 9), iv(3, 4)}, 0, 10, 7, true},
		{"touching the end", dsttest.Intervals{iv(10, 11)}, 2, 10, 0, true},
		{"none", nil, 0, 10, 0, false},
	} {
		if got := c.ivs.Covered(at(c.from), at(c.to)); got != time.Duration(c.covered*float64(time.Second)) {
			t.Errorf("%s: Covered %v, want %vs", c.name, got, c.covered)
		}
		if got := c.ivs.Overlaps(at(c.from), at(c.to)); got != c.overlaps {
			t.Errorf("%s: Overlaps %v, want %v", c.name, got, c.overlaps)
		}
	}
}
