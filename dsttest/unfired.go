package dsttest

// unfired.go: what a passing sweep says about itself when it may have
// tested nothing ([empty-sweep-noted]).

import (
	"fmt"
	"strings"

	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/internal/injector"
)

// unfired are the faults on in this run that count their injections
// ("fault: NAME" in coverage) and had none. Two kinds have no such count
// and are never listed: a property (disk.fsync-strict: how the disk
// behaves all run long), and points.latency, whose slow calls are the
// fault points' own ("point NAME: slow").
func unfired(run *injector.Faults, coverage map[string]int) []string {
	var out []string
	for _, e := range run.Entries {
		if e.Inj == nil || coverage["fault: "+e.Fault.Name()] > 0 {
			continue
		}
		if _, ok := fault.Capability[fault.PropertyInjector](e.Inj); ok || e.Fault.Name() == faults.PointsLatency().Name() {
			continue
		}
		out = append(out, e.Fault.Name())
	}
	return out
}

// emptySweepNotes are a sweep's notes on what it didn't exercise: the
// faults that were on in some seed and fired in none, and that nothing
// was required to happen. A sweep with a failure or a missing behaviour
// has none: that is its report.
func emptySweepNotes(rep Report) []string {
	if !rep.OK() || rep.Runs == 0 {
		return nil
	}
	var notes []string
	if len(rep.unfired) > 0 {
		note := "enabled faults that fired in no seed: "
		if !rep.anyFired {
			note = "warning: not one fault fired in this sweep. Enabled: "
		}
		note += fmt.Sprintf("%s. It says nothing about them; h.Sometimes(%q) in setup requires one", strings.Join(rep.unfired, ", "), "fault: "+rep.unfired[0])
		notes = append(notes, note)
	}
	if !rep.requires {
		notes = append(notes, "this sweep requires nothing to happen, so it would pass if every operation failed: declare what must happen with h.Sometimes in setup (h.Mark only counts)")
	}
	return notes
}
