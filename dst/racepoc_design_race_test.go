//go:build race

package dst_test

// This branch's design for the race POC's corpus (racepoc_race_test.go):
// Design B on a slice (the scheduler, sched.Chan, simnet's Read/Write,
// simdisk's Read/ReadAt/Write/WriteAt on the kit's executors). No filter:
// every report counts.

import (
	"strings"

	"github.com/prince776/go-dst-kit/internal/racereport"
)

func pocDesign() string { return "B" }

// pocKept: B keeps every report (no filter).
func pocKept(rules racereport.Rules, r racereport.Report) (bool, string) { return true, "" }

// pocBoundary: B's hand-off copy (the caller's read of a Write's buffer).
func pocBoundary(f racereport.Frame) bool { return strings.HasSuffix(f.Func, "/dst.kitCopyIn") }
