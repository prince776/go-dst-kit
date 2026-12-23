package dsttest

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/bundle"
)

const replayBundleHelperEnv = "REPLAYBUNDLE_HELPER"

var replayBundleSetups int // process-wide: a second run here is another run

// TestReplayBundleHelper is what TestReplayWritesBundle replays: seed 3
// fails. Its history depends on how often its setup ran in this process
// (but in "sweep" mode), so only a rerun in a fresh process reproduces it.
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
		if os.Getenv(replayBundleHelperEnv) == "sweep" {
			n = 1 // a sweep's bundle: its rerun must match a later run of a worker
		}
		h.Go(func(w *dst.World) {
			_ = os.Getenv("replay.helper-name") // no shell can assign it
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

// Verifies: [bundle-withholds-values]
// Fails if: a file of a written bundle holds the value of a flag of the
// test's own or of -ldflags, the manifest doesn't name them, or the line
// printed to the terminal loses the values.
func TestBundleWithholdsFlagValues(t *testing.T) {
	needWorkers(t)
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go command to build with -ldflags")
	}
	const token, key = "hunter2-planted", "s3cr3t-planted"
	for _, how := range [][]string{nil, {"-dst.seed=3"}} { // a sweep's bundle, a replay's
		dir := t.TempDir()
		args := append([]string{"test", "-count=1", "-ldflags=-X main.apiKey=" + key, "-run=^TestReplayBundleHelper$", ".",
			"-dst.bundle=" + dir, "-replayhelper.bug=" + token}, how...)
		cmd := exec.Command("go", args...)
		mode := "1"
		if len(how) == 0 {
			mode = "sweep"
		}
		cmd.Env = append(os.Environ(), replayBundleHelperEnv+"="+mode)
		out, _ := cmd.CombinedOutput()
		if len(how) == 0 && (!strings.Contains(string(out), "-replayhelper.bug="+token) || !strings.Contains(string(out), key)) {
			t.Fatalf("the printed replay line lost the values:\n%s", out)
		}
		var manifest bundle.Manifest
		files := 0
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.HasSuffix(path, ".gz") {
				z, err := gzip.NewReader(bytes.NewReader(data))
				if err != nil {
					return err
				}
				if data, err = io.ReadAll(z); err != nil {
					return err
				}
			}
			files++
			for _, v := range []string{token, key} {
				if bytes.Contains(data, []byte(v)) {
					t.Errorf("%v: %s holds %q", how, filepath.Base(path), v)
				}
			}
			if d.Name() == "manifest.json" {
				return json.Unmarshal(data, &manifest)
			}
			return nil
		})
		if err != nil || files < 4 {
			t.Fatalf("%v: %d files in the bundle, %v\n%s", how, files, err, out)
		}
		if want := []string{"-ldflags", "-replayhelper.bug"}; !slices.Equal(manifest.Withheld, want) {
			t.Errorf("%v: the manifest withholds %q, want %q", how, manifest.Withheld, want)
		}
	}
}

// Verifies: [bundle-names-env] (a name no shell can assign)
// Fails if: a set variable the replay line can't carry is dropped from a
// sweep's report without being named, or its value is shown.
func TestUnassignableVariableIsNamed(t *testing.T) {
	needWorkers(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestReplayBundleHelper$", "-test.count=1", "-test.v", "-dst.bundle=off")
	cmd.Env = append(os.Environ(), replayBundleHelperEnv+"=sweep", "replay.helper-name=planted-value")
	out, _ := cmd.CombinedOutput()
	if !strings.Contains(string(out), `the run also read "replay.helper-name", which no shell can assign`) || strings.Contains(string(out), "planted-value") {
		t.Errorf("the report:\n%s", out)
	}
}
