package dsttest

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/dst/dstbugs"
)

// A Plant is a bug planted behind dstbugs.Bug, and the checks that must
// catch it.
type Plant struct {
	// Bug is what $DSTBUG is set to for the plant's sweep: a switch name,
	// or several, comma-separated, for a bug that takes more than one.
	Bug string
	// Checks name the Always and Final checks meant to catch it (or
	// WorkloadFinishes, the runner's liveness check, for a stall): the
	// sweep must fail, and every failing seed must fail one of them.
	Checks []string
	// Seeds, if not 0, replaces the sweep's Options.Seeds.
	Seeds int
	// Why is what the bug does, for the report.
	Why string
	// Options, if set, adjusts the sweep's options for this plant (its
	// faults, say); Setup, if set, replaces the setup.
	Options func(*Options)
	Setup   func(h *Harness)
	// KnownBase lists seeds that fail for a bug of the system itself, not
	// the plant (one the plant's schedule happens to reach), with why: a
	// known seed that fails by another check is reported, not a problem.
	// One that no longer fails that way (it passes, or the plant's own
	// checks catch it) is reported as stale, not failed: seeds shift with
	// every change to the fault model, so the list is a note to update.
	// Known seeds don't count as the plant's catches.
	KnownBase map[uint64]string
}

// Plants shows each plant caught by its own checks: a subtest sweeps
// with no plant and must pass, then one subtest per plant sweeps with
// $DSTBUG set to it and must fail, every failing seed failing one of the
// plant's Checks (an Always invariant or a Final check of that name: the
// names the failures already carry). A failure for any other reason
// (another check, a deadlock, a panic) is reported, as is a plant whose
// switch the sweep never reached, and a plant naming a check the setup
// doesn't register.
//
// With Options.Explore.Runs (or -dst.explore) each sweep is a guided
// exploration instead, as in Run ([plants-explore]).
//
// Sweeps after Plants in the same test run as usual: their workers meet
// Plants' subtests, whose runs return what they did in the test's
// process ([worker-replays-earlier]).
//
// It runs opts as written: -dst.seeds, -dst.first and -dst.keepgoing
// shape Run alone ([seed-flags-shape-run]); a plant's sweep must fail, so
// more seeds prove nothing more.
//
// It needs a build with the dstbugs tag and skips without one. Set
// $DSTFIX (t.Setenv) first if candidate fixes should be on. A sweep stops
// at its first failure unless opts.KeepGoing: with it, every failing
// seed is checked.
func Plants(t *testing.T, opts Options, setup func(h *Harness), plants []Plant) {
	t.Helper()
	if !dstbugs.Tagged {
		t.Skip("planted bugs need a build with the dstbugs tag: go test -tags dstbugs")
	}
	k, skip := beginCall(t, "Plants")
	if skip {
		return
	}
	keptOwnSeeds(t, "Plants", opts)
	t.Run("none", func(t *testing.T) {
		inheritCall(t, k)
		t.Setenv("DSTBUG", "")
		r := newRunner(t, opts, setup)
		defer r.Close()
		if r.skip {
			return // its failure, if it failed, replayed (see runner)
		}
		rep := r.sweepOrExplore()
		defer r.done(rep)
		r.surface(rep, false)
		if !rep.OK() {
			for _, f := range rep.Failed {
				t.Errorf("seed %d failed with no plant: %s", f.Seed, firstLine(f.Err))
			}
			for _, n := range rep.Nondeterministic {
				t.Errorf("%v", n) // where the runs differed, as Run says ([nondeterminism-located])
			}
			for _, n := range rep.NeverHappened {
				t.Errorf("never happened: %s", n)
			}
		}
	})
	for _, p := range plants {
		t.Run(p.Bug, func(t *testing.T) {
			inheritCall(t, k)
			t.Setenv("DSTBUG", p.Bug)
			o, su := opts, setup
			if p.Seeds != 0 {
				o.Seeds = p.Seeds
			}
			if p.Options != nil {
				p.Options(&o)
			}
			if p.Setup != nil {
				su = p.Setup
			}
			names := strings.Split(p.Bug, ",")
			for i := range names {
				names[i] = strings.TrimSpace(names[i])
			}
			r := newRunner(t, o, su)
			defer r.Close()
			if r.skip {
				return
			}
			before := r.reached(names)
			rep := r.sweepOrExplore()
			defer r.done(rep)
			after := r.reached(names)
			r.surface(rep, false)
			// The checks the setup registers, as its runs reported them.
			registered := map[string]bool{WorkloadFinishes: true}
			for _, res := range rep.Results {
				for _, c := range res.checks {
					registered[c] = true
				}
			}
			for _, problem := range plantProblems(p, rep, registered, before, after) {
				t.Error(problem)
			}
			for _, note := range knownBaseNotes(p, rep) {
				t.Log(note)
			}
			if len(rep.Failed) > 0 {
				t.Logf("%s: %d of %d seeds failed; first: seed %d: %s", p.Bug, len(rep.Failed), rep.Runs, rep.Failed[0].Seed, firstLine(rep.Failed[0].Err))
			}
		})
	}
}

// plantProblems says what is wrong with plant p's sweep rep: registered
// are the check names its setup registers, before and after the reach
// counts of its switches around the sweep.
func plantProblems(p Plant, rep Report, registered map[string]bool, before, after []int64) []string {
	var problems []string
	for _, c := range p.Checks {
		if !registered[c] {
			problems = append(problems, fmt.Sprintf("%s names check %q, which the setup doesn't register (Always, Final, or a FailCheck some run made): registered %q", p.Bug, c, slices.Sorted(maps.Keys(registered))))
		}
	}
	for i, n := range strings.Split(p.Bug, ",") {
		if after[i] == before[i] {
			problems = append(problems, fmt.Sprintf("%s: the sweep never reached the switch %q (dstbugs.Bug): the workload can't trigger it", p.Bug, strings.TrimSpace(n)))
		}
	}
	caught := 0
	for _, f := range rep.Failed {
		name, ok := checkName(f.Err)
		own := ok && slices.Contains(p.Checks, name)
		_, known := p.KnownBase[f.Seed]
		switch {
		case own && !known:
			caught++
		case !own && !known:
			problems = append(problems, fmt.Sprintf("%s: seed %d failed, but not by %q: %s", p.Bug, f.Seed, p.Checks, firstLine(f.Err)))
		}
	}
	if caught == 0 {
		why := ""
		if p.Why != "" {
			why = " (" + p.Why + ")"
		}
		problems = append(problems, fmt.Sprintf("%s%s: no seed of %d failed%s", p.Bug, why, rep.Runs, failedOtherwise(p, rep)))
	}
	for _, n := range rep.Nondeterministic {
		problems = append(problems, fmt.Sprintf("%s: %v", p.Bug, n)) // as Run says ([nondeterminism-located])
	}
	return problems
}

// failedOtherwise says, for a sweep none of whose failures is the
// plant's catch, which checks failed its seeds instead: " by its own
// checks [...] (3 failed: 2 by "C1", 1 by a panic or another error)",
// counting the seeds in KnownBase apart, and only when there are some.
// It is "" when no seed failed.
func failedOtherwise(p Plant, rep Report) string {
	if len(rep.Failed) == 0 {
		return ""
	}
	known, plain := 0, 0
	by := map[string]int{}
	for _, f := range rep.Failed {
		if _, k := p.KnownBase[f.Seed]; k {
			known++
		} else if name, ok := checkName(f.Err); ok {
			by[name]++
		} else {
			plain++
		}
	}
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(by)) {
		parts = append(parts, fmt.Sprintf("%d by %q", by[name], name))
	}
	if plain > 0 {
		parts = append(parts, fmt.Sprintf("%d by a panic or another error", plain))
	}
	switch {
	case known == 1:
		parts = append(parts, "1 a known base bug")
	case known > 1:
		parts = append(parts, fmt.Sprintf("%d known base bugs", known))
	}
	return fmt.Sprintf(" by its own checks %q (%d failed: %s)", p.Checks, len(rep.Failed), strings.Join(parts, ", "))
}

// knownBaseNotes reports plant p's known base-bug seeds: those that failed
// another way (as known), and those that are stale (they passed, or the
// plant's own checks caught them). A seed the sweep didn't run is neither.
func knownBaseNotes(p Plant, rep Report) []string {
	var notes []string
	failed := map[uint64]error{}
	for _, f := range rep.Failed {
		failed[f.Seed] = f.Err
	}
	ran := map[uint64]bool{}
	for _, r := range rep.Results {
		ran[r.Seed] = true
	}
	for _, seed := range slices.Sorted(maps.Keys(p.KnownBase)) {
		why := p.KnownBase[seed]
		err, failedIt := failed[seed]
		name, ok := checkName(err)
		switch {
		case failedIt && !(ok && slices.Contains(p.Checks, name)):
			notes = append(notes, fmt.Sprintf("%s: seed %d failed, a known base bug (%s): %s", p.Bug, seed, why, firstLine(err)))
		case failedIt:
			notes = append(notes, fmt.Sprintf("%s: known base bug seed %d is stale (%s): the plant's own checks caught it", p.Bug, seed, why))
		case ran[seed]:
			notes = append(notes, fmt.Sprintf("%s: known base bug seed %d is stale (%s): it passed", p.Bug, seed, why))
		}
	}
	return notes
}

// WorkloadFinishes is the name of the runner's own liveness check, for
// Plant.Checks: workload goroutines still running when the recovery
// phase ends (a *StuckError, stuck or too slow), or every goroutine
// blocked (a deadlock). A plant whose bug is a stall names it.
const WorkloadFinishes = "workload finishes"

// checkName is the name of the check err is a failure of: an Always or
// Final check, or the runner's liveness check (WorkloadFinishes).
func checkName(err error) (string, bool) {
	var stuck *StuckError
	if errors.As(err, &stuck) || IsDeadlock(err) {
		return WorkloadFinishes, true
	}
	var inv *InvariantError
	if errors.As(err, &inv) {
		return inv.Name, true
	}
	var fin *FinalError
	if errors.As(err, &fin) {
		return fin.Name, true
	}
	return "", false
}

func firstLine(err error) string {
	s, _, _ := strings.Cut(err.Error(), "\n")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

// sweepOrExplore is Explore with Options.Explore.Runs or -dst.explore, else
// Sweep, as Run decides.
func (r *runner) sweepOrExplore() Report {
	if r.opts.Explore.Runs > 0 || *flagExplore > 0 {
		return r.explore()
	}
	return r.sweep()
}
