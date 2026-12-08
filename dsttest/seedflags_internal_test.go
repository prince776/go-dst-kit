package dsttest

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// seedFlagsOpts sweeps 10 seeds from 5, one at a time, every seed failing
// (so KeepGoing decides how many run).
var seedFlagsOpts = Options{Seeds: 10, FirstSeed: 5, Parallel: 1, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond, DeterminismChecks: -1}

func everySeedFails(h *Harness) {
	h.Go(func(w *dst.World) {})
	h.Final("fails", func(w *dst.World) error { return errors.New("every seed fails") })
}

// seedsOf is a report's seeds run, first and last, and how many failed.
func seedsOf(rep Report) string {
	if len(rep.Results) == 0 {
		return "none"
	}
	lo, hi := rep.Results[0].Seed, rep.Results[0].Seed
	for _, r := range rep.Results {
		lo, hi = min(lo, r.Seed), max(hi, r.Seed)
	}
	return fmt.Sprintf("%d-%d runs=%d failed=%d", lo, hi, len(rep.Results), len(rep.Failed))
}

// TestSeedFlagsHelper sweeps seedFlagsOpts with Run, Sweep and Explore,
// when run as a subprocess, printing what each ran.
func TestSeedFlagsHelper(t *testing.T) {
	if os.Getenv("DSTTEST_HELPER") != "seedflags" {
		t.Skip("subprocess helper for TestSeedFlagsShapeRun")
	}
	fmt.Printf("SWEEP %s\n", seedsOf(Sweep(t, seedFlagsOpts, everySeedFails)))
	o := seedFlagsOpts
	o.Explore.Runs = 10
	fmt.Printf("EXPLORE %s\n", seedsOf(Explore(t, o, everySeedFails)))
	tb := &fakeTB{TB: t} // Run fails for the failing seeds (a replay fails t itself)
	fmt.Printf("RUN %s\n", seedsOf(Run(tb, seedFlagsOpts, everySeedFails)))
}

// Verifies: [seed-flags-shape-run]
// Fails if: with -dst.seeds=16 -dst.first=40 -dst.keepgoing, Run doesn't
// sweep all 16 seeds from 40, or Sweep or Explore runs anything but its
// own seeds from 5 (stopping at its first failures), or either doesn't
// say once that it kept its own; or, with no flag, Run doesn't run its
// own options or a Sweep says anything; or with -dst.seed=7, Sweep doesn't
// run its own seeds, saying so, or Run doesn't replay seed 7; or with
// -dst.explore=5, Sweep doesn't say it doesn't explore.
func TestSeedFlagsShapeRun(t *testing.T) {
	run := func(args ...string) string {
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestSeedFlagsHelper$", "-test.v", "-dst.bundle=off"}, args...)...)
		cmd.Env = append(os.Environ(), "DSTTEST_HELPER=seedflags")
		out, _ := cmd.CombinedOutput() // a replay of a failing seed fails
		return string(out)
	}
	line := func(out, what string) string {
		m := regexp.MustCompile(`(?m)^` + what + ` (.*)$`).FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("no %s line in:\n%s", what, out)
		}
		return m[1]
	}
	kept := regexp.MustCompile(`this (Sweep|Explore) kept its own 10 seeds from 5 \(keep going: false\)`)

	out := run("-dst.seeds=16", "-dst.first=40", "-dst.keepgoing")
	if got := line(out, "RUN"); got != "40-55 runs=16 failed=16" {
		t.Errorf("with the flags, Run ran %s, want all 16 seeds from 40, every one failed", got)
	}
	for _, what := range []string{"SWEEP", "EXPLORE"} {
		if got := line(out, what); !strings.HasPrefix(got, "5-") || strings.Contains(got, "failed=10") {
			t.Errorf("with the flags, %s ran %s: want its own seeds from 5, stopping at its first failures", what, got)
		}
	}
	if n := len(kept.FindAllString(out, -1)); n != 2 {
		t.Errorf("with the flags, %d lines say a sweep kept its own seeds, want one each for Sweep and Explore:\n%s", n, out)
	}

	out = run()
	if got := line(out, "RUN"); !strings.HasPrefix(got, "5-") || strings.Contains(got, "failed=10") {
		t.Errorf("with no flag, Run ran %s: want its own seeds from 5, stopping at its first failures", got)
	}
	if strings.Contains(out, "kept its own") || strings.Contains(out, "ran its own") {
		t.Errorf("with no flag set, a sweep said it kept its own seeds:\n%s", out)
	}

	if strings.Contains(out, "doesn't explore") {
		t.Errorf("with no flag set, a Sweep said it doesn't explore:\n%s", out)
	}
	out = run("-dst.explore=5")
	if !strings.Contains(out, "this Sweep sweeps its 10 seeds and doesn't explore") {
		t.Errorf("with -dst.explore=5, Sweep didn't say it doesn't explore:\n%s", out)
	}
	if got := line(out, "SWEEP"); !strings.HasPrefix(got, "5-") {
		t.Errorf("with -dst.explore=5, Sweep ran %s, want its own seeds from 5", got)
	}

	out = run("-dst.seed=7")
	if got := line(out, "SWEEP"); !strings.HasPrefix(got, "5-") {
		t.Errorf("with -dst.seed=7, Sweep ran %s, want its own seeds from 5", got)
	}
	if !regexp.MustCompile(`this Sweep ran its own 10 seeds from 5: -dst.seed and -dst.path replay a path through Run only`).MatchString(out) {
		t.Errorf("with -dst.seed=7, Sweep didn't say it ran its own seeds:\n%s", out)
	}
	if !strings.Contains(out, "seed 7: final check \"fails\" failed") {
		t.Errorf("with -dst.seed=7, Run didn't replay seed 7:\n%s", out)
	}
}

// TestExploreFlagsHelper runs Run on a passing system with 4 seeds, when
// run as a subprocess, printing how many runs it made and in how many an
// interleaving pair was recorded.
func TestExploreFlagsHelper(t *testing.T) {
	if os.Getenv("DSTTEST_HELPER") != "exploreflags" {
		t.Skip("subprocess helper for TestExploreFlags")
	}
	rep := Run(t, Options{Seeds: 4, Parallel: 1, FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, breakSetup)
	pairs := 0
	for _, r := range rep.Results {
		if len(r.firstPairs) > 0 {
			pairs++
		}
	}
	fmt.Printf("RUN runs=%d pairs=%d\n", len(rep.Results), pairs)
}

// Verifies: [seed-flags-shape-run]
// Fails if: -dst.explore=9 doesn't make Run explore 9 runs instead of
// sweeping its own 4 seeds, or -dst.exploreby=markers doesn't take the
// interleaving pairs out of what it steers by (without the flag, an
// exploration records them in its runs).
func TestExploreFlags(t *testing.T) {
	run := func(args ...string) (runs, pairs int) {
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestExploreFlagsHelper$", "-test.v", "-dst.bundle=off"}, args...)...)
		cmd.Env = append(os.Environ(), "DSTTEST_HELPER=exploreflags")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if _, err := fmt.Sscanf(regexp.MustCompile(`RUN runs=\d+ pairs=\d+`).FindString(string(out)), "RUN runs=%d pairs=%d", &runs, &pairs); err != nil {
			t.Fatalf("no RUN line in:\n%s", out)
		}
		return runs, pairs
	}
	if runs, _ := run(); runs != 4 {
		t.Errorf("with no flag, Run made %d runs, want its own 4", runs)
	}
	if runs, _ := run("-dst.explore=9"); runs != 9 {
		t.Errorf("with -dst.explore=9, Run made %d runs, want 9 explored", runs)
	}
	if _, pairs := run("-dst.explore=9"); pairs == 0 {
		t.Errorf("an exploration by default recorded no interleaving pairs: the next check proves nothing")
	}
	if _, pairs := run("-dst.explore=9", "-dst.exploreby=markers"); pairs != 0 {
		t.Errorf("with -dst.exploreby=markers, %d runs recorded interleaving pairs, want none", pairs)
	}
}
