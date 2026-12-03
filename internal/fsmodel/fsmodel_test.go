package fsmodel_test

import (
	"math/rand/v2"
	"runtime"
	"testing"

	"github.com/prince776/go-dst-kit/internal/fsmodel"
	"github.com/prince776/go-dst-kit/realworld"
)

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
		fsys := realworld.New(realworld.Options{Dir: t.TempDir()}).FS()
		r := rand.New(rand.NewPCG(seed, 1))
		if err := fsmodel.Differential(fsys, fsmodel.Platform(runtime.GOOS), r.IntN, 80, seed%4 == 0, seen); err != nil {
			t.Fatalf("seed %d, the operating system (%s): %v", seed, runtime.GOOS, err)
		}
	}
	for _, kind := range fsmodel.Kinds {
		if seen[string(kind)+" ok"] < 20 || seen[string(kind)+" failed"] < 5 && !neverFails[kind] {
			t.Errorf("%s: %d succeeded, %d failed; want 20 or more successes and 5 or more failures", kind, seen[string(kind)+" ok"], seen[string(kind)+" failed"])
		}
	}
	t.Logf("%v", seen)
}

// neverFails are the operations with no failure to generate.
var neverFails = map[fsmodel.Kind]bool{fsmodel.RemoveAll: true, fsmodel.Unlock: true, fsmodel.Preallocate: runtime.GOOS == "darwin",
	fsmodel.Name: true, fsmodel.FreeSpace: true, fsmodel.Glob: true, fsmodel.HReadDir: true}

// Verifies: [model-is-the-os]
// FuzzModelIsTheOS is TestModelIsTheOS with the operations chosen by the
// fuzzer's bytes: up to 200 of them on a real directory.
func FuzzModelIsTheOS(f *testing.F) {
	if runtime.GOOS == "windows" {
		f.Skip("the model is POSIX's")
	}
	for seed := uint64(1); seed <= 8; seed++ {
		r := rand.New(rand.NewPCG(seed, 2))
		data := make([]byte, 400)
		for i := range data {
			data[i] = byte(r.IntN(256))
		}
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		fsys := realworld.New(realworld.Options{Dir: t.TempDir()}).FS()
		b := &fsmodel.Bytes{Data: data}
		if err := fsmodel.Differential(fsys, fsmodel.Platform(runtime.GOOS), b.IntN, min(len(data)/2, 200), len(data)%4 == 0, nil); err != nil {
			t.Fatalf("the operating system (%s): %v", runtime.GOOS, err)
		}
	})
}
