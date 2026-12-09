package dsttest

import (
	"encoding/json"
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
		r := newRunner(t, opts, setup(buggy, changed))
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
	r := newRunner(t, opts, setup(true, false))
	defer r.Close()
	replayCorpus(ft, "TestX/sub", r, false)
	if got := strings.Join(ft.errs, "\n"); len(ft.errs) != len(files) || !strings.Contains(got, "drifted: the code changed since it was saved") || strings.Contains(got, "Go ") {
		t.Errorf("entries with no Go release: errors %q, want %d drifts that name no release", got, len(files))
	}
}

// Verifies: [corpus-entry-versioned]
// Fails if: a new entry lacks its version or "fingerprint"; an unnumbered
// entry's "trace" isn't read as its fingerprint; or a newer entry, a
// non-entry or one with no path is read, or fails without naming the file
// and what to do.
func TestCorpusEntryVersioned(t *testing.T) {
	data, _ := json.Marshal(newEntry(Result{Path: Path{Seed: 7}, Fingerprint: 0xab}))
	var raw map[string]any
	json.Unmarshal(data, &raw)
	if raw["version"] != float64(corpusVersion) || raw["fingerprint"] != "00000000000000ab" || raw["trace"] != nil {
		t.Errorf("a new entry is %s: want version %d and fingerprint, no trace", data, corpusVersion)
	}
	old, err := readEntry([]byte(`{"path":"7","kept":"failed: x","saved":"2026-12-01","trace":"00000000000000ab"}`))
	if err != nil || old.Fingerprint != "00000000000000ab" || old.Version != corpusVersion {
		t.Errorf("an unnumbered entry reads as %+v, %v: want its trace as the fingerprint", old, err)
	}
	for _, c := range []struct{ body, want string }{
		{fmt.Sprintf(`{"version":%d,"path":"7","fingerprint":"ab"}`, corpusVersion+1), "update go-dst-kit, or delete the file"},
		{`not json`, "delete the file"},
		{`{"version":2}`, "delete the file"},
	} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "e.json"), []byte(c.body), 0o644)
		_, err := loadCorpus(dir)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), filepath.Join(dir, "e.json")) {
			t.Errorf("an entry %s: error %v, want the file named and %q", c.body, err, c.want)
		}
	}
}

// compatExpect is a fixture directory's expect.json: what its release's
// run was, written when the fixture was generated.
type compatExpect struct {
	Test          string `json:"test"`
	Seed          uint64 `json:"seed"`
	Path          string `json:"path"`
	Fingerprint   string `json:"fingerprint"`
	Steps         uint64 `json:"steps"`
	Kind          string `json:"kind"`
	Check         string `json:"check"`
	CorpusVersion int    `json:"corpus_version"`
}

// compatDirs are the fixture directories of every release that has one
// (internal/compat/testdata/vX.Y.Z), at least one, with their expect.json.
func compatDirs(t *testing.T) map[string]compatExpect {
	t.Helper()
	dirs, _ := filepath.Glob(filepath.Join("..", "internal", "compat", "testdata", "v*"))
	if len(dirs) == 0 {
		t.Fatal("no release fixtures under internal/compat/testdata")
	}
	out := map[string]compatExpect{}
	for _, d := range dirs {
		var x compatExpect
		data, err := os.ReadFile(filepath.Join(d, "expect.json"))
		if err == nil {
			err = json.Unmarshal(data, &x)
		}
		if err != nil || x.Test == "" || x.Fingerprint == "" {
			t.Fatalf("%s: expect.json: %v (%+v)", d, err, x)
		}
		out[d] = x
	}
	return out
}

// Verifies: [corpus-entry-versioned]
// Fails if: a corpus entry an earlier release saved (the fixture
// directories of internal/compat/testdata) doesn't load with this
// release's reader, or loads with its path, fingerprint or version lost
// or newer than this release writes.
func TestCorpusEntriesOfEveryRelease(t *testing.T) {
	for d, x := range compatDirs(t) {
		entries, err := loadCorpus(filepath.Join(d, "corpus", "dst", x.Test))
		if err != nil || len(entries) != 1 {
			t.Fatalf("%s: %d entries, error %v; want its one entry to load", d, len(entries), err)
		}
		for file, e := range entries {
			if e.Path != x.Path || e.Fingerprint != x.Fingerprint || e.Version != x.CorpusVersion || e.Version > corpusVersion || e.Kit == "" {
				t.Errorf("%s: read as %+v; want path %s, fingerprint %s, version %d (up to %d)", file, e, x.Path, x.Fingerprint, x.CorpusVersion, corpusVersion)
			}
		}
	}
}
