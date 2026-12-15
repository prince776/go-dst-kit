package dsttest

import (
	"flag"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/internal/bundle"
)

// callsTB is a fakeTB that keeps what it logs.
type callsTB struct {
	fakeTB
	logs []string
}

func (l *callsTB) Logf(format string, args ...any) {
	l.logs = append(l.logs, fmt.Sprintf(format, args...))
}

// firstBundleDir is the bundle directory a failing Run's report printed.
func firstBundleDir(t *testing.T, errs []string) string {
	t.Helper()
	if len(errs) == 0 {
		t.Fatal("the sweep didn't fail")
	}
	for _, e := range errs {
		if _, rest, ok := strings.Cut(e, "\nbundle: "); ok {
			dir, _, _ := strings.Cut(rest, " (dst explain")
			return dir
		}
	}
	t.Fatalf("no bundle line:\n%s", strings.Join(errs, "\n"))
	return ""
}

// Verifies: [one-replay-one-run]
// A test that calls Run twice, both failing: the second call's bundle is
// in a directory of its own (TEST#2, never the first's), its manifest's
// run is 2 (the first's 1) and its replay line carries -dst.run=2 (the
// first's has no -dst.run). With -dst.run=2 the first call returns at
// once with a log line naming the flag, and the second plays its seeds as
// it did without the flag: the same failing seed with the same
// fingerprint. A Sweep before the Run counts as call 1, so the Run is 2.
// Fails if two Runs in one test write one bundle directory (a replay
// would play both), a replay line lacks the call, the flag doesn't skip
// the other call, the skipped call isn't said in the log, or the call
// that is left changes its run.
func TestRunCallsAreNumbered(t *testing.T) {
	base := withBundleDir(t)
	var first, second callsTB
	first.TB, second.TB = t, t
	r1 := Run(&first, countingOpts, counting)
	r2 := Run(&second, countingOpts, counting)
	if len(r1.Failed) == 0 || len(r2.Failed) == 0 {
		t.Fatal("the sweeps didn't both fail")
	}
	d1, d2 := firstBundleDir(t, first.errs), firstBundleDir(t, second.errs)
	if d1 == d2 || strings.Contains(filepath.Base(filepath.Dir(d1)), "#") || !strings.HasSuffix(filepath.Base(filepath.Dir(d2)), "#2") {
		t.Errorf("the calls' bundles: %s and %s, want the second under TEST#2", d1, d2)
	}
	b1, err1 := bundle.Read(d1)
	b2, err2 := bundle.Read(d2)
	if err1 != nil || err2 != nil {
		t.Fatalf("%v %v (bundles under %s)", err1, err2, base)
	}
	if b1.Manifest.Run != 1 || b2.Manifest.Run != 2 {
		t.Errorf("manifests' run = %d and %d, want 1 and 2", b1.Manifest.Run, b2.Manifest.Run)
	}
	if strings.Contains(b1.Manifest.Replay, "-dst.run") || !strings.HasSuffix(b2.Manifest.Replay, " -dst.run=2") && !strings.Contains(b2.Manifest.Replay, " -dst.run=2 ") {
		t.Errorf("replay lines: %q and %q, want -dst.run=2 on the second alone", b1.Manifest.Replay, b2.Manifest.Replay)
	}
	if !strings.Contains(second.errs[0], "-dst.run=2") || strings.Contains(first.errs[0], "-dst.run") {
		t.Errorf("reports' replay lines:\n%s\n%s", first.errs[0], second.errs[0])
	}

}

// setRunFlag sets -dst.run for the rest of the test (set by flag.Set, so
// the workers, which inherit the flags that were set, get it too).
func setRunFlag(t *testing.T, v string) {
	t.Helper()
	if err := flag.Set("dst.run", v); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { flag.Set("dst.run", "0") })
}

// Verifies: [one-replay-one-run]
// With -dst.run=2, the first of a test's two Run calls returns at once
// with one log line naming the flag and no run, and the second plays its
// seeds as it would alone: its failing seed has the fingerprint a plain
// replay of that path has. Fails if the flag leaves the first call
// running, the skip is silent, or the call left changes its run.
func TestDstRunPicksTheCall(t *testing.T) {
	withBundleDir(t)
	setRunFlag(t, "2")
	var a, b callsTB
	a.TB, b.TB = t, t
	skipped := Run(&a, countingOpts, counting)
	kept := Run(&b, countingOpts, counting)
	if skipped.Runs != 0 || len(a.errs) != 0 || len(a.logs) != 1 || !strings.Contains(a.logs[0], "-dst.run=2") {
		t.Errorf("the skipped call: %d runs, errors %v, log %q; want none run and one log line naming -dst.run=2", skipped.Runs, a.errs, a.logs)
	}
	if len(kept.Failed) == 0 {
		t.Fatal("the kept call didn't fail")
	}
	alone := RunPath(kept.Failed[0].Path, countingOpts, counting, nil)
	if kept.Failed[0].Fingerprint != alone.Fingerprint {
		t.Errorf("the kept call's failing seed %v has fingerprint %016x, played alone %016x", kept.Failed[0].Path, kept.Failed[0].Fingerprint, alone.Fingerprint)
	}
}

// Verifies: [one-replay-one-run]
// A Sweep counts as a call: with -dst.run=2 a Sweep followed by a Run
// skips the Sweep and plays the Run. Fails if the Sweep isn't numbered.
func TestDstRunCountsSweep(t *testing.T) {
	withBundleDir(t)
	setRunFlag(t, "2")
	var a, b callsTB
	a.TB, b.TB = t, t
	if s := Sweep(&a, countingOpts, counting); s.Runs != 0 || len(a.logs) != 1 {
		t.Errorf("the Sweep before the Run, with -dst.run=2: %d runs, log %q; want it skipped", s.Runs, a.logs)
	}
	if r := Run(&b, countingOpts, counting); r.Runs == 0 {
		t.Errorf("the Run after the Sweep, with -dst.run=2, was skipped")
	}
}
