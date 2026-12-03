package dsttest

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

type fakeT struct{ errs, logs []string }

func (f *fakeT) Helper() {}
func (f *fakeT) Errorf(format string, args ...any) {
	f.errs = append(f.errs, fmt.Sprintf(format, args...))
}
func (f *fakeT) Logf(format string, args ...any) {
	f.logs = append(f.logs, fmt.Sprintf(format, args...))
}

// A corpus entry's life: saved when a sweep fails; replayed as an exact
// failure while the code is unchanged; as a drifted failure once the code
// changes; logged (never called fixed) once a drifted run passes; and
// exact again after -dst.save refreshes it. Fails if any step reports the
// wrong thing.
func TestCorpus(t *testing.T) {
	// setup: goroutines counting; buggy always fails (this tests how
	// replays are reported, not whether a bug survives a change); changed
	// adds a goroutine, so saved paths drift.
	setup := func(buggy, changed bool) func(h *Harness) {
		return func(h *Harness) {
			n := 0
			for g := range 2 + map[bool]int{false: 0, true: 1}[changed] {
				h.Go(func(w *dst.World) {
					for range 20 {
						n++
						w.Sleep(time.Duration(1+w.Rand().IntN(3)) * time.Millisecond)
					}
					if buggy && g == 1 {
						h.Fail(fmt.Errorf("count %d", n))
					}
				})
			}
		}
	}
	opts := Options{Seeds: 40, FaultPhase: 100 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, Corpus: t.TempDir(), KeepGoing: true, inProcess: true}
	rep := Sweep(t, opts, setup(true, false))
	if len(rep.Failed) == 0 {
		t.Fatal("the bug wasn't found")
	}
	ft := &fakeT{}
	saveFailures(ft, "TestX/sub", opts, rep)
	files, _ := os.ReadDir(corpusDir(opts, "TestX/sub"))
	if len(files) != min(3, len(rep.Failed)) || len(ft.errs) > 0 {
		t.Fatalf("saved %d entries (errors %v)", len(files), ft.errs)
	}

	check := func(name string, buggy, changed, save bool, wantErr, wantLog string) {
		t.Helper()
		ft := &fakeT{}
		r := NewRunner(t, opts, setup(buggy, changed))
		defer r.Close()
		replayCorpus(ft, "TestX/sub", r, save)
		got := strings.Join(ft.errs, "\n")
		if wantErr == "" && got != "" || wantErr != "" && (len(ft.errs) != len(files) || !strings.Contains(got, wantErr)) {
			t.Errorf("%s: errors %q, want %d mentioning %q", name, got, len(files), wantErr)
		}
		if logs := strings.Join(ft.logs, "\n"); wantLog != "" && !strings.Contains(logs, wantLog) {
			t.Errorf("%s: logs %q, want %q", name, logs, wantLog)
		}
	}
	check("unchanged", true, false, false, "fails (an exact replay)", "")
	check("changed", true, true, false, "fails (drifted", "")
	check("fixed", false, true, false, "", "passes, but drifted")
	check("refreshed", false, true, true, "", "")
	check("after refresh", false, true, false, "", "passes, an exact replay")

	// Saved by another Go release: a drift says so (replay is exact only on
	// the same Go and kit), and an entry that says nothing is read as before.
	for _, f := range files {
		file := filepath.Join(corpusDir(opts, "TestX/sub"), f.Name())
		data, err := os.ReadFile(file)
		if err != nil || !strings.Contains(string(data), `"go": "`+runtime.Version()+`"`) {
			t.Fatalf("%s doesn't record the Go release (%v):\n%s", f.Name(), err, data)
		}
		os.WriteFile(file, []byte(strings.Replace(string(data), `"go": "`+runtime.Version()+`"`, `"go": "go1.0"`, 1)), 0o644)
	}
	check("upgraded", true, false, false, "drifted: Go go1.0 -> "+runtime.Version()+" since it was saved", "")
	// An entry with no Go release (saved before entries recorded one): its
	// drift is the code's, with no release named.
	for _, f := range files {
		file := filepath.Join(corpusDir(opts, "TestX/sub"), f.Name())
		data, _ := os.ReadFile(file)
		without := regexp.MustCompile(`(?m)^\s*"go": "go1\.0",?\n`).ReplaceAll(data, nil)
		if len(without) == len(data) {
			t.Fatalf("%s: no \"go\" line to remove:\n%s", f.Name(), data)
		}
		os.WriteFile(file, without, 0o644)
	}
	ft = &fakeT{}
	r := NewRunner(t, opts, setup(true, false))
	defer r.Close()
	replayCorpus(ft, "TestX/sub", r, false)
	if got := strings.Join(ft.errs, "\n"); len(ft.errs) != len(files) || !strings.Contains(got, "drifted: the code changed since it was saved") || strings.Contains(got, "Go ") {
		t.Errorf("entries with no Go release: errors %q, want %d drifts that name no release", got, len(files))
	}
}
