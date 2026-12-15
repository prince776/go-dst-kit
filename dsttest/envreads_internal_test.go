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
	t.Setenv("DSTTEST_ENV_FIXTURE", "short")
	env, stopped, err := captureEnv("TestFixtureEnvReads", Path{Seed: 1}, nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n := envNames(env); !slices.Contains(n, "ENVPROBE_SETUP") || !slices.Contains(n, "ENVPROBE_HOST") || stopped != "" {
		t.Errorf("a short run's capture: %q, stopped %q; want ENVPROBE_SETUP and ENVPROBE_HOST, not stopped", n, stopped)
	}
	t.Setenv("DSTTEST_ENV_FIXTURE", "slow")
	t0 := time.Now()
	env, stopped, err = captureEnv("TestFixtureEnvReads", Path{Seed: 1}, nil, time.Second)
	took := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	n := envNames(env)
	if took >= 3*time.Second || stopped == "" || slices.Contains(n, "ENVPROBE_LATE") || !slices.Contains(n, "ENVPROBE_SETUP") || !slices.Contains(n, "ENVPROBE_HOST") {
		t.Errorf("a slow run's capture with a 1s budget: took %v, stopped %q, names %q", took, stopped, n)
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
	captureEnvFn = func(string, Path, []string, time.Duration) ([]bundle.EnvVar, string, error) {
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
	if !strings.Contains(a.errs[0], "replay: ENVPROBE_A=… ") {
		t.Errorf("the first test's replay line lacks its variable:\n%s", a.errs[0])
	}
	if strings.Contains(b.errs[0], "ENVPROBE_A") || !strings.Contains(b.errs[0], "environment: not recorded: no log") {
		t.Errorf("the second test's report names the first's variable, or not its own failed capture:\n%s", b.errs[0])
	}
}
