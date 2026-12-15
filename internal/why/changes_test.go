package why

import (
	"fmt"
	"testing"
)

func curveOf(f uint64, pts ...[2]uint64) Curve {
	c := Curve{F: f}
	for _, p := range pts {
		c.Add(Point{Step: p[0], K: 16, Same: int(p[1])})
	}
	for b := 0; ; b++ {
		if _, done := c.Next(32, 0, b); done {
			return c
		}
	}
}

// Verifies: [why-changes-range]
// Fails if: a curve certain after a window isn't searched over its whole
// rise (a fault two jumps before the largest one is outside), a "never
// certain" one isn't searched over its last window steps (or past step
// 0 for a short run), or a curve certain from the start is searched.
func TestWhyChangesRange(t *testing.T) {
	// The rise is 2221 -> 2257, its largest jump 2239 -> 2257 (lease
	// ClockFromReply 26: the pause at 2226 is outside the jump).
	c := curveOf(2258, [2]uint64{0, 0}, [2]uint64{2221, 0}, [2]uint64{2239, 8}, [2]uint64{2257, 16})
	from, to, how, ok := ChangeRange(c, 32, false)
	if !ok || from != 2221 || to != 2257 || how != "rise" || c.Window.From != 2239 {
		t.Errorf("rise: (%d, %d] %q %v; window %+v", from, to, how, ok, c.Window)
	}
	if from, to, _, ok = ChangeRange(c, 32, true); !ok || from != 2221 || to != 2258 {
		t.Errorf("rise under PCT: (%d, %d] %v", from, to, ok)
	}
	c = curveOf(659, [2]uint64{0, 5}, [2]uint64{658, 14})
	if from, to, how, ok = ChangeRange(c, 32, false); !ok || from != 627 || to != 659 || how != "last steps" {
		t.Errorf("never certain: (%d, %d] %q %v", from, to, how, ok)
	}
	c = curveOf(20, [2]uint64{0, 5}, [2]uint64{19, 14})
	if from, to, _, ok = ChangeRange(c, 32, true); !ok || from != 0 || to != 20 {
		t.Errorf("never certain, short: (%d, %d] %v", from, to, ok)
	}
	c = curveOf(26, [2]uint64{0, 16}, [2]uint64{25, 16})
	if _, _, _, ok = ChangeRange(c, 32, true); ok || c.Verdict != CertainFromStart {
		t.Errorf("certain from the start searched (%q)", c.Verdict)
	}
}

// Verifies: [why-changes-order]
// Fails if: a swap goes before a drop, drops aren't by step, the swaps of
// the gap with the largest rise don't come first (from its last step), a
// gap with an unmeasured end goes before a measured one, or more than the
// budget is returned.
func TestWhyChangesOrder(t *testing.T) {
	c := Curve{F: 200}
	c.Add(Point{Step: 100, K: 16, Same: 2}, Point{Step: 120, K: 16, Same: 4}, Point{Step: 140, K: 16, Same: 15}, Point{Step: 160, K: 16, Same: 16})
	var cands []Candidate
	for _, s := range []uint64{101, 119, 121, 139, 141, 160, 170} {
		cands = append(cands, Candidate{Kind: Swap, Step: s})
	}
	cands = append(cands, Candidate{Kind: Drop, Step: 150}, Candidate{Kind: Drop, Step: 105})
	got := ""
	for _, x := range Order(cands, c, 100, 170, 0) {
		got += fmt.Sprintf("%s%d ", x.Kind[:1], x.Step)
	}
	// Gaps: (120,140] +11, (100,120] +2, (140,160] +1, (160,170] unmeasured.
	if want := "d105 d150 s139 s121 s119 s101 s160 s141 s170 "; got != want {
		t.Errorf("order %s\nwant  %s", got, want)
	}
	if n := len(Order(cands, c, 100, 170, 4)); n != 4 {
		t.Errorf("budget 4: %d", n)
	}
}

// Verifies: [why-luck-check]
// Fails if: a pass whose futures fail as often as without it (luck), or
// fail at most a quarter but not 6 of 16 fewer, is labelled "avoids it";
// one whose futures mostly pass where without it they fail isn't; or the
// verdict doesn't follow the labels.
func TestWhyLuckCheck(t *testing.T) {
	for _, c := range []struct {
		after, without int
		want           string
	}{
		{0, 15, AvoidsIt}, // workerpool AddInWorker's swap
		{1, 16, AvoidsIt}, // ch6's call fault
		{4, 10, AvoidsIt}, // the edges
		{5, 16, ThisPathOnly},
		{4, 9, ThisPathOnly},
		{6, 6, ThisPathOnly},   // AddInWorker's early swaps: luck
		{14, 16, ThisPathOnly}, // twophase NoPrepareLog's drop
		{0, 3, ThisPathOnly},   // rare anyway
	} {
		if got := Label(c.after, c.without, 16); got != c.want {
			t.Errorf("after %d without %d: %q, want %q", c.after, c.without, got, c.want)
		}
	}
	cs := Changes{Changes: []Change{{Outcome: SameWay}, {Outcome: AnotherWay}}}
	if cs.SetVerdict(); cs.Verdict != NeedsMore {
		t.Errorf("no pass: %q", cs.Verdict)
	}
	cs.Changes = append(cs.Changes, Change{Outcome: Passes, Label: ThisPathOnly})
	if cs.SetVerdict(); cs.Verdict != ThisPathOnly {
		t.Errorf("a lucky pass: %q", cs.Verdict)
	}
	cs.Changes = append(cs.Changes, Change{Outcome: Passes, Label: AvoidsIt}, Change{Outcome: Passes, Label: ThisPathOnly})
	if cs.SetVerdict(); cs.Verdict != AvoidsIt {
		t.Errorf("one avoids it: %q", cs.Verdict)
	}
	// Stopped at the wall budget: an "avoids it" the second round didn't
	// confirm is not the verdict; a confirmed one is.
	ws := Changes{Wall: true, Changes: []Change{{Outcome: Passes, Label: AvoidsIt, Unconfirmed: true}}}
	if ws.SetVerdict(); ws.Verdict != Unsettled {
		t.Errorf("unconfirmed avoids it, stopped at the wall budget: %q", ws.Verdict)
	}
	ws.Changes = append(ws.Changes, Change{Outcome: Passes, Label: AvoidsIt})
	if ws.SetVerdict(); ws.Verdict != AvoidsIt {
		t.Errorf("a confirmed avoids it, stopped at the wall budget: %q", ws.Verdict)
	}
}
