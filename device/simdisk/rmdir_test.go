package simdisk_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// movedOut makes d/e/important durable, moves it to dest, removes d/e and
// d, makes d again, syncs (sync: "file" fsyncs a new file in the new d,
// "root" the root directory, "" nothing), loses power, and returns what
// dest and the old name hold ("-": nothing).
func movedOut(t *testing.T, seed uint64, opts testOpts, dest, sync string) (atDest, atOld string) {
	t.Helper()
	onDisk(t, seed, opts, func(fsys dst.FS, _ *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
		must := func(err error) { check(err == nil, "%v", err) }
		put := func(name string, sync bool) {
			f, err := fsys.OpenFile(name, os.O_CREATE|os.O_WRONLY, 0o644)
			must(err)
			_, err = f.Write([]byte("v"))
			must(err)
			if sync {
				must(f.Sync())
			}
			must(f.Close())
		}
		must(fsys.MkdirAll("d/e", 0o755))
		must(fsys.Mkdir("keep", 0o755))
		put("d/e/important", true)
		for _, dir := range []string{"d/e", "d", "keep", "."} {
			must(dst.SyncDir(fsys, dir))
		}
		if dir := path.Dir(dest); dir != "." {
			must(fsys.MkdirAll(dir, 0o755))
		}
		must(fsys.Rename("d/e/important", dest))
		must(fsys.Remove("d/e"))
		must(fsys.Remove("d"))
		must(fsys.Mkdir("d", 0o755))
		switch sync {
		case "file":
			put("d/new", true)
		case "root":
			must(dst.SyncDir(fsys, "."))
		}
		powerLoss()
		read := func(name string) string {
			b, err := dst.ReadFile(fsys, name)
			if errors.Is(err, fs.ErrNotExist) {
				return "-"
			}
			must(err)
			return string(b)
		}
		atDest, atOld = read(dest), read("d/e/important")
	})
	return atDest, atOld
}

// Verifies: [removal-keeps-moves]
// Fails if: after a Sync that makes the removal of an emptied directory
// durable, a power loss leaves the file moved out of it anywhere but at
// its new name; if without that Sync one leaves it at neither name; or,
// the negative case, without that Sync the move is never lost (the test
// couldn't tell).
func TestRemovalKeepsMoves(t *testing.T) {
	for _, c := range []struct {
		opts       testOpts
		dest, sync string
	}{
		// A file's Sync: to the root, a durable directory, new ones.
		{testOpts{}, "important", "file"},
		{testOpts{}, "keep/important", "file"},
		{testOpts{}, "sub/deep/important", "file"},
		{testOpts{Ordered: true}, "important", "file"},
		{testOpts{UnorderedDirs: true}, "important", "file"},
		{testOpts{UnorderedDirs: true}, "sub/deep/important", "file"},
		// A directory's Sync, which the move to keep or sub/deep doesn't
		// change.
		{testOpts{}, "keep/important", "root"},
		{testOpts{UnorderedDirs: true}, "keep/important", "root"},
		{testOpts{UnorderedDirs: true}, "sub/deep/important", "root"},
		{testOpts{UnorderedDirs: true, StrictFsync: true}, "keep/important", "root"},
	} {
		what := fmt.Sprintf("%+v, to %s, %s sync", c.opts, c.dest, c.sync)
		lost := 0
		for seed := range uint64(100) {
			if at, old := movedOut(t, seed, c.opts, c.dest, c.sync); at != "v" || old != "-" {
				t.Fatalf("%s, seed %d: %s holds %q, the old name %q", what, seed, c.dest, at, old)
			}
			at, old := movedOut(t, seed, c.opts, c.dest, "")
			if at != "v" && old != "v" {
				t.Fatalf("%s, seed %d: no sync, and the file is at neither name", what, seed)
			}
			if at != "v" {
				lost++
			}
		}
		if lost == 0 {
			t.Fatalf("%s: without the sync the move was never lost: the test can't tell", what)
		}
	}
}
