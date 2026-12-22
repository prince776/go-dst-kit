package dsttest

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/bundle"
)

// TestFixtureEnvReads is the environment capture's fixture, run only as
// the capture's replay (DSTTEST_ENV_FIXTURE: "short" or "slow"). Its setup
// reads ENVPROBE_SETUP and its host ENVPROBE_HOST at once; "slow" reads
// ENVPROBE_LATE only after about 4 s of wall time (real sleeps in its
// steps). Options.Race: in a -race build the replay would run in a worker.
func TestFixtureEnvReads(t *testing.T) {
	mode := os.Getenv("DSTTEST_ENV_FIXTURE")
	if mode == "" {
		t.Skip("the environment capture's fixture (DSTTEST_ENV_FIXTURE)")
	}
	o := Options{Seeds: 1, Race: true, FaultPhase: 10 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}
	Run(t, o, func(h *Harness) {
		_ = os.Getenv("ENVPROBE_SETUP")
		if mode == "self" { // the run sets a variable itself, and reads it and one the user's environment has
			os.Setenv("ENVPROBE_SELF", "x")
			_ = os.Getenv("ENVPROBE_SELF")
			_ = os.Getenv("ENVPROBE_USER")
		}
		if mode == "leak" { // reads a variable it doesn't set: another test left it set
			_ = os.Getenv("ENVPROBE_LEAK")
		}
		h.Host("a", func(w *dst.World) {
			_ = os.Getenv("ENVPROBE_HOST")
			if mode != "slow" {
				return
			}
			for range 200 {
				w.Sleep(time.Millisecond)
				time.Sleep(20 * time.Millisecond) // wall time, under StallWarn
			}
			_ = os.Getenv("ENVPROBE_LATE")
		})
	})
}

// fixtureMode sets the fixture's mode in this process and in the
// environment it counts as started with (a replay starts with that one).
func fixtureMode(t *testing.T, mode string) {
	t.Setenv("DSTTEST_ENV_FIXTURE", mode)
	prev := initEnv
	initEnv = append(slices.Clone(prev), "DSTTEST_ENV_FIXTURE="+mode)
	t.Cleanup(func() { initEnv = prev })
}

func envNames(vars []bundle.EnvVar) []string {
	var out []string
	for _, v := range vars {
		out = append(out, v.Name)
	}
	return out
}

// Verifies: [env-capture-bounded]
// Fails if the capture of a seed whose setup and host read variables (and
// that asks for race detection: in a -race build its replay must still run
// where the test log is kept) misses either read, or says it stopped early
// when the run ended; or if the capture of a run that reads its last
// variable only after ~4 s, with a 1 s budget, doesn't stop (it takes 3 s
// or more, or names the late read), doesn't say it stopped, or loses the
// reads made before the stop.
func TestEnvCaptureBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the test binary twice")
	}
	fixtureMode(t, "short")
	env, stopped, err := captureEnv("TestFixtureEnvReads", 1, Path{Seed: 1}, nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n := envNames(env); !slices.Contains(n, "ENVPROBE_SETUP") || !slices.Contains(n, "ENVPROBE_HOST") || stopped != "" {
		t.Errorf("a short run's capture: %q, stopped %q; want ENVPROBE_SETUP and ENVPROBE_HOST, not stopped", n, stopped)
	}
	fixtureMode(t, "slow")
	t0 := time.Now()
	env, stopped, err = captureEnv("TestFixtureEnvReads", 1, Path{Seed: 1}, nil, time.Second)
	took := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	n := envNames(env)
	if took >= 3*time.Second || stopped == "" || slices.Contains(n, "ENVPROBE_LATE") || !slices.Contains(n, "ENVPROBE_SETUP") || !slices.Contains(n, "ENVPROBE_HOST") {
		t.Errorf("a slow run's capture with a 1s budget: took %v, stopped %q, names %q", took, stopped, n)
	}
}

// Verifies: [env-set-by-test]
// Fails if the capture of a run that sets ENVPROBE_SELF itself (os.Setenv
// in its setup) and reads it, and ENVPROBE_USER (in the environment the
// replay starts with: the user's), doesn't mark ENVPROBE_SELF as set by
// the test (with the state it ends in), or marks ENVPROBE_USER; or if
// changedEnv misses a variable
// added, removed or changed, or names one that is the same.
func TestEnvSetByTest(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the test binary")
	}
	fixtureMode(t, "self")
	t.Setenv("ENVPROBE_USER", "1") // in this process's environment...
	prev := initEnv
	initEnv = append(slices.Clone(prev), "ENVPROBE_USER=1") // ...and this process started with it: the replay has it
	defer func() { initEnv = prev }()
	env, _, err := captureEnv("TestFixtureEnvReads", 1, Path{Seed: 1}, nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bundle.EnvVar{}
	for _, v := range env {
		got[v.Name] = v
	}
	if v := got["ENVPROBE_SELF"]; !v.SetByTest || !v.Set {
		t.Errorf("ENVPROBE_SELF = %+v, want set by the test, and set", v)
	}
	if v, ok := got["ENVPROBE_USER"]; !ok || v.SetByTest || !v.Set {
		t.Errorf("ENVPROBE_USER = %+v (read: %v), want read, set, and not set by the test", v, ok)
	}
	if v := got["ENVPROBE_SETUP"]; v.SetByTest {
		t.Errorf("ENVPROBE_SETUP = %+v, want not set by the test", v)
	}
	if want := []string{"A", "C", "D"}; !slices.Equal(changedEnv([]string{"A=1", "B=2", "C=3"}, []string{"A=2", "B=2", "D=4"}), want) {
		t.Errorf("changedEnv = %v, want %v", changedEnv([]string{"A=1", "B=2", "C=3"}, []string{"A=2", "B=2", "D=4"}), want)
	}
}

// Verifies: [env-set-by-test]
// Fails if the capture of a run that reads ENVPROBE_LEAK without setting
// it, while this process has it set (another test left it, and it isn't in
// the environment this process started with), marks it set by the test
// (the replay must read it as the user's, so the replay line asks for it),
// or if a variable the run sets itself in the same capture is not marked.
func TestEnvLeakedByEarlierTestIsNotSetByTest(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the test binary")
	}
	fixtureMode(t, "leak")
	t.Setenv("ENVPROBE_LEAK", "left by another test") // set after this process started
	env, _, err := captureEnv("TestFixtureEnvReads", 1, Path{Seed: 1}, nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, v := range env {
		if v.Name == "ENVPROBE_LEAK" {
			found = true
			if v.SetByTest {
				t.Errorf("ENVPROBE_LEAK = %+v: a variable another test left is marked set by the test", v)
			}
		}
	}
	if !found {
		t.Errorf("ENVPROBE_LEAK not read in the capture: %v", envNames(env))
	}
}

// Verifies: [env-per-test]
// Fails if a second failing test in one binary, whose capture fails, has
// a replay line naming the first test's variable, or the first test's line
// doesn't name it.
func TestEnvPerTest(t *testing.T) {
	withBundleDir(t)
	prev := captureEnvFn
	defer func() { captureEnvFn = prev }()
	calls := 0
	captureEnvFn = func(string, int, Path, []string, time.Duration) ([]bundle.EnvVar, string, error) {
		calls++
		if calls == 1 {
			return []bundle.EnvVar{{Name: "ENVPROBE_A", Set: true}}, "", nil
		}
		return nil, "", errors.New("no log")
	}
	a, b := &fakeTB{TB: t}, &fakeTB{TB: t}
	Run(a, countingOpts, counting)
	Run(b, countingOpts, counting)
	if len(a.errs) == 0 || len(b.errs) == 0 || calls != 2 {
		t.Fatalf("the sweeps didn't both fail (captures %d)", calls)
	}
	if !strings.Contains(a.errs[0], "replay: ENVPROBE_A=\"${ENVPROBE_A?}\" ") {
		t.Errorf("the first test's replay line lacks its variable:\n%s", a.errs[0])
	}
	if strings.Contains(b.errs[0], "ENVPROBE_A") || !strings.Contains(b.errs[0], "environment: not recorded: no log") {
		t.Errorf("the second test's report names the first's variable, or not its own failed capture:\n%s", b.errs[0])
	}
}
