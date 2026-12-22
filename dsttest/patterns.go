package dsttest

// patterns.go: the names Options.Faults enables that are no fault's
// ([fault-names-checked]).

import (
	"fmt"
	"slices"
	"strings"

	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/internal/injector"
)

// pointOn reports whether mix turns the fault point name on. Off(Points)
// turns every point off, whatever pattern names it.
func pointOn(mix fault.Mix, name string) bool {
	return mix.Enable(fault.Points).Enables(fault.Points) && mix.Enables(name)
}

// pointPatterns are mix's patterns that match no fault: each must be a
// fault point's name, or it is a mistake. One that Off takes back asks
// for nothing.
func pointPatterns(mix fault.Mix, run *injector.Faults) []string {
	var out []string
	for _, p := range run.Resolved.Unmatched {
		name := p // one it matches
		if family, ok := strings.CutSuffix(p, "*"); ok {
			name = family + "x"
		}
		if p != fault.Points && pointOn(mix, name) {
			out = append(out, p)
		}
	}
	return out
}

// patternMark is the coverage name of a pattern that matches no fault: a
// run that reaches a fault point it matches counts it. Points are known
// only once code reaches them, so whether the pattern means anything is
// the sweep's to say, as for a behaviour Sometimes declares.
func patternMark(pattern string) string { return patternPrefix + pattern }

const patternPrefix = "Options.Faults pattern "

// requirePatterns makes the run's point patterns required of the sweep.
func (h *Harness) requirePatterns(mix fault.Mix) {
	pats := pointPatterns(mix, h.faults)
	if len(pats) == 0 {
		return
	}
	for _, p := range pats {
		h.expect = append(h.expect, patternMark(p))
	}
	h.points.Named = func(name string) {
		for _, p := range pats {
			if fault.Match(p, name) {
				h.coverAdd(patternMark(p))
			}
		}
	}
}

// dropUnsure is the names in NeverHappened that a sweep of part of the
// seeds (a shard, or one seed) may report: a fault point these seeds
// didn't reach may be reached by the others, so a pattern is a mistake
// only if it looks like a fault's name.
func dropUnsure(never []string) []string {
	return slices.DeleteFunc(never, func(name string) bool {
		p, ok := strings.CutPrefix(name, patternPrefix)
		return ok && nearestFault(p) == ""
	})
}

// neverMsg is Run's error for a name in Report.NeverHappened.
func neverMsg(name string) string {
	p, ok := strings.CutPrefix(name, patternPrefix)
	if !ok {
		return fmt.Sprintf("no seed ever reached %q: the sweep never tested it", name)
	}
	msg := fmt.Sprintf("Options.Faults enables %q, which is no fault's name, nor that of a fault point any seed reached: it did nothing", p)
	if near := nearestFault(p); near != "" {
		msg += fmt.Sprintf(" (did you mean %q?)", near)
	}
	return msg
}

// nearestFault is the built-in fault or family closest to a mistyped
// name, "" if none is close.
func nearestFault(name string) string {
	best, at := "", max(2, len(name)/4)+1
	for _, f := range faults.All() {
		for n := f.Name(); ; {
			if d := editDistance(name, n); d < at {
				best, at = n, d
			}
			i := strings.LastIndexByte(n, '.')
			if i < 0 {
				break
			}
			n = n[:i]
		}
	}
	return best
}

func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diag := row[0]
		row[0] = i + 1
		for j := range len(b) {
			d := diag
			if a[i] != b[j] {
				d = 1 + min(diag, row[j], row[j+1])
			}
			diag, row[j+1] = row[j+1], d
		}
	}
	return row[len(b)]
}
