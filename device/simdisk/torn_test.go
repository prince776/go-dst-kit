package simdisk_test

import (
	"maps"
	"os"
	"slices"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// tornAfter is what a crash leaves of a file holding 12 durable bytes
// ("aaaabbbbcccc", pages of 4) after one unsynced write of data at off,
// for each of 300 seeds, on a disk of opts: the contents seen.
func tornAfter(t *testing.T, opts testOpts, off int64, data string) map[string]bool {
	t.Helper()
	opts.PageSize = 4
	seen := map[string]bool{}
	for seed := uint64(1); seed <= 300; seed++ {
		sim := newSim(seed, opts)
		disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: opts.disk()})
		res := sim.Run(func(*dst.World) {
			fsys := disk.World.FS()
			f, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			f.Write([]byte("aaaabbbbcccc"))
			if err := f.Sync(); err != nil {
				t.Fatal(err)
			}
			dst.SyncDir(fsys, ".")
			f.WriteAt([]byte(data), off)
			disk.Crash()
			disk.PowerOn()
			b, err := dst.ReadFile(disk.World.FS(), "f")
			if err != nil {
				t.Fatal(err)
			}
			seen[string(b)] = true
		})
		if res.Err != nil {
			t.Fatalf("seed %d: %v", seed, res.Err)
		}
	}
	return seen
}

// Verifies: [torn-at-pages]
// Fails if: with disk.torn, one unsynced write over durable bytes and
// past the file's end (10 bytes over bytes 2..11 and 4 appended, pages of
// 4) is left after a crash as anything but: not at all, whole, its
// overwriting part up to a page boundary (2 or 6 bytes of it) or all of
// its overwriting part with nothing appended (10 bytes); or any of those
// six never happens in 300 seeds; or a write inside one page, or one that
// only appends, is ever left in part. And with disk.torn-bytes: fails if
// a cut inside a page, or part of an append, never happens.
func TestTornAtPages(t *testing.T) {
	const old = "aaaabbbbcccc"
	torn := testOpts{TornWriteProb: 0.7}
	// The write: "WWWWWWWWWWXXXX" at 2, over aa bbbb cccc and 4 past the end.
	want := []string{
		old,                // lost
		"aaWWWWWWWWWWXXXX", // whole
		"aaWWbbbbcccc",     // to the first page boundary
		"aaWWWWWWcccc",     // to the second
		"aaWWWWWWWWWW",     // all it overwrote, nothing appended
	}
	got := tornAfter(t, torn, 2, "WWWWWWWWWWXXXX")
	if !slices.Equal(slices.Sorted(maps.Keys(got)), slices.Sorted(slices.Values(want))) {
		t.Errorf("disk.torn, an overwrite that also appends: a crash left %q; want exactly %q", slices.Sorted(maps.Keys(got)), slices.Sorted(slices.Values(want)))
	}
	if got := tornAfter(t, torn, 5, "WW"); len(got) != 2 || !got[old] || !got["aaaabWWbcccc"] {
		t.Errorf("disk.torn, a write inside one page: a crash left %q; want it whole or not at all", slices.Sorted(maps.Keys(got)))
	}
	if got := tornAfter(t, torn, 12, "XXXXXXXXXX"); len(got) != 2 || !got[old] || !got[old+"XXXXXXXXXX"] {
		t.Errorf("disk.torn, an append: a crash left %q; want it whole or not at all", slices.Sorted(maps.Keys(got)))
	}
	bytes := testOpts{TornBytesProb: 0.7}
	if got := tornAfter(t, bytes, 5, "WW"); !got["aaaabWbbcccc"] {
		t.Errorf("disk.torn-bytes, a write inside one page: a crash never left one byte of it (%q)", slices.Sorted(maps.Keys(got)))
	}
	got = tornAfter(t, bytes, 12, "XXXXXXXXXX")
	part := false
	for s := range got {
		part = part || len(s) > len(old) && len(s) < len(old)+10
	}
	if !part {
		t.Errorf("disk.torn-bytes, an append: a crash never left part of it (%q)", slices.Sorted(maps.Keys(got)))
	}
}
