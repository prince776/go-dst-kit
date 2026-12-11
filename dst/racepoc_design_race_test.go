//go:build race

package dst_test

// This branch's design for the race POC's corpus (racepoc_race_test.go):
// Design BD, B's per-task executors always on with D's device side
// (sched/bd.go, dst/devwrap.go), and BD's filter.

import (
	"os"
	"strings"

	"github.com/prince776/go-dst-kit/internal/racereport"
)

func pocDesign() string { return "BD" }

// pocKept is BD's filter. One rule: a report whose two goroutines are
// both kit goroutines (a run's loop, a task's executor, a device's own
// goroutine; not two loops) is dropped: one run's take its baton one at
// a time, so neither access is concurrent with the other. Nothing else is
// dropped: not a task's goroutine, nor a check's, nor a goroutine of
// another run, whatever code made the access (the kit's, a device's, a
// fault's, built-in or the user's).
//
// DST_BD_KITMAP=1 adds D's second rule (kit memory through runtime/std
// code, on both sides), to measure what it would still drop.
func pocKept(rules racereport.Rules, r racereport.Report) (bool, string) {
	if r.Err != nil {
		return true, r.Err.Error()
	}
	k0 := kitCreated(r.Goroutines[r.Accesses[0].Goroutine])
	k1 := kitCreated(r.Goroutines[r.Accesses[1].Goroutine])
	if k0 != "" && k1 != "" && !(k0 == "loop" && k1 == "loop") {
		return false, "both kit goroutines (" + k0 + ", " + k1 + ")"
	}
	// DST_BD_STDRULE=1 (BD-5, measured): a report whose two accesses are
	// both made by std code (not a hand-off's range), one goroutine the
	// kit's, is dropped: std's own shared state (a sync.Pool's objects,
	// fmt's printers) that the kit side and the program both use, whose
	// edges (the Pool's race annotations) the kit side's hidden sync
	// can't make.
	if os.Getenv("DST_BD_STDRULE") == "1" && (k0 != "" || k1 != "") && stdTop(r.Accesses[0]) && stdTop(r.Accesses[1]) {
		return false, "both in std code, one goroutine the kit's"
	}
	if os.Getenv("DST_BD_KITMAP") == "1" {
		for k := range r.Accesses {
			if !kitMap(rules, r.Accesses[k]) {
				return true, ""
			}
		}
		return false, "kit map: " + r.Accesses[0].Frames[0].Func + " vs " + r.Accesses[1].Frames[0].Func
	}
	return true, ""
}

// kitMap: D's rule (see pocKept).
func kitMap(rules racereport.Rules, a racereport.Access) bool {
	if len(a.Frames) == 0 || !racereport.Std(a.Frames[0].Pkg()) || racereport.HandOff(a.Frames[0]) {
		return false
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

// kitCreated names a kit goroutine by where it was made (a report's
// goroutine numbers are the race runtime's, not goids, so the run can't
// be told): a task's executor, a device's own goroutine, a run's loop;
// "" for any other. Two loops are always two runs (a run has one), so a
// loop-vs-loop pair is kept; two executors or device goroutines of two
// runs in one process can't be told from one run's (the rule's blind
// spot).
func kitCreated(g racereport.Goroutine) string {
	if len(g.Created) == 0 {
		return ""
	}
	fn := g.Created[0].Func
	switch {
	case strings.HasSuffix(fn, "sched.(*Scheduler).startExecutor"):
		return "executor"
	case strings.HasSuffix(fn, "sched.goDev"):
		return "device goroutine"
	case strings.HasSuffix(fn, "sched.(*Scheduler).Run"):
		return "loop"
	}
	return ""
}

// pocBoundary: BD has no boundary function of its own; its hand-offs are
// runtime.RaceReadRange/RaceWriteRange on the caller (racereport.HandOff).
func pocBoundary(f racereport.Frame) bool { return false }

func stdTop(a racereport.Access) bool {
	return len(a.Frames) > 0 && racereport.Std(a.Frames[0].Pkg()) && !racereport.HandOff(a.Frames[0])
}
