package dsttest

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/bundle"
)

const replayBundleHelperEnv = "REPLAYBUNDLE_HELPER"

var replayBundleSetups int // process-wide: a second run here is another run

// TestReplayBundleHelper is what TestReplayWritesBundle replays: seed 3
// fails. Its history depends on how often its setup ran in this process,
// so only a rerun in a fresh process reproduces it.
//
// Verifies: [replay-writes-bundle] (the test replayed)
// Fails if: seed 3 passes (its replay then has no bundle to write).
func TestReplayBundleHelper(t *testing.T) {
	if os.Getenv(replayBundleHelperEnv) == "" {
		t.Skip("run by TestReplayWritesBundle")
	}
	Run(t, Options{Seeds: 4, FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}, func(h *Harness) {
		replayBundleSetups++
		n := replayBundleSetups
		h.Go(func(w *dst.World) {
			for range n {
				w.Sleep(time.Millisecond)
			}
			if h.Seed() == 3 {
				h.Failf("seed three")
			}
		})
	})
}

// Verifies: [replay-writes-bundle]
// Fails if: replaying a failing seed writes no bundle, or one of another
// run than the replay's, or doesn't say where it is, or leaves out the
// variables the replay read; or a passing replay, or one with bundles off,
// writes one.
func TestReplayWritesBundle(t *testing.T) {
	needWorkers(t)
	replay := func(args ...string) (string, string) {
		t.Helper()
		dir := t.TempDir()
		args = append([]string{"-test.run=^TestReplayBundleHelper$", "-test.count=1", "-test.v", "-dst.bundle=" + dir}, args...)
		cmd := exec.Command(os.Args[0], args...)
		cmd.Env = append(os.Environ(), replayBundleHelperEnv+"=1")
		out, _ := cmd.CombinedOutput()
		return string(out), dir
	}
	out, dir := replay("-dst.seed=3")
	where := regexp.MustCompile(`(?m)^\s*bundle: (.+) \(dst explain `).FindStringSubmatch(out)
	if where == nil || !strings.HasPrefix(where[1], dir+string(filepath.Separator)) {
		t.Fatalf("a failing replay doesn't say where its bundle is:\n%s", out)
	}
	b, err := bundle.Read(where[1])
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	m := b.Manifest
	if !strings.Contains(out, "trace: "+m.Fingerprint) || m.Seed != 3 || !strings.Contains(m.Failure.Message, "seed three") {
		t.Errorf("the bundle is of seed %d, %s, %q; the replay:\n%s", m.Seed, m.Fingerprint, m.Failure.Message, out)
	}
	if !strings.Contains(bundle.EnvPrefix(m.Env), replayBundleHelperEnv) {
		t.Errorf("the bundle names no %s: %+v", replayBundleHelperEnv, m.Env)
	}
	for _, args := range [][]string{{"-dst.seed=2"}, {"-dst.seed=3", "-dst.bundle=off"}} {
		out, dir := replay(args...)
		if left, _ := os.ReadDir(dir); len(left) != 0 || strings.Contains(out, "bundle: ") {
			t.Errorf("%v wrote a bundle:\n%s", args, out)
		}
	}
}
