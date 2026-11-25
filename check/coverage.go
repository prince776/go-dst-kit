package check

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Coverage counts how often interesting behaviours happened: a leader
// changed, a torn write was recovered, a snapshot was installed. It is the
// "sometimes" half of testing. A sweep that never reaches a behaviour has
// tested nothing about it, and that's as important to know as a failure.
// (Antithesis calls these Sometimes assertions.)
//
// The zero value is ready to use. Coverage is not safe for concurrent use;
// merge per-seed counts after the runs.
//
// Verified:
//   - [counts] Count(site) is the number of Hit(site) calls, plus the
//     counts of merged Coverages.
//   - [missing] Missing(sites) lists, in the given order, exactly the sites
//     with a count of zero.
type Coverage struct {
	m map[string]int
}

// Hit counts one occurrence of site.
func (c *Coverage) Hit(site string) {
	if c.m == nil {
		c.m = map[string]int{}
	}
	c.m[site]++
}

// Count returns how often site was hit.
func (c *Coverage) Count(site string) int { return c.m[site] }

// Merge adds o's counts to c.
func (c *Coverage) Merge(o *Coverage) {
	for k, v := range o.m {
		if c.m == nil {
			c.m = map[string]int{}
		}
		c.m[k] += v
	}
}

// Sites returns every site hit at least once, sorted.
func (c *Coverage) Sites() []string { return slices.Sorted(maps.Keys(c.m)) }

// Missing returns the sites in want that were never hit.
func (c *Coverage) Missing(want []string) []string {
	var out []string
	for _, s := range want {
		if c.m[s] == 0 {
			out = append(out, s)
		}
	}
	return out
}

// Report renders the counts of want, in order, marking with "!" the sites
// never hit, followed by any other sites that were hit.
func (c *Coverage) Report(want []string) string {
	var b strings.Builder
	w := 0
	for _, s := range c.Sites() {
		w = max(w, len(s))
	}
	for _, s := range want {
		w = max(w, len(s))
	}
	line := func(mark, s string) { fmt.Fprintf(&b, "  %s %-*s %d\n", mark, w, s, c.m[s]) }
	listed := map[string]bool{}
	for _, s := range want {
		listed[s] = true
		mark := " "
		if c.m[s] == 0 {
			mark = "!"
		}
		line(mark, s)
	}
	for _, s := range c.Sites() {
		if !listed[s] {
			line("+", s)
		}
	}
	return b.String()
}
