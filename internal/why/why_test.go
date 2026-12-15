package why

import (
	"slices"
	"testing"
)

// search runs Curve's search against p(step), K=16: the grid, then Next
// until done; it returns the curve and the bisection batches made.
func search(f uint64, p func(uint64) float64, window uint64, budget int) (Curve, int) {
	c := Curve{F: f}
	pt := func(s uint64) Point { return Point{Step: s, K: 16, Same: int(p(s)*16 + 0.5)} }
	for _, s := range Grid(f, 16) {
		c.Add(pt(s))
	}
	n := 0
	for {
		s, done := c.Next(window, budget, n)
		if done {
			return c, n
		}
		c.Add(pt(s))
		n++
	}
}

// Verifies: [why-grid]
// Fails if: the grid misses step 0 or F-1, isn't ascending, repeats a
// step, has a step outside the run, or has the wrong count.
func TestGrid(t *testing.T) {
	for _, c := range []struct {
		f    uint64
		g    int
		want int
	}{{23122, 16, 17}, {10, 16, 10}, {1, 16, 1}, {2, 4, 2}, {1000, 4, 5}} {
		g := Grid(c.f, c.g)
		if len(g) != c.want || g[0] != 0 || g[len(g)-1] != c.f-1 || !slices.IsSorted(g) || len(slices.Compact(slices.Clone(g))) != len(g) {
			t.Errorf("Grid(%d, %d) = %v", c.f, c.g, g)
		}
		for _, s := range g {
			if s >= c.f {
				t.Errorf("Grid(%d, %d) has %d", c.f, c.g, s)
			}
		}
	}
}

// Verifies: [why-finds-the-jump]
// Fails if: a curve that jumps from 0.1 to 1 at a step J (anywhere in the
// run) doesn't end with a window (a, b] holding J, at most Window wide,
// within the budget; or, with a jump 0 -> 0.5 at J1 and 0.5 -> 1 at J2,
// the window isn't around the larger one, or both aren't listed as jumps.
func TestFindsTheJump(t *testing.T) {
	for _, j := range []uint64{1, 777, 18211, 23121} {
		c, n := search(23122, func(s uint64) float64 {
			if s >= j {
				return 1
			}
			return 0.1
		}, 32, 12)
		w := c.Window
		if c.Verdict != CertainAfter || w == nil || !(w.From < j && j <= w.To) || w.To-w.From > 32 || n > 12 {
			t.Errorf("jump at %d: verdict %q window %+v after %d batches", j, c.Verdict, w, n)
		}
	}
	// A rise in two jumps: 0 -> 0.625 at 5000 (the larger), 0.625 -> 1 at
	// 9000.
	c, _ := search(20000, func(s uint64) float64 {
		switch {
		case s >= 9000:
			return 1
		case s >= 5000:
			return 0.625
		}
		return 0
	}, 32, 30)
	if w := c.Window; w == nil || !(w.From < 5000 && 5000 <= w.To) {
		t.Errorf("two jumps: window %+v, want around 5000", w)
	}
	if len(c.Jumps) != 2 {
		t.Errorf("two jumps: %+v", c.Jumps)
	}
	// A budget of 0: the window is a grid gap, still around the jump.
	c, n := search(23122, func(s uint64) float64 { return map[bool]float64{true: 1, false: 0}[s >= 18211] }, 32, 0)
	if w := c.Window; n != 0 || w == nil || !(w.From < 18211 && 18211 <= w.To) {
		t.Errorf("budget 0: %d batches, window %+v", n, w)
	}
}

// Verifies: [why-verdicts]
// Fails if: p(0) >= 0.9 isn't "certain from the start" or bisects; a
// curve that never reaches 0.9 isn't "never certain"; a curve between
// 0.5 and 0.9 that rises to 1 doesn't start its rise at its last point
// below 0.9.
func TestVerdicts(t *testing.T) {
	c, n := search(10000, func(s uint64) float64 {
		if s > 7000 && s < 8000 {
			return 0.5
		}
		return 1
	}, 32, 12)
	if c.Verdict != CertainFromStart || n != 0 || c.Window != nil {
		t.Errorf("p(0)=1: %q after %d batches, window %+v", c.Verdict, n, c.Window)
	}
	c, _ = search(10000, func(s uint64) float64 { return 0.0625 }, 32, 12)
	if c.Verdict != NeverCertain || c.Window != nil {
		t.Errorf("never above 0.9: %q", c.Verdict)
	}
	c, _ = search(10000, func(s uint64) float64 {
		if s >= 6000 {
			return 1
		}
		return 0.75
	}, 32, 12)
	if c.Verdict != CertainAfter || c.Rise == nil || c.Rise.PFrom != 0.75 || !(c.Window.From < 6000 && 6000 <= c.Window.To) {
		t.Errorf("0.75 -> 1: %q rise %+v window %+v", c.Verdict, c.Rise, c.Window)
	}
}

// Verifies: [why-dips]
// Fails if: a fall of 6 of 16 or more between neighbours isn't a dip, or a
// smaller one is.
func TestDips(t *testing.T) {
	c, _ := search(16000, func(s uint64) float64 {
		switch {
		case s >= 15000:
			return 1
		case s >= 8000 && s < 9000:
			return 0 // 0.5 -> 0: a dip
		case s >= 3000 && s < 4000:
			return 0.375 // 0.5 -> 0.375: not one
		}
		return 0.5
	}, 32, 12)
	if len(c.Dips) != 1 || c.Dips[0].From != 7000 || c.Dips[0].To != 8000 {
		t.Errorf("dips %+v", c.Dips)
	}
}

// Verifies: [why-not-stable]
// Fails if: a curve at 14 of 16 from the start that falls to 6 of 16 and
// then rises to 16 of 16 gets a window at the rise (it is the recovery
// from the fall) or isn't "not stable across futures" with the fall
// recorded; a curve that rises once, then falls later, loses its window or
// doesn't record the later fall; "certain from the start" is claimed for
// 14 of 16 (below 0.9), or isn't for 15 of 16; a curve that is 16 of 16
// from the start and falls later isn't flagged; or (negative) a curve that
// only rises, or has a small wobble, is flagged.
func TestNotStable(t *testing.T) {
	// A9: 14/16 at the start, a dip to 6/16 over 4000-9000, certain after 12000.
	c, _ := search(20000, func(s uint64) float64 {
		switch {
		case s >= 12000:
			return 1
		case s >= 4000 && s < 9000:
			return 0.375
		}
		return 0.875
	}, 32, 12)
	if c.Verdict != NotStable || c.Window != nil || c.Rise != nil || c.Unstable == nil || c.Unstable.PFrom != 0.875 || c.Unstable.PTo > 0.5 {
		t.Errorf("recovery from a fall: %q window %+v unstable %+v", c.Verdict, c.Window, c.Unstable)
	}
	// A rise at 5000, a fall at 12000 (to 0.375, after having been 1): some
	// step was certain, so "never certain" would be false.
	c, _ = search(20000, func(s uint64) float64 {
		switch {
		case s >= 12000:
			return 0.375
		case s >= 5000:
			return 1
		}
		return 0
	}, 32, 12)
	if c.Verdict != NotStable || c.Window != nil || c.Unstable == nil || c.Unstable.PFrom != 1 || c.Unstable.PTo != 0.375 {
		t.Errorf("a later fall: %q window %+v unstable %+v", c.Verdict, c.Window, c.Unstable)
	}
	// A fall after the window: the curve rises, falls, rises again; the window
	// stays, flagged.
	c, _ = search(20000, func(s uint64) float64 {
		switch {
		case s >= 15000:
			return 1
		case s >= 12000:
			return 0.5625
		case s >= 5000:
			return 1
		}
		return 0
	}, 32, 12)
	if c.Verdict != CertainAfter || c.Window == nil || !(c.Window.From < 5000 && 5000 <= c.Window.To) || c.Unstable == nil || c.Unstable.PFrom != 1 {
		t.Errorf("rise, fall, rise: %q window %+v unstable %+v", c.Verdict, c.Window, c.Unstable)
	}
	// The threshold: 14 of 16 is not certain from the start, 15 of 16 is.
	for _, c := range []struct {
		same int
		want string
	}{{14, CertainAfter}, {15, CertainFromStart}, {16, CertainFromStart}} {
		cv, _ := search(10000, func(s uint64) float64 {
			if s >= 6000 {
				return 1
			}
			return float64(c.same) / 16
		}, 32, 12)
		if cv.Verdict != c.want {
			t.Errorf("%d of 16 at the start: %q, want %q", c.same, cv.Verdict, c.want)
		}
	}
	// D10: 16 of 16 at the start, 4 of 16 late.
	c, _ = search(10000, func(s uint64) float64 {
		if s > 7000 {
			return 0.25
		}
		return 1
	}, 32, 12)
	if c.Verdict != CertainFromStart || c.Unstable == nil || c.Unstable.PTo != 0.25 {
		t.Errorf("1 -> 0.25 late: %q unstable %+v", c.Verdict, c.Unstable)
	}
	// Negative: a clean rise and a wobble of 2 of 16 aren't unstable.
	c, _ = search(10000, func(s uint64) float64 {
		switch {
		case s >= 6000:
			return 1
		case s >= 3000 && s < 4000:
			return 0.0625
		}
		return 0.1875
	}, 32, 12)
	if c.Verdict != CertainAfter || c.Unstable != nil || c.Window == nil {
		t.Errorf("a clean rise: %q unstable %+v window %+v", c.Verdict, c.Unstable, c.Window)
	}
}

// Verifies: [why-not-stable]
// Fails if: a rise whose biggest jump is under JumpMin (0.55 -> 0.75 ->
// 0.95 in steps of 0.2) isn't marked a weak window, or a jump of 0.5 is;
// or Scripted is true for a curve that has a future passing, or false when
// every measured step has all futures failing.
func TestWeakWindowAndScripted(t *testing.T) {
	c, _ := search(10000, func(s uint64) float64 {
		switch {
		case s >= 7000:
			return 0.9375
		case s >= 4000:
			return 0.75
		}
		return 0.5625
	}, 32, 12)
	if c.Verdict != CertainAfter || !c.WeakWindow {
		t.Errorf("a gradual rise: %q weak %v window %+v", c.Verdict, c.WeakWindow, c.Window)
	}
	c, _ = search(10000, func(s uint64) float64 { return map[bool]float64{true: 1, false: 0.25}[s >= 6000] }, 32, 12)
	if c.WeakWindow {
		t.Errorf("a jump of 0.75 is weak: %+v", c.Window)
	}
	all, _ := search(10000, func(uint64) float64 { return 1 }, 32, 12)
	if !all.Scripted() {
		t.Error("every future fails at every step, and Scripted is false")
	}
	some, _ := search(10000, func(s uint64) float64 { return map[bool]float64{true: 0.9375, false: 1}[s > 5000] }, 32, 12)
	if some.Scripted() {
		t.Error("some futures pass, and Scripted is true")
	}
}
