//go:build race

package dst_test

// This branch's design for the race POC's corpus (racepoc_race_test.go):
// AW, A's scheduler with the device boundary at the World layer (a
// marker frame, dst/awwrap.go, internal/sched/devcall.go), and A's
// filter with the marker rule for devices (racereport.Rules.Marked).

import (
	"os"

	"github.com/prince776/go-dst-kit/internal/racereport"
)

func pocDesign() string { return "AW" }

var awRules = racereport.Rules{Kit: "github.com/prince776/go-dst-kit", KitUser: []string{"examples", "site", "internal/racecorpus"}, Marked: true, KeepHarness: true,
	Beside:    os.Getenv("DST_AW_BESIDE") == "1",                                          // AW-1
	Loops:     os.Getenv("DST_AW_LOOPSEEN") == "1" || os.Getenv("DST_AW_LOOPRULE") == "1", // AW2-L
	StdShared: os.Getenv("DST_AW_STDRULE") == "1"}

// pocKept is AW's filter (the workers' rules with Marked, harness races
// kept: the corpus lives in test files). The device packages the child
// reported are not used: the marker says what is device code.
func pocKept(rules racereport.Rules, r racereport.Report) (bool, string) {
	v := awRules.Classify(r)
	return v.Keep, v.Why
}

// pocBoundary: AW has no boundary function; its hand-offs are
// runtime.RaceReadRange/RaceWriteRange on the caller (racereport.HandOff).
func pocBoundary(f racereport.Frame) bool { return false }

// pocCallSite: a device-code access is placed at the program's call too.
func pocCallSite(a racereport.Access) (racereport.Frame, bool) {
	if !awRules.MarkedDevice(a) {
		return racereport.Frame{}, false
	}
	f := awRules.CallSite(a)
	return f, f.Func != ""
}
