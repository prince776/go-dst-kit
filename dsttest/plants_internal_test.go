package dsttest

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// Verifies: [plants-caught-by-their-checks], [nondeterminism-located] (Plants)
// Fails if: plantProblems accepts a plant's sweep that a check other than
// its own failed (another Always, another Final, a plain error such as a
// deadlock or a panic, a check name only mentioned in a message), that
// didn't fail, that never reached a switch, that names a check the setup
// doesn't register, or that was nondeterministic, or whose only failures
// are known base bugs, or that has an unknown seed failing by another
// check beside a known one; or if it rejects a sweep its checks caught,
// the failures wrapped or not, or one whose other failures are all known.
// When no failure is the plant's, the summary names the checks that
// failed the seeds instead, and mentions known base bugs only when some
// seeds are in KnownBase (it used to say "all known base bugs" for a plant
// declaring none, caught by another check). A nondeterministic seed's
// problem says where its runs first differed, as Run does.
// And (TestKnownBaseNotes) known seeds are reported as known when they
// fail by another check and as stale otherwise.
func TestPlantProblems(t *testing.T) {
	reg := map[string]bool{"logs match": true, "converged": true, "C1": true, WorkloadFinishes: true}
	inv := func(name string) error { return &InvariantError{Name: name, Err: errors.New("x")} }
	fin := func(name string) error { return &FinalError{Name: name, Err: errors.New("x")} }
	failed := func(errs ...error) Report {
		r := Report{Runs: 10}
		for i, e := range errs {
			r.Failed = append(r.Failed, Result{Seed: uint64(i + 1), Err: e})
		}
		return r
	}
	p := Plant{Bug: "skip-prev,flag-sticks", Checks: []string{"logs match", "converged"}}
	reached := []int64{3, 5}
	before := []int64{0, 0}
	for _, c := range []struct {
		name  string
		p     Plant
		rep   Report
		after []int64
		want  string // "" for no problem
	}{
		{"caught by both checks", p, failed(inv("logs match"), fin("converged")), reached, ""},
		{"caught, wrapped", p, failed(fmt.Errorf("seed 4: %w", inv("logs match"))), reached, ""},
		{"another invariant", p, failed(inv("logs match"), inv("C1")), reached, `seed 2 failed, but not by`},
		{"another final", p, failed(fin("C1")), reached, `seed 1 failed, but not by`},
		{"not a check", p, failed(errors.New("deadlock: every goroutine blocked")), reached, `seed 1 failed, but not by`},
		{"named only in the message", p, failed(errors.New(`invariant "logs match" broken`)), reached, `seed 1 failed, but not by`},
		{"no failure", p, failed(), reached, `no seed of 10 failed`},
		{"one switch never reached", p, failed(inv("logs match")), []int64{3, 0}, `never reached the switch "flag-sticks"`},
		{"unregistered check", Plant{Bug: "skip-prev", Checks: []string{"logs mtach"}}, failed(inv("logs mtach")), []int64{1}, `names check "logs mtach", which the setup doesn't register`},
		{"stuck names the liveness check", Plant{Bug: "skip-prev", Checks: []string{WorkloadFinishes}}, failed(&StuckError{Stuck: []string{"client: blocked"}}), []int64{1}, ""},
		{"slow names it too", Plant{Bug: "skip-prev", Checks: []string{WorkloadFinishes}}, failed(fmt.Errorf("seed 2: %w", &StuckError{Slow: []string{"client"}})), []int64{1}, ""},
		{"a deadlock names it", Plant{Bug: "skip-prev", Checks: []string{WorkloadFinishes}}, failed(&DeadlockError{Message: "deadlock"}), []int64{1}, ""},
		{"a stall isn't another check", p, failed(&StuckError{Stuck: []string{"x"}}), reached, `seed 1 failed, but not by`},
		{"known base bug, another check", Plant{Bug: p.Bug, Checks: p.Checks, KnownBase: map[uint64]string{2: "F8"}}, failed(inv("logs match"), inv("C1")), reached, ""},
		{"only known base bugs failed", Plant{Bug: p.Bug, Checks: p.Checks, KnownBase: map[uint64]string{1: "F8"}}, failed(inv("C1")), reached, `no seed of 10 failed by its own checks`},
		{"only other checks, no known base", p, failed(inv("C1"), fin("C1"), errors.New("panic: boom")), reached,
			`no seed of 10 failed by its own checks ["logs match" "converged"] (3 failed: 2 by "C1", 1 by a panic or another error)`},
		{"known and other", Plant{Bug: p.Bug, Checks: p.Checks, KnownBase: map[uint64]string{1: "F8"}}, failed(inv("C1"), inv("C1")), reached,
			`(2 failed: 1 by "C1", 1 a known base bug)`},
		{"an unknown seed by another check", Plant{Bug: p.Bug, Checks: p.Checks, KnownBase: map[uint64]string{1: "F8"}}, failed(inv("logs match"), inv("C1")), reached, `seed 2 failed, but not by`},
		{"nondeterministic", p, Report{Runs: 10, Failed: failed(inv("logs match")).Failed, Nondeterministic: []Divergence{{Seed: 7}}}, reached, `seed 7 is nondeterministic`},
		{"nondeterministic, located", p, Report{Runs: 10, Failed: failed(inv("logs match")).Failed, Nondeterministic: []Divergence{{Seed: 7, At: "  first difference at step 3, in the object it waited at"}}}, reached, `first difference at step 3, in the object it waited at`},
	} {
		got := plantProblems(c.p, c.rep, reg, before[:len(c.after)], c.after)
		switch {
		case c.want == "" && len(got) > 0:
			t.Errorf("%s: problems %q, want none", c.name, got)
		case c.want != "" && !strings.Contains(strings.Join(got, "\n"), c.want):
			t.Errorf("%s: problems %q, want one containing %q", c.name, got, c.want)
		}
	}
	// A plant declaring no known base bugs: the summary doesn't mention them.
	if got := strings.Join(plantProblems(p, failed(inv("C1")), reg, before, reached), "\n"); strings.Contains(got, "known base") {
		t.Errorf("no KnownBase declared, but the problems say %q", got)
	}
}

// Without the dstbugs tag no plant can be switched on: Plants skips,
// rather than passing a sweep that can't fail.
// Fails if Plants runs (or passes) in an untagged build.
func TestPlantsSkipsUntagged(t *testing.T) {
	if plantsTagged {
		t.Skip("the tagged build runs plants")
	}
	skipped := false
	t.Run("plants", func(t *testing.T) {
		defer func() { skipped = t.Skipped() }()
		Plants(t, Options{Seeds: 1}, func(h *Harness) {}, []Plant{{Bug: "x", Checks: []string{"c"}}})
	})
	if !skipped {
		t.Fatal("Plants ran in a build without the dstbugs tag")
	}
}

// TestPlantsTaggedBuild runs Plants end to end in a build with the
// dstbugs tag: a correct table passes; one with Options.Explore explores
// (Verifies: [plants-explore]); a table naming the wrong check,
// and a switch never reached, fails, saying so; a system failing with no
// plant fails the baseline.
// Fails if any goes the other way, or a reason is missing.
func TestPlantsTaggedBuild(t *testing.T) {
	if testing.Short() || plantsTagged {
		t.Skip()
	}
	run := func(name string) (string, error) {
		cmd := exec.Command("go", "test", "-count=1", "-tags", "dstbugs", "-run", "^"+name+"$", "-v", ".")
		cmd.Env = append(os.Environ(), "DSTTEST_PLANTS_MUST_FAIL=1")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run("TestPlantsTagged")
	if err != nil || !strings.Contains(out, "--- PASS: TestPlantsTagged/lost-update") || !strings.Contains(out, "--- PASS: TestPlantsTagged/goes-negative") || !strings.Contains(out, "--- PASS: TestPlantsTagged/stall") || !strings.Contains(out, "--- PASS: TestPlantsTagged/none") {
		t.Fatalf("a correct table: %v\n%s", err, out)
	}
	out, err = run("TestPlantsThenSweep")
	if err != nil || !strings.Contains(out, "--- PASS: TestPlantsThenSweep") {
		t.Errorf("a sweep after Plants in the same test ([worker-replays-earlier]): %v\n%s", err, out)
	}
	out, err = run("TestPlantsTaggedExplore")
	if err != nil || !strings.Contains(out, "--- PASS: TestPlantsTaggedExplore/past-gates") {
		t.Errorf("Plants with Options.Explore didn't explore (a sweep can't catch this plant): %v\n%s", err, out)
	}
	out, err = run("TestPlantsTaggedBrokenBaseline")
	if err == nil || !strings.Contains(out, "--- FAIL: TestPlantsTaggedBrokenBaseline/none") || !strings.Contains(out, `failed with no plant: final check "broken anyway"`) {
		t.Errorf("a broken baseline wasn't reported: %v\n%s", err, out)
	}
	out, err = run("TestPlantsTaggedMisnamed")
	if err == nil {
		t.Errorf("a misnamed table passed")
	}
	for _, want := range []string{`lost-update: seed`, `failed, but not by ["never negative"]: final check "every add counted"`, `never reached the switch "never-placed"`, `--- PASS: TestPlantsTaggedMisnamed/none`} {
		if !strings.Contains(out, want) {
			t.Errorf("the misnamed table's output lacks %q:\n%s", want, out)
		}
	}
}

// Verifies: [plants-caught-by-their-checks] (known base bugs)
// Fails if: a known seed that fails by another check isn't reported as a
// known base bug, one that passes or that the plant's checks catch isn't
// reported as stale, or a known seed the sweep didn't run is reported.
func TestKnownBaseNotes(t *testing.T) {
	inv := func(name string) error { return &InvariantError{Name: name, Err: errors.New("x")} }
	p := Plant{Bug: "b", Checks: []string{"own"}, KnownBase: map[uint64]string{1: "known A", 2: "known B", 3: "known C", 99: "not run"}}
	rep := Report{Runs: 3, Results: []Result{{Seed: 1, Err: inv("C14")}, {Seed: 2}, {Seed: 3, Err: inv("own")}}}
	rep.Failed = []Result{rep.Results[0], rep.Results[2]}
	got := strings.Join(knownBaseNotes(p, rep), "\n")
	for _, want := range []string{"seed 1 failed, a known base bug (known A)", "seed 2 is stale (known B): it passed", "seed 3 is stale (known C): the plant's own checks caught it"} {
		if !strings.Contains(got, want) {
			t.Errorf("notes lack %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "99") {
		t.Errorf("a seed the sweep didn't run is reported:\n%s", got)
	}
}

// Verifies: [fail-check-named]
// Fails if: a FailCheck from a host's boot code doesn't fail the run as
// an *InvariantError of its name, its name isn't registered (Plants
// would say the setup doesn't register it), a plant naming it isn't
// counted as caught, or a plant naming another check is.
func TestFailCheckNamed(t *testing.T) {
	setup := func(h *Harness) {
		h.Always("logs match", func() error { return nil })
		h.Host("db", func(w *dst.World) {
			w.Sleep(time.Millisecond)
			h.FailCheck("recovery keeps acked writes", errors.New("boot 1: record 7 lost"))
			w.Sleep(time.Hour)
		})
	}
	res := runSeed(1, Options{Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, setup, nil)
	var inv *InvariantError
	if !errors.As(res.Err, &inv) || inv.Name != "recovery keeps acked writes" || !strings.Contains(res.Err.Error(), "record 7 lost") {
		t.Fatalf("the run failed with %v, want the named check's InvariantError", res.Err)
	}
	rep := Report{Runs: 1, Failed: []Result{res}, Results: []Result{res}}
	registered := map[string]bool{}
	for _, c := range res.checks {
		registered[c] = true
	}
	if !registered["recovery keeps acked writes"] || !registered["logs match"] {
		t.Fatalf("registered checks %v, want the Always and the FailCheck name", res.checks)
	}
	caught := Plant{Bug: "drop-acked", Checks: []string{"recovery keeps acked writes"}}
	if got := plantProblems(caught, rep, registered, []int64{0}, []int64{1}); len(got) > 0 {
		t.Errorf("a plant caught through FailCheck: problems %q, want none", got)
	}
	other := Plant{Bug: "drop-acked", Checks: []string{"logs match"}}
	if got := strings.Join(plantProblems(other, rep, registered, []int64{0}, []int64{1}), "\n"); !strings.Contains(got, `failed, but not by ["logs match"]`) {
		t.Errorf("a plant naming another check: problems %q, want the seed reported", got)
	}
}
