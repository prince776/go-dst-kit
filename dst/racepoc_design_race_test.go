//go:build race

package dst_test

// This branch's design for the race POC's corpus (racepoc_race_test.go):
// the spike's Design A as it stands (its filter, no boundary fix).

import "github.com/prince776/go-dst-kit/internal/racereport"

func pocDesign() string { return "spike" }

// pocKept is A's filter (the workers' rules, harness races kept: the
// corpus lives in test files).
func pocKept(rules racereport.Rules, r racereport.Report) (bool, string) {
	v := rules.Classify(r)
	return v.Keep, v.Why
}

// pocBoundary: the design's own boundary frames (none).
func pocBoundary(f racereport.Frame) bool { return false }
