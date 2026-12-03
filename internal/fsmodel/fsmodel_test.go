package fsmodel_test

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/internal/fsmodel"
	"github.com/prince776/go-dst-kit/realworld"
)

// osTree is dir's names and contents, as Sequential.Tree prints them.
func osTree(t *testing.T, dir string) string {
	var lines []string
	filepath.Walk(dir, func(path string, fi os.FileInfo, err error) error {
		rel, _ := filepath.Rel(dir, path)
		switch {
		case err != nil:
			t.Fatal(err)
		case rel == ".":
		case fi.IsDir():
			lines = append(lines, filepath.ToSlash(rel)+"/\n")
		default:
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, filepath.ToSlash(rel)+" "+strconv.Quote(string(data))+"\n")
		}
		return nil
	})
	sort.Strings(lines)
	return strings.Join(lines, "")
}

// Verifies: [model-is-the-os]
// Fails if: for any of 300 random sequences of 60 operations (two
// clients' worth of handles, every kind of operation), the model's result
// for an operation isn't the operating system's on a real directory, or
// the directory's final tree isn't the model's: the reference model the
// simulated disk is checked against would be wrong about POSIX. Against
// vacuity: every kind of operation must both succeed and fail somewhere,
// except Sync and ReadDir's failures.
func TestModelIsTheOS(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the model is POSIX's")
	}
	seen := map[string]int{}
	for seed := uint64(1); seed <= 300; seed++ {
		dir := t.TempDir()
		fsys := realworld.New(realworld.Options{Dir: dir}).FS()
		r := rand.New(rand.NewPCG(seed, 1))
		model, hs := fsmodel.NewSequential(), fsmodel.Handles{}
		gens := []*fsmodel.Gen{{IntN: r.IntN, Client: "A"}, {IntN: r.IntN, Client: "B"}}
		var trace []string
		if seed%4 != 0 { // most runs start with the directories there
			for _, d := range fsmodel.Dirs {
				in := fsmodel.In{Kind: fsmodel.Mkdir, Path: d}
				if got, want := fsmodel.Run(fsys, hs, in), model.Step(in); got != want {
					t.Fatalf("%s: the operating system returned %q, the model %q", in, got, want)
				}
			}
		}
		for i := range 60 {
			g := gens[r.IntN(2)]
			g.Shared = nil
			if other := gens[0]; i > 20 { // later on, each uses the other's handles too
				if g == other {
					other = gens[1]
				}
				g.Shared = other.Own()
			}
			in := g.Next()
			got, want := fsmodel.Run(fsys, hs, in), model.Step(in)
			g.Did(in, got)
			trace = append(trace, in.String()+" -> "+got.String())
			if got != want {
				t.Fatalf("seed %d, on %s: the operating system returned %q, the model %q, after:\n  %s", seed, runtime.GOOS, got, want, strings.Join(trace[max(0, len(trace)-25):], "\n  "))
			}
			ok := "ok"
			if got.Err != "" {
				ok = "failed"
			}
			seen[string(in.Kind)+" "+ok]++
		}
		for _, f := range hs {
			f.Close()
		}
		if got, want := osTree(t, dir), model.Tree(); got != want {
			t.Fatalf("seed %d: the directory is\n%s\nthe model's\n%s\nafter:\n  %s", seed, got, want, strings.Join(trace, "\n  "))
		}
	}
	for _, kind := range []fsmodel.Kind{fsmodel.Open, fsmodel.Write, fsmodel.WriteAt, fsmodel.Read, fsmodel.ReadAt, fsmodel.Seek, fsmodel.Truncate, fsmodel.Sync, fsmodel.Close, fsmodel.Fstat, fsmodel.Stat, fsmodel.Mkdir, fsmodel.Remove, fsmodel.Rename, fsmodel.Link, fsmodel.ReadDir} {
		if seen[string(kind)+" ok"] < 20 || seen[string(kind)+" failed"] < 20 && kind != fsmodel.ReadDir {
			t.Errorf("%s: %d succeeded, %d failed; want 20 or more of each", kind, seen[string(kind)+" ok"], seen[string(kind)+" failed"])
		}
	}
	t.Logf("%v", seen)
}
