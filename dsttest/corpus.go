package dsttest

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

var (
	flagSave   = flag.Bool("dst.save", false, "save failing paths to the corpus (testdata/dst), and refresh drifted entries")
	flagCorpus = flag.Bool("dst.corpus", true, "replay the corpus before sweeping")
)

// logger is the part of testing.TB the corpus reports through.
type logger interface {
	Helper()
	Errorf(string, ...any)
	Logf(string, ...any)
}

// corpusEntry is one saved path: a run that failed, kept so later runs of
// the test replay it first. It is a starting point, not a regression test:
// once the code changes the same path may play differently (it drifts),
// and a drifted entry that passes proves nothing about the bug it found.
type corpusEntry struct {
	// Version is the entry's format (corpusVersion); an entry from before
	// formats were numbered has none, and spells Fingerprint "trace".
	Version     int      `json:"version"`
	Path        string   `json:"path"`
	Kept        string   `json:"kept"`            // why: the failure, its first line
	Saved       string   `json:"saved"`           // the date it was saved or refreshed
	Fingerprint string   `json:"fingerprint"`     // the run's then: the same one now is an exact replay
	Trace       string   `json:"trace,omitempty"` // an unnumbered entry's Fingerprint
	Checkpoints []string `json:"checkpoints,omitempty"`
	// Go and Kit are the Go release and go-dst-kit version that saved it:
	// replay is exact only on the same ones (site/reference/compatibility.md), so a
	// drift after an upgrade says which changed.
	Go  string `json:"go,omitempty"`
	Kit string `json:"kit,omitempty"`
}

// kitVersion is the go-dst-kit module's version in this binary: "(devel)"
// in the kit's own tests or under a replace, "" if unknown.
func kitVersion() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	if bi.Main.Path == "github.com/prince776/go-dst-kit" {
		return bi.Main.Version
	}
	for _, d := range bi.Deps {
		if d.Path == "github.com/prince776/go-dst-kit" {
			if d.Replace != nil {
				return "(devel)"
			}
			return d.Version
		}
	}
	return ""
}

// corpusDir is where test's entries live: testdata/dst/<test name>, a
// subtest in a directory of its own.
func corpusDir(opts Options, test string) string {
	root := opts.Corpus
	if root == "" {
		root = filepath.Join("testdata", "dst")
	}
	return filepath.Join(append([]string{root}, strings.Split(test, "/")...)...)
}

func entryFile(dir, path string) string {
	h := fnv.New64a()
	h.Write([]byte(path))
	return filepath.Join(dir, fmt.Sprintf("%016x.json", h.Sum64()))
}

// corpusVersion is the format of the entries this version writes, and the
// newest it reads.
const corpusVersion = 2

// readEntry parses a corpus entry, or says what's wrong with it and what
// to do ([corpus-entry-versioned]).
func readEntry(data []byte) (corpusEntry, error) {
	var e corpusEntry
	if err := json.Unmarshal(data, &e); err != nil {
		return e, fmt.Errorf("not a corpus entry go-dst-kit can read (%v): delete the file (-dst.save saves a failing seed again)", err)
	}
	switch {
	case e.Version > corpusVersion:
		return e, fmt.Errorf("saved by a newer go-dst-kit (entry format %d; this one reads up to %d): update go-dst-kit, or delete the file", e.Version, corpusVersion)
	case e.Version == 0: // the unnumbered format: the fingerprint is "trace"
		e.Fingerprint, e.Trace, e.Version = e.Trace, "", corpusVersion
	}
	if e.Path == "" {
		return e, fmt.Errorf("an entry with no path: delete the file (-dst.save saves a failing seed again)")
	}
	return e, nil
}

func loadCorpus(dir string) (map[string]corpusEntry, error) {
	out := map[string]corpusEntry{}
	files, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			return nil, err
		}
		e, err := readEntry(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Join(dir, f.Name()), err)
		}
		out[filepath.Join(dir, f.Name())] = e
	}
	return out, nil
}

func newEntry(r Result) corpusEntry {
	e := corpusEntry{Version: corpusVersion, Path: r.Path.String(), Saved: time.Now().Format("2006-01-02"), Fingerprint: fmt.Sprintf("%016x", r.Fingerprint), Go: runtime.Version(), Kit: kitVersion()}
	if r.Err != nil {
		e.Kept = "failed: " + strings.SplitN(r.Err.Error(), "\n", 2)[0]
	}
	for _, c := range r.checkpoints {
		e.Checkpoints = append(e.Checkpoints, fmt.Sprintf("%016x", c))
	}
	return e
}

func writeEntry(file string, e corpusEntry) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(e, "", "  ")
	return os.WriteFile(file, append(data, '\n'), 0o644)
}

// upgraded says what of Go and the kit differs from the entry's ("Go
// go1.25.0 -> go1.26.1"), "" if neither (or the entry doesn't say).
func upgraded(e corpusEntry) string {
	var ch []string
	if e.Go != "" && e.Go != runtime.Version() {
		ch = append(ch, "Go "+e.Go+" -> "+runtime.Version())
	}
	if k := kitVersion(); e.Kit != "" && k != "" && e.Kit != k {
		ch = append(ch, "go-dst-kit "+e.Kit+" -> "+k)
	}
	return strings.Join(ch, " and ")
}

// diverged is the first checkpoint step where r's run left the entry's,
// or "" if the checkpoints don't say.
func diverged(e corpusEntry, r Result, every uint64) string {
	for i, c := range r.checkpoints {
		if i >= len(e.Checkpoints) || fmt.Sprintf("%016x", c) != e.Checkpoints[i] {
			if i == 0 {
				return "before step " + fmt.Sprint(every)
			}
			return fmt.Sprintf("between steps %d and %d", uint64(i)*every, uint64(i+1)*every)
		}
	}
	return ""
}

// replayCorpus replays test's saved entries: a failing one fails the test
// (exact, or drifted if the code changed since), a drifted one that passes
// is logged. With save, drifted entries get the current trace.
func replayCorpus(t logger, test string, run *runner, save bool) {
	t.Helper()
	dir := corpusDir(run.opts, test)
	entries, err := loadCorpus(dir)
	if err != nil {
		t.Errorf("dsttest: corpus: %v", err)
		return
	}
	// The entries' paths, run together; then each, in order.
	var files []string
	var paths []Path
	for _, file := range slices.Sorted(mapsKeys(entries)) {
		p, err := ParsePath(entries[file].Path)
		if err != nil {
			t.Errorf("dsttest: corpus %s: its path %q doesn't parse (%v): delete the file (-dst.save saves a failing seed again)", file, entries[file].Path, err)
			continue
		}
		files, paths = append(files, file), append(paths, p)
	}
	results := run.Run(paths, variant{})
	for k, file := range files {
		e, p, r := entries[file], paths[k], results[k]
		exact := fmt.Sprintf("%016x", r.Fingerprint) == e.Fingerprint
		how := "an exact replay"
		if !exact {
			how = "drifted: the code changed since it was saved " + e.Saved
			if up := upgraded(e); up != "" {
				how = "drifted: " + up + " since it was saved " + e.Saved + " (replay is exact only on the same ones), or the code changed"
			}
			if d := diverged(e, r, 1000); d != "" {
				how += ", and the run left it " + d
			}
		}
		switch {
		case r.Err != nil:
			t.Errorf("corpus entry %s fails (%s): %v\nkept for: %s\nreplay: %s", e.Path, how, r.Err, e.Kept, replayCommand(test, run.opts.call, p, r.detection))
		case !exact:
			t.Logf("corpus entry %s passes, but %s (not evidence the bug it found is fixed); -dst.save refreshes it", e.Path, how)
		default:
			t.Logf("corpus entry %s passes, %s: was the failure it found (%s) fixed only in the checks?", e.Path, how, e.Kept)
		}
		if save && !exact {
			ne := newEntry(r)
			ne.Kept = e.Kept
			if err := writeEntry(file, ne); err != nil {
				t.Errorf("dsttest: corpus: %v", err)
			}
		}
	}
}

// saveFailures adds the sweep's failing paths to the corpus (the first
// few, as Run reports them).
func saveFailures(t logger, test string, opts Options, rep Report) {
	t.Helper()
	dir := corpusDir(opts, test)
	for i, r := range rep.Failed {
		if i == 3 {
			break
		}
		file := entryFile(dir, r.Path.String())
		if _, err := os.Stat(file); err == nil {
			continue
		}
		if err := writeEntry(file, newEntry(r)); err != nil {
			t.Errorf("dsttest: corpus: %v", err)
			continue
		}
		t.Logf("saved %s to the corpus: %s", r.Path, file)
	}
}

func mapsKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}
