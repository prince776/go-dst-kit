package dsttest

import (
	"errors"
	"fmt"
	"strings"

	"github.com/prince776/go-dst-kit/internal/bundle"
	"github.com/prince776/go-dst-kit/internal/sched"
)

// Divergence is a seed whose two runs differed.
type Divergence struct {
	Seed uint64
	// Step is roughly where the runs diverged (to the nearest checkpoint).
	Step uint64
	A, B string // each run's outcome
	// At is where they first differed, to the step, when the seed's runs
	// were rerun recording every step and two of them differed: the step,
	// and in each run the goroutine it ran and the code that ran just
	// before it (one goroutine, from the site it resumed at to the site it
	// handed off at). Empty if the reruns all agreed.
	At string
}

func (d Divergence) String() string {
	at := ""
	if d.At != "" {
		at = "\n" + d.At
	}
	return fmt.Sprintf("seed %d is nondeterministic: runs diverged by step ~%d (%s vs %s). Something outside the World decides behaviour: a raw goroutine, time.Now, math/rand, map iteration order, a pointer used as a key, or something made per process (the rerun runs in another process: the environment, files, keys or maps made at init).%s", d.Seed, d.Step, d.A, d.B, at)
}

// firstDifference describes the first step at which two step logs differ
// (names: their sites' names, from the processes they ran in), as
// bundle.FirstDifference does for two bundles; same is set when they
// agree for every step, and then text is "" (there is nothing to
// locate: what decided the runs didn't leave a trace in their steps).
func firstDifference(a, b []sched.StepRecord, names map[uint64]string) (text string, same bool) {
	text, same = bundle.FirstDifference(bundleSteps(a, names), bundleSteps(b, names))
	if same {
		return "", true
	}
	return text, false
}

// bundleSteps is a step log as a bundle holds it, its sites named from
// names, else this process's names.
func bundleSteps(log []sched.StepRecord, names map[uint64]string) []bundle.Step {
	name := func(site uint64) string {
		if n := names[site]; n != "" {
			return n
		}
		return siteOr(site)
	}
	out := make([]bundle.Step, len(log))
	for i, r := range log {
		out[i] = bundle.Step{Time: int64(r.Now), Goroutine: r.Task, Resume: name(r.Resume), Handoff: name(r.Handoff), Hash: r.Hash, Streams: r.Streams, Woke: bundle.WokeText(r.Woke), WokeHow: r.WokeHow, On: r.On}
	}
	return out
}

func siteOr(site uint64) string {
	if n := sched.SiteName(site); n != "" {
		return n
	}
	return fmt.Sprintf("site %x", site)
}

func outcome(r Result) string {
	if r.Err == nil {
		return "pass"
	}
	return "fail: " + strings.SplitN(r.Err.Error(), "\n", 2)[0]
}

func compare(a, b Result) *Divergence {
	if isHeapLimit(a.Err) || isHeapLimit(b.Err) {
		return nil
	}
	// Race detection's verdict is left out: it isn't the seed's alone.
	// The workers turn off the detector's per-process suppression of a
	// pair already reported ([race-gorace-pinned]), but whether a report
	// is made at all still depends on the detector's own state, not the
	// seed: its history (history_size=0 in the first pass, the second
	// pass's larger one, [race-two-pass]) and what earlier runs in the
	// process left in it.
	a.Err, b.Err = withoutRace(a.Err), withoutRace(b.Err)
	if a.Fingerprint == b.Fingerprint && outcome(a) == outcome(b) || outerFlip(a.Err) || outerFlip(b.Err) {
		return nil // a run that failed the test's own t: its rerun can't see it again ([outer-tb-flip])
	}
	d := &Divergence{Seed: a.Seed, A: outcome(a), B: outcome(b)}
	n := min(len(a.checkpoints), len(b.checkpoints))
	for i := 0; i < n; i++ {
		if a.checkpoints[i] != b.checkpoints[i] {
			d.Step = uint64(i+1) * 1000
			return d
		}
	}
	d.Step = uint64(n) * 1000
	return d
}

// isHeapLimit reports whether err is a run's heap limit failure
// ([heap-limit]): decided by the machine, so no replay or rerun is
// expected to agree with it.
func isHeapLimit(err error) bool {
	var lim *LimitError
	return errors.As(err, &lim) && lim.heap
}
