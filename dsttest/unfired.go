package dsttest

// unfired.go: what a passing sweep says about itself when it may have
// tested nothing ([empty-sweep-noted]).

import (
	"fmt"
	"strings"

	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/injector"
)

// unfired are the faults on in this run that count their injections
// ("fault: NAME" in coverage) and had none. A property
// (disk.fsync-strict: how the disk behaves all run long) has no moment it
// fires, so it is never listed.
func unfired(run *injector.Faults, coverage map[string]int) []string {
	var out []string
	for _, e := range run.Entries {
		if e.Inj == nil || coverage["fault: "+e.Fault.Name()] > 0 {
			continue
		}
		if _, ok := fault.Capability[fault.PropertyInjector](e.Inj); !ok {
			out = append(out, e.Fault.Name())
		}
	}
	return out
}

// emptySweepNotes are a sweep's notes on what it didn't exercise: the
// faults that were on in some seed and fired in none, and that no
// behaviour was declared with Sometimes. A sweep with a failure or a missing behaviour
// has none: that is its report. Nor has a shard, which ran only some of
// the sweep's seeds.
func emptySweepNotes(rep Report, shard bool) []string {
	if !rep.OK() || rep.Runs == 0 || shard {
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
		notes = append(notes, "nothing is declared with h.Sometimes: unless a check fails when nothing succeeds, this sweep would also pass if every operation failed (h.Mark only counts)")
	}
	return notes
}
