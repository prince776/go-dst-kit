package dsttest

import (
	"fmt"
	"strings"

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
	return fmt.Sprintf("seed %d is nondeterministic: runs diverged by step ~%d (%s vs %s). Something outside the World decides behaviour: a raw goroutine, time.Now, math/rand, map iteration order, or a pointer used as a key.%s", d.Seed, d.Step, d.A, d.B, at)
}

// pinpoint reruns a nondeterministic path recording every step, up to
// tries times, and describes the first step where two of the runs
// differ ("" if they all agreed).
func pinpoint(p Path, opts Options, setup func(h *Harness), tries int) string {
	opts.recordSteps = true
	first := runPath(p, opts, setup, nil)
	for range tries - 1 {
		r := runPath(p, opts, setup, nil)
		if r.Fingerprint != first.Fingerprint || outcome(r) != outcome(first) {
			return firstDifference(first.stepLog, r.stepLog)
		}
	}
	return ""
}

// firstDifference describes the first step at which two step logs differ.
func firstDifference(a, b []sched.StepRecord) string {
	n := min(len(a), len(b))
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	if i == n {
		return fmt.Sprintf("  the runs agree for %d steps; one then ends (%d vs %d steps)", n, len(a), len(b))
	}
	side := func(name string, l []sched.StepRecord) string {
		r := l[i]
		prev := "the run's start"
		if i > 0 {
			prev = fmt.Sprintf("%s, from %s to %s", l[i-1].Task, siteOr(l[i-1].Resume), siteOr(r.Handoff))
		}
		return fmt.Sprintf("    run %s at %v: ran %s (resuming at %s); before it: %s", name, r.Now, r.Task, siteOr(r.Resume), prev)
	}
	var what []string
	if a[i].Hash != b[i].Hash {
		what = append(what, "the scheduling decisions")
	}
	if a[i].Task != b[i].Task || a[i].Resume != b[i].Resume || a[i].Handoff != b[i].Handoff {
		what = append(what, "the code that ran")
	}
	if a[i].Streams != b[i].Streams {
		what = append(what, "the random draws")
	}
	if a[i].Now != b[i].Now {
		what = append(what, "the time")
	}
	return fmt.Sprintf("  first difference at step %d, in %s (the code just before it decided something the seed didn't):\n%s\n%s", i+1, strings.Join(what, ", "), side("A", a), side("B", b))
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
	if a.Fingerprint == b.Fingerprint && outcome(a) == outcome(b) {
		return nil
	}
	d := &Divergence{Seed: a.Seed, A: outcome(a), B: outcome(b)}
	n := min(len(a.Checkpoints), len(b.Checkpoints))
	for i := 0; i < n; i++ {
		if a.Checkpoints[i] != b.Checkpoints[i] {
			d.Step = uint64(i+1) * 1000
			return d
		}
	}
	d.Step = uint64(n) * 1000
	return d
}
