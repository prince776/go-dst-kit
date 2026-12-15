package why

// Part 2 of dst why: what single change avoids the failure. Inside the
// steps where it became certain, each single change is tried with every
// other random draw kept: a swap (another goroutine that could take a
// step takes it, the path's @S="G") or a drop (a numbered fault that
// fired there left out, ~N or ~cN). A change after which the seed passes
// is then checked against luck: K futures forked right after it, against
// K forked at the same step without it. Part 1 shows that what happens
// after a step is largely luck, so a pass on this one path may be a
// reshuffle that landed elsewhere; only a change after which the futures
// mostly pass, where without it they mostly fail, "avoids it". The laws
// are in the package's doc.

import (
	"cmp"
	"math"
	"slices"
)

// DefaultTrials is how many single changes part 2 tries at most.
const DefaultTrials = 64

// Change kinds, outcomes and labels.
const (
	Swap = "swap" // another goroutine takes the step
	Drop = "drop" // a numbered fault is left out

	Passes     = "passes"
	SameWay    = "fails the same way"
	AnotherWay = "fails another way"
	Broken     = "error" // the trial's path couldn't run (a swap that couldn't apply: a kit bug)

	AvoidsIt     = "avoids it"
	ThisPathOnly = "passes on this path only"
	NeedsMore    = "needs more than one change"
	Unsettled    = "not settled: stopped at the wall budget"
	NotSearched  = "certain from the start: no single moment to change"
	// Scripted: every future fails from step 0; Unstable: the curve has no
	// window to search.
	NotSearchedScripted = "every future fails from step 0: the failure doesn't depend on scheduling or faults; look at the setup and the code"
	NotSearchedUnstable = "the curve is not stable across futures, so there is no window to search"
)

// Change is one single change part 2 tried.
type Change struct {
	Kind string `json:"kind"` // Swap or Drop
	Step uint64 `json:"step"` // the swap's step; the step the fault fired in
	// A swap: Goroutine takes the step instead of Instead; each resumes
	// at its At.
	Goroutine   string `json:"goroutine,omitempty"`
	GoroutineAt string `json:"goroutine_at,omitempty"`
	Instead     string `json:"instead,omitempty"`
	InsteadAt   string `json:"instead_at,omitempty"`
	// A drop: the fault.
	Fault *Fault `json:"fault,omitempty"`
	// Path is the seed's path with the change: it replays the trial.
	Path    string `json:"path"`
	Outcome string `json:"outcome"`
	// Signature is a failure's other than the seed's (AnotherWay), or the
	// error (Broken).
	Signature string `json:"signature,omitempty"`
	// For a change that passes: of K futures forked at Step, After failed
	// the same way with the change; of K forked at Baseline without it,
	// Without; and its Label.
	K       int    `json:"k,omitempty"`
	After   int    `json:"after"`
	Without int    `json:"without"`
	Label   string `json:"label,omitempty"`
	// Unconfirmed: Label is AvoidsIt from the first K futures, and the
	// wall budget ended the search before the K more that confirm it.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
}

// Changes is part 2's answer.
type Changes struct {
	// The range searched, steps (From, To], and why there: "rise" or
	// "last steps"; none for certain from the start.
	From  uint64 `json:"from"`
	To    uint64 `json:"to"`
	Range string `json:"range,omitempty"`
	// InRange single changes were in the range, Tried of them tried
	// (the budget cuts the rest).
	InRange int      `json:"in_range"`
	Tried   int      `json:"tried"`
	Budget  int      `json:"budget"`
	Changes []Change `json:"changes"` // every one tried, in the order tried
	Verdict string   `json:"verdict"`
	Runs    int      `json:"runs"`
	WallNS  int64    `json:"wall_ns"`
	Error   string   `json:"error,omitempty"` // the seed's run couldn't be recorded again
	// Wall: the wall budget ended the search before every change was tried
	// or checked against luck.
	Wall bool `json:"wall_spent,omitempty"`
}

// Scripted reports whether every future forked at every measured step
// failed the same way: the failure doesn't depend on scheduling or faults.
func (c Curve) Scripted() bool {
	for _, p := range c.Points {
		if p.Same != p.K {
			return false
		}
	}
	return len(c.Points) > 0
}

// ChangeRange is where part 2 looks, (from, to], for a curve whose
// search is done ([why-changes-range]): the rise; for a failure never
// certain, the last window steps before the failing step f; ok false
// for one certain from the start. Under PCT (pct) the rise goes on to
// the failing step: a fork keeps every goroutine's priority, drawn when
// it was started, so an order the priorities decide is certain from the
// start of those goroutines, and the step where it plays out is later.
func ChangeRange(c Curve, window uint64, pct bool) (from, to uint64, how string, ok bool) {
	switch {
	case c.Verdict == CertainAfter && c.Rise != nil && pct:
		return c.Rise.From, c.F, "rise, then on to the failure (PCT)", true
	case c.Verdict == CertainAfter && c.Rise != nil:
		return c.Rise.From, c.Rise.To, "rise", true
	case c.Verdict == NeverCertain && c.F > 0:
		if c.F > window {
			from = c.F - window
		}
		return from, c.F, "last steps", true
	}
	return 0, 0, "", false
}

// Candidate is a change to try: its kind and step, and the caller's
// index for it.
type Candidate struct {
	Kind  string
	Step  uint64
	Index int
}

// Order is the candidates in the order to try them, at most budget
// ([why-changes-order]): drops by step, then swaps by the gaps between
// c's points that bound (from, to] or lie inside it, the largest rise
// first (a gap with an unmeasured end after every measured one, the
// later first), each gap's steps from its last.
func Order(cands []Candidate, c Curve, from, to uint64, budget int) []Candidate {
	type gp struct {
		from, to uint64
		rise     float64
		measured bool
	}
	ends := []Point{{Step: from, Same: -1}}
	for _, p := range c.Points {
		switch {
		case p.Step == from:
			ends[0] = p
		case p.Step > from && p.Step <= to:
			ends = append(ends, p)
		}
	}
	if ends[len(ends)-1].Step < to {
		ends = append(ends, Point{Step: to, Same: -1})
	}
	var gaps []gp
	for i := 1; i < len(ends); i++ {
		a, b := ends[i-1], ends[i]
		gaps = append(gaps, gp{a.Step, b.Step, b.P() - a.P(), a.Same >= 0 && b.Same >= 0})
	}
	slices.SortStableFunc(gaps, func(a, b gp) int {
		switch {
		case a.measured && b.measured:
			return cmp.Compare(b.rise, a.rise)
		case a.measured != b.measured:
			if a.measured {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.to, a.to)
	})
	rank := func(s uint64) (int, uint64) {
		for i, g := range gaps {
			if s > g.from && s <= g.to {
				return i, g.to - s
			}
		}
		return len(gaps), math.MaxUint64 - s
	}
	out := slices.Clone(cands)
	slices.SortStableFunc(out, func(a, b Candidate) int {
		if (a.Kind == Drop) != (b.Kind == Drop) {
			if a.Kind == Drop {
				return -1
			}
			return 1
		}
		if a.Kind == Drop {
			return cmp.Compare(a.Step, b.Step)
		}
		ga, da := rank(a.Step)
		gb, db := rank(b.Step)
		return cmp.Or(cmp.Compare(ga, gb), cmp.Compare(da, db))
	})
	if budget > 0 && len(out) > budget {
		out = out[:budget]
	}
	return out
}

// Baseline is the step the futures "without the change" fork at: for a
// swap at step s, s-1, so step s's pick is redrawn (how likely the
// failure was before the choice the swap changes); for a drop, the step
// the fault fired in (the run as it was, the fault included, then fresh
// randomness). The futures "with the change" fork at the change's step.
func Baseline(c Change) uint64 {
	if c.Kind == Swap && c.Step > 0 {
		return c.Step - 1
	}
	return c.Step
}

// Label is a passing change's label from its futures ([why-luck-check]):
// after of k failed the same way with the change, without without it.
func Label(after, without, k int) string {
	if k > 0 && after*4 <= k && float64(without-after) >= DipDelta*float64(k) {
		return AvoidsIt
	}
	return ThisPathOnly
}

// SetVerdict sets part 2's verdict over the changes tried.
func (cs *Changes) SetVerdict() {
	cs.Verdict = NeedsMore
	if cs.Wall {
		// Stopped at the wall budget: a pass not yet checked against luck
		// settles nothing (an "avoids it" the confirming futures didn't
		// confirm is not a verdict), and "needs more than one change"
		// needs them all tried.
		cs.Verdict = Unsettled
		for _, c := range cs.Changes {
			if c.Label == AvoidsIt && !c.Unconfirmed {
				cs.Verdict = AvoidsIt
			}
		}
		return
	}
	for _, c := range cs.Changes {
		switch c.Label {
		case AvoidsIt:
			cs.Verdict = AvoidsIt
			return
		case ThisPathOnly:
			cs.Verdict = ThisPathOnly
		}
	}
}
