// Package why is the search behind dst why: when a failing seed's failure
// became certain. It is pure: it picks the steps to fork at and reads the
// curve they give; dsttest runs the forks (-dst.why) and cmd/dst shows
// the answer. Its request and answer are the JSON the two exchange.
//
// p(N) is the share of K futures forked at step N (the seed's run up to
// N, then fresh randomness from N on: the path ROOT/@N:r) that fail the
// same way as the seed. The search:
//
//  1. a grid: step 0 (only the root seed's configuration kept), j*F/G
//     for j = 1..G-1, and F-1 (F the failing step);
//  2. the rise: from the last point with p < 0.5 (or, if none is, below
//     0.9) to the first point after it with p >= 0.9;
//  3. inside the rise, the gap between measured neighbours with the
//     largest jump (the later on a tie) is halved, until it spans at
//     most Window steps or Budget batches are spent. That gap is the
//     window.
//
// The verdict: "certain from the start" when p(0) >= 0.9 (almost every
// future forked at step 0, this seed's configuration with fresh
// randomness, fails this way: no single moment decides it); "never
// certain" when no point reaches 0.9 (the failing step's own draws
// decide it); "not stable across futures" when a point reached 0.9 but the
// curve ends below it, or when the window's jump starts at the bottom of a
// fall (it would be the recovery from the fall); else "certain after the
// window". A fall of DipDelta or more of a later step's share below an
// earlier one's is recorded in Unstable whatever the verdict.
//
// Verified:
//   - [why-grid] Grid is step 0, G-1 evenly spaced steps and F-1,
//     ascending, without repeats, all inside the run.
//   - [why-finds-the-jump] On a curve with one jump from below 0.5 to 1
//     between two steps, Search ends with the window around the jump,
//     at most Window steps wide, within the budget; with two jumps, it
//     takes the larger.
//   - [why-verdicts] p(0) >= 0.9 is "certain from the start" (no
//     bisection), a curve that never reaches 0.9 "never certain", and a
//     rise from 0.5..0.9 with nothing below 0.5 starts at the last point
//     below 0.9.
//   - [why-not-stable] A curve whose later step has a share at least
//     DipDelta below an earlier one's records the fall (Unstable), is
//     "not stable across futures" with no window when the window's jump
//     only recovers from a fall or the curve ends below a step that
//     reached 0.9 (never "never certain" then), and names no window at a
//     dip; a window whose own jump is under JumpMin is marked weak. A
//     failure that fails in every future at every measured step is
//     Scripted.
//   - [why-dips] A fall between measured neighbours of at least
//     DipDelta is reported as a dip, with its two steps.
//
// Part 2, what single change avoids it (changes.go):
//
// Verified:
//   - [why-changes-range] The changes are tried in the rise (from its
//     last low point to its first certain one, as part 1 found it), not
//     only its largest jump; under PCT, from the rise on to the failing
//     step (a fork keeps the priorities drawn at each goroutine's start,
//     so the curve rises there and the order plays out later); for a
//     "never certain" failure in the last Window steps before it; for
//     "certain from the start", nowhere.
//   - [why-changes-order] Drops come first, in step order; then swaps,
//     gap by gap of the measured curve inside the range, the largest
//     rise first (gaps with an unmeasured end after, the later first),
//     each gap's steps from its last; at most the budget.
//   - [why-luck-check] A change that passes "avoids it" only if at most
//     a quarter of the futures forked right after it fail the same way
//     and at least DipDelta of them fewer than of as many forked without
//     it (Baseline), on K futures and again on 2K (dst why confirms each
//     with K more); any other pass is "passes on this path only". The
//     verdict is "avoids it" if one does, else "passes on this path
//     only" if one passes, else "needs more than one change".
package why

import (
	"slices"
)

// Thresholds of the rise.
const (
	Low      = 0.5   // the rise starts below this
	High     = 0.9   // and ends at or above this
	JumpMin  = 0.25  // a gap in the rise with a jump this large is shown
	DipDelta = 0.375 // a fall this large is a dip (6 of 16)
)

// Request is what dst why asks the test binary (-dst.why=FILE).
type Request struct {
	Path     string `json:"path"`      // the failing seed's path
	K        int    `json:"k"`         // futures per point
	Grid     int    `json:"grid"`      // grid points (G)
	Window   uint64 `json:"window"`    // bisect down to this many steps
	Budget   int    `json:"budget"`    // bisection batches at most
	WhenOnly bool   `json:"when_only"` // only when: no "what it needs", no single changes
	Needs    int    `json:"needs"`     // runs "what it needs" may make
	Same     string `json:"same"`      // "" (check, else Signature) or "sig"
	Out      string `json:"out"`       // the answer's file
	// WallNS is the wall-clock budget in nanoseconds (0: none): the search
	// starts no run after it, and says which parts it finished.
	WallNS int64 `json:"wall_ns,omitempty"`
	// Trials is how many single changes part 2 may try (0: DefaultTrials);
	// NoChanges skips part 2.
	Trials    int  `json:"trials"`
	NoChanges bool `json:"no_changes"`
}

// Other is a failure of another kind, by its Signature, and how many
// futures failed so.
type Other struct {
	Sig   string `json:"sig"`
	Count int    `json:"count"`
}

// Point is p at one step: of K futures, Same failed the seed's way, Pass
// passed, and the rest failed another way (Others, by Signature).
type Point struct {
	Step   uint64  `json:"step"`
	K      int     `json:"k"`
	Same   int     `json:"same"`
	Pass   int     `json:"pass"`
	Others []Other `json:"others,omitempty"`
}

// P is the share of futures that failed the same way.
func (p Point) P() float64 {
	if p.K == 0 {
		return 0
	}
	return float64(p.Same) / float64(p.K)
}

// Gap is two measured neighbours.
type Gap struct {
	From  uint64  `json:"from"`
	To    uint64  `json:"to"`
	PFrom float64 `json:"p_from"`
	PTo   float64 `json:"p_to"`
}

// Verdict names the answer.
const (
	CertainAfter     = "certain after the window"
	CertainFromStart = "certain from the start"
	NeverCertain     = "never certain"
	// NotStable: the curve rises after a fall (a window would be the
	// recovery from a dip, not what decided the failure), so no window is
	// named.
	NotStable = "not stable across futures"
)

// Curve is the search's state and answer.
type Curve struct {
	F      uint64  `json:"fail_step"`
	Points []Point `json:"points"` // ascending by step
	// Verdict and, for CertainAfter, the rise (from its last low point to
	// its first certain one), the window (its largest jump), and the
	// jumps of at least JumpMin inside it.
	Verdict string `json:"verdict"`
	Rise    *Gap   `json:"rise,omitempty"`
	Window  *Gap   `json:"window,omitempty"`
	Jumps   []Gap  `json:"jumps,omitempty"`
	Dips    []Gap  `json:"dips,omitempty"`
	// Unstable is the largest fall of a later step's share below an
	// earlier one's, at least DipDelta (the failure isn't stable across
	// futures), if any: From is the earlier step, To the later.
	Unstable *Gap `json:"unstable,omitempty"`
	// WeakWindow: the window's own jump is smaller than JumpMin, a
	// gradual or noisy rise.
	WeakWindow bool `json:"weak_window,omitempty"`
}

// largestFall is the biggest drop of a point's share below an earlier
// point's, if it is at least DipDelta and the earlier share was at least
// Low (a failure that was rare and got rarer decided nothing).
func (c *Curve) largestFall() *Gap {
	var best *Gap
	peak := 0
	for i := 1; i < len(c.Points); i++ {
		if d := c.Points[peak].P() - c.Points[i].P(); c.Points[peak].P() >= Low && d >= DipDelta && (best == nil || d > best.PFrom-best.PTo) {
			g := gap(c.Points[peak], c.Points[i])
			best = &g
		}
		if c.Points[i].P() > c.Points[peak].P() {
			peak = i
		}
	}
	return best
}

// Grid is the first batch's steps for a run failing at step f: 0, then
// g-1 evenly spaced, then f-1 ([why-grid]).
func Grid(f uint64, g int) []uint64 {
	out := []uint64{0}
	for j := 1; j < g; j++ {
		out = append(out, uint64(j)*f/uint64(g))
	}
	if f > 0 {
		out = append(out, f-1)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Add records measured points, keeping Points ascending (a step measured
// again replaces its point).
func (c *Curve) Add(ps ...Point) {
	for _, p := range ps {
		i, found := slices.BinarySearchFunc(c.Points, p.Step, func(a Point, s uint64) int {
			switch {
			case a.Step < s:
				return -1
			case a.Step > s:
				return 1
			}
			return 0
		})
		if found {
			c.Points[i] = p
		} else {
			c.Points = slices.Insert(c.Points, i, p)
		}
	}
}

// rise is the indexes of the rise's ends, or ok false.
func (c *Curve) rise() (lo, hi int, ok bool) {
	lo = -1
	for i := len(c.Points) - 1; i >= 0; i-- {
		if c.Points[i].P() < Low {
			lo = i
			break
		}
	}
	if lo < 0 { // nothing below 0.5: from the last point below 0.9
		for i := len(c.Points) - 1; i >= 0; i-- {
			if c.Points[i].P() < High {
				lo = i
				break
			}
		}
	}
	if lo < 0 {
		return 0, 0, false
	}
	for i := lo + 1; i < len(c.Points); i++ {
		if c.Points[i].P() >= High {
			return lo, i, true
		}
	}
	return 0, 0, false
}

func gap(a, b Point) Gap { return Gap{From: a.Step, To: b.Step, PFrom: a.P(), PTo: b.P()} }

// Next is the step to measure next, or done: the verdict and the window
// are then set ([why-finds-the-jump], [why-verdicts]). batches is how
// many bisection batches were made.
func (c *Curve) Next(window uint64, budget, batches int) (step uint64, done bool) {
	c.Verdict, c.Rise, c.Window, c.Jumps, c.Dips, c.Unstable, c.WeakWindow = "", nil, nil, nil, nil, nil, false
	if len(c.Points) == 0 {
		return 0, false
	}
	c.Unstable = c.largestFall()
	for i := 1; i < len(c.Points); i++ {
		if c.Points[i-1].P()-c.Points[i].P() >= DipDelta {
			c.Dips = append(c.Dips, gap(c.Points[i-1], c.Points[i]))
		}
	}
	if c.Points[0].Step == 0 && c.Points[0].P() >= High {
		c.Verdict = CertainFromStart
		return 0, true
	}
	lo, hi, ok := c.rise()
	if !ok {
		// Some step was certain, but the curve ends below it: it fell again,
		// so "never certain" would be false.
		peak := -1
		for i, pt := range c.Points {
			if pt.P() >= High && (peak < 0 || pt.P() > c.Points[peak].P()) {
				peak = i
			}
		}
		if peak < 0 {
			c.Verdict = NeverCertain
			return 0, true
		}
		c.Verdict = NotStable
		if last := c.Points[len(c.Points)-1]; c.Unstable == nil || c.Unstable.To < last.Step {
			f := gap(c.Points[peak], last)
			c.Unstable = &f
		}
		return 0, true
	}
	g := lo
	for i := lo; i < hi; i++ {
		if c.Points[i+1].P()-c.Points[i].P() >= c.Points[g+1].P()-c.Points[g].P() {
			g = i
		}
	}
	a, b := c.Points[g], c.Points[g+1]
	if b.Step-a.Step > window && batches < budget {
		return (a.Step + b.Step) / 2, false
	}
	// A jump that starts at the bottom of a fall is the recovery from it,
	// not what decided the failure: no window is named.
	peak := -1
	for i, pt := range c.Points {
		if pt.Step < a.Step && (peak < 0 || pt.P() > c.Points[peak].P()) {
			peak = i
		}
	}
	if peak >= 0 && c.Points[peak].P() >= Low && c.Points[peak].P()-a.P() >= DipDelta {
		c.Verdict = NotStable
		f := gap(c.Points[peak], a) // the fall the jump recovers from
		c.Unstable = &f
		return 0, true
	}
	c.Verdict = CertainAfter
	c.WeakWindow = b.P()-a.P() < JumpMin
	r := gap(c.Points[lo], c.Points[hi])
	w := gap(a, b)
	c.Rise, c.Window = &r, &w
	for i := lo; i < hi; i++ {
		if c.Points[i+1].P()-c.Points[i].P() >= JumpMin {
			c.Jumps = append(c.Jumps, gap(c.Points[i], c.Points[i+1]))
		}
	}
	return 0, true
}

// ForkSeed is the seed of the i-th future forked at step n: fixed, so a
// why is repeatable, and spread (splitmix64).
func ForkSeed(n uint64, i int) uint64 {
	x := n*1_000_003 + uint64(i) + 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	x ^= x >> 31
	return x%1_000_000_000 + 1
}

// Fault is a numbered fault of the run: a fault event ("event", Path.Drop's
// numbers) or a call fault ("call", Path.DropCalls').
type Fault struct {
	Kind  string `json:"kind"` // "event" or "call"
	N     int    `json:"n"`
	Class string `json:"class"`
	At    int64  `json:"at_ns"` // from the fault phase's start
	// New: the seed's run didn't have it; it took effect in a reduced run.
	New bool `json:"new,omitempty"`
}

// NeedsRounds is how many times "what it needs" looks at a reduced run's
// own faults at most.
const NeedsRounds = 3

// ClassOff is the weaker probe: the run with a per-call class switched
// off (which moves every later draw), and how it ended.
type ClassOff struct {
	Class   string `json:"class"`
	Outcome string `json:"outcome"` // "passes", "fails the same way", "fails another way"
}

// Needs is what the failure needs: the numbered faults no single drop
// could take away (Needed), the path that drops every other one (it still
// fails the same way), and the class probes.
type Needs struct {
	Runs    int     `json:"runs"`
	Path    string  `json:"path"`
	Needed  []Fault `json:"needed"`
	Dropped int     `json:"dropped"` // numbered faults the path drops
	Of      int     `json:"of"`      // numbered faults of the seed's run
	Budget  bool    `json:"budget_spent,omitempty"`
	// Wall: the wall budget ended the search (some of the faults left may
	// not be needed).
	Wall bool `json:"wall_spent,omitempty"`
	// OwnUnchecked: the wall budget ended the search before the reduced
	// run's own faults were looked at, so whether one takes effect is not
	// known.
	OwnUnchecked bool `json:"own_unchecked,omitempty"`
	// Rounds is how many times the search ran (each after adding the faults
	// the previous reduced run had of its own); Unsettled the faults still
	// taking effect in the last reduced run that the search didn't try to
	// drop (empty: settled); Unreplayed that the reduced path didn't fail
	// the same way when replayed.
	Rounds     int     `json:"rounds,omitempty"`
	Unsettled  []Fault `json:"unsettled,omitempty"`
	Unreplayed bool    `json:"unreplayed,omitempty"`
	// Points is how many times fault points (dst.Inject, Buggify, dst.Call's
	// Options.Points) fired in the seed's run, and PointNames which: they
	// are not numbered, so the search can't drop them.
	Points     int        `json:"points,omitempty"`
	PointNames []string   `json:"point_names,omitempty"`
	Classes    []ClassOff `json:"classes,omitempty"`
}

// Section is a part of the answer ("when", "needs", "changes") and whether
// the search finished it; Note says what it did when it didn't, and Limit
// which limit stopped it: "wall" (-wall) or "needs" (-needs, the run
// budget of "what it needs").
type Section struct {
	Name     string `json:"name"`
	Complete bool   `json:"complete"`
	Note     string `json:"note,omitempty"`
	Limit    string `json:"limit,omitempty"`
}

// Answer is the test binary's answer to a Request.
type Answer struct {
	Path      string   `json:"path"`
	Kind      string   `json:"kind"`
	Check     string   `json:"check,omitempty"`
	Signature string   `json:"signature"`
	Message   string   `json:"message"`
	Key       string   `json:"key"` // "check" or "signature": what "the same way" compared
	Faults    []Fault  `json:"faults"`
	Curve     Curve    `json:"curve"`
	Needs     *Needs   `json:"needs,omitempty"`
	Changes   *Changes `json:"changes,omitempty"` // part 2: what single change avoids it
	Runs      int      `json:"runs"`
	WallNS    int64    `json:"wall_ns"`
	Workers   int      `json:"workers,omitempty"`
	// WallBudgetNS is the wall budget the search ran under, and Sections
	// which of its parts finished.
	WallBudgetNS int64     `json:"wall_budget_ns,omitempty"`
	Sections     []Section `json:"sections,omitempty"`
	Error        string    `json:"error,omitempty"`  // the seed doesn't fail, or a run broke
	Passes       bool      `json:"passes,omitempty"` // the seed passes: Error says so
}
