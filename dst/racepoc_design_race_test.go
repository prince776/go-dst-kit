//go:build race

package dst_test

// This branch's design for the race POC's corpus (racepoc_race_test.go):
// Design D, devices on the device side (sched/devside.go, dst/devwrap.go)
// and D's filter (pocDFilter).

import (
	"os"
	"strings"

	"github.com/prince776/go-dst-kit/internal/racereport"
)

func pocDesign() string { return "D" }

// pocKept is D's filter: a report is dropped only when it is on the
// kit's own internal memory that go:norace can't hide, on both sides: the
// access is made by runtime or standard-library code the kit calls (a
// map's code, growslice, slices.Delete's copy, which the runtime
// instruments itself or which isn't the kit's to mark), and the first
// frame past it is the kit's internal code (the scheduler, the injector,
// the harness, dst's primitives; not a device's, not a test file's). A
// device's code is never dropped, nor a device-side goroutine, nor the
// loop's.
func pocKept(rules racereport.Rules, r racereport.Report) (bool, string) {
	if r.Err != nil {
		return true, r.Err.Error()
	}
	if os.Getenv("DST_D_MODE") == "b" && deviceSide(r.Goroutines[r.Accesses[0].Goroutine]) && deviceSide(r.Goroutines[r.Accesses[1].Goroutine]) {
		return false, "both accesses on the device side (mode b): goroutines that take the baton in turn"
	}
	for k := range r.Accesses {
		if !kitMap(rules, r.Accesses[k]) {
			return true, ""
		}
	}
	return false, "kit map: " + r.Accesses[0].Frames[0].Func + " vs " + r.Accesses[1].Frames[0].Func
}

// kitMap: see pocKept.
func kitMap(rules racereport.Rules, a racereport.Access) bool {
	if len(a.Frames) == 0 || !racereport.Std(a.Frames[0].Pkg()) || racereport.HandOff(a.Frames[0]) {
		return false // not in code the runtime or std instruments (a hand-off's range is the program's)
	}
	for _, f := range a.Frames {
		pkg := f.Pkg()
		if racereport.Std(pkg) {
			continue
		}
		const kit = "github.com/prince776/go-dst-kit/"
		if !strings.HasPrefix(pkg, kit) || strings.HasPrefix(pkg, kit+"device/") || strings.HasPrefix(pkg, kit+"internal/racecorpus") || strings.HasSuffix(f.File, "_test.go") {
			return false
		}
		return true
	}
	return false
}

// deviceSide: a goroutine of the device side (mode b's rule), by where it
// was made: a task's executor, the loop's device goroutine, a device's
// own goroutine.
func deviceSide(g racereport.Goroutine) bool {
	if len(g.Created) == 0 {
		return false
	}
	fn := g.Created[0].Func
	return strings.HasSuffix(fn, "sched.(*Scheduler).startExecutor") || strings.HasSuffix(fn, "sched.(*Scheduler).devLoopCall") || strings.HasSuffix(fn, "sched.goDev")
}

// pocBoundary: D has no boundary function of its own; its hand-offs are
// runtime.RaceReadRange/RaceWriteRange on the caller (racereport.HandOff).
func pocBoundary(f racereport.Frame) bool { return false }
