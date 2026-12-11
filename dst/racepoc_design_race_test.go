//go:build race

package dst_test

// This branch's design for the race POC's corpus (racepoc_race_test.go):
// Design A, the spike's filter, plus the boundary fix.

import (
	"strings"

	"github.com/prince776/go-dst-kit/internal/racereport"
)

func pocDesign() string { return "A" }

// pocKept is A's filter (the workers' rules, harness races kept: the
// corpus lives in test files).
func pocKept(rules racereport.Rules, r racereport.Report) (bool, string) {
	v := rules.Classify(r)
	return v.Keep, v.Why
}

// pocBoundary: A's boundary annotations, dst.DeviceReads and
// dst.DeviceWrote.
func pocBoundary(f racereport.Frame) bool {
	return strings.HasSuffix(f.Func, "/dst.DeviceReads") || strings.HasSuffix(f.Func, "/dst.DeviceWrote")
}
