package simdisk_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// durable is what a crash must and must not leave of one name, kept by
// the test from the operations it made and nothing else: the bounds of
// the fault specification (site/reference/fault-spec.md), written from
// that table and not from the disk's code. It knows no crash rule of the
// disk's (no pending list, no page, no mode): only what POSIX promises.
type durable struct {
	// everAt[i] are the bytes any write ever put at offset i of any file
	// that had this name; a crash may leave one of them there, or zero.
	everAt []map[byte]bool
	// The current file of this name (exists), as the program last saw it.
	exists  bool
	content []byte
	// What the last successful fsync of the current file covered:
	// synced[i] is true while byte i is as that fsync left it (no write
	// or truncate touched it since), and sizes are every size the file
	// has had since (the fsync's own first).
	fsynced bool
	synced  []bool
	sizes   []int
	// nameDurable: an fsync that covers the name came after its last
	// create (its directory's; or, unless fsync is strict, the file's
	// own), so the name must be there if the directories above it are.
	// goneDurable: a directory fsync came after its last remove, so it
	// must not.
	nameDurable, goneDurable, everCreated bool
}

func (d *durable) wrote(off int, p []byte) {
	for len(d.everAt) < off+len(p) {
		d.everAt = append(d.everAt, map[byte]bool{})
	}
	for len(d.content) < off+len(p) {
		d.content = append(d.content, 0)
	}
	for i, b := range p {
		d.everAt[off+i][b] = true
		d.content[off+i] = b
		if off+i < len(d.synced) {
			d.synced[off+i] = false
		}
	}
	d.sizes = append(d.sizes, len(d.content))
}

func (d *durable) truncated(size int) {
	for len(d.content) < size {
		d.content = append(d.content, 0)
	}
	d.content = d.content[:size]
	for i := size; i < len(d.synced); i++ {
		d.synced[i] = false
	}
	d.sizes = append(d.sizes, size)
}

func (d *durable) didFsync() {
	d.fsynced = true
	d.synced = make([]bool, len(d.content))
	for i := range d.synced {
		d.synced[i] = true
	}
	d.sizes = []int{len(d.content)}
}

// check says how what a crash left of the name (data, or missing) is
// outside the bounds, or "".
// linked says the name itself must be there: nameDurable, and every
// directory above it durable too.
func (d *durable) check(name string, data []byte, missing, linked bool) string {
	switch {
	case missing && d.exists && linked:
		return fmt.Sprintf("%s is gone: an fsync covered its name and the directories above it, and it was never removed since", name)
	case !missing && !d.everCreated:
		return fmt.Sprintf("%s exists: the program never created it", name)
	case !missing && !d.exists && d.goneDurable:
		return fmt.Sprintf("%s exists: it was removed and its directory fsynced, and never created since", name)
	case missing:
		return ""
	}
	for i, b := range data {
		if b != 0 && (i >= len(d.everAt) || !d.everAt[i][b]) {
			return fmt.Sprintf("%s has %q at offset %d, which no write ever put there (it holds %q)", name, b, i, data)
		}
	}
	// The exact bounds hold for the file the program last had under this
	// name, when the name itself can't be another file's: created, its
	// directory fsynced, not removed since.
	if !d.exists || !linked || !d.fsynced {
		return ""
	}
	lo, hi := d.sizes[0], d.sizes[0]
	for _, s := range d.sizes {
		lo, hi = min(lo, s), max(hi, s)
	}
	if len(data) < lo || len(data) > hi {
		return fmt.Sprintf("%s is %d bytes: since its last fsync it has been between %d and %d", name, len(data), lo, hi)
	}
	for i, ok := range d.synced {
		if ok && i < len(data) && data[i] != d.content[i] {
			return fmt.Sprintf("%s has %q at offset %d: its last fsync made %q durable there and nothing touched it since (it holds %q, the program saw %q)", name, data[i], i, d.content[i], data, d.content)
		}
	}
	return ""
}

// Verifies: [crash-within-bounds] [fsync-keeps-path]
// Fails if: for any of 300 seeds per mode (ordered and harsh, each with
// fsync as it is by default and strict; with torn writes at pages and at
// any byte, holes, a data=writeback file system, unordered directory
// changes and power lost inside I/O all on), after 40 random operations
// on three names, one at the top, one in a directory and one in a
// directory inside it, the directories made when first needed and never
// fsynced unless the dice say so (create, write at an offset, append,
// truncate, fsync, remove, an fsync of one of the three directories,
// each write its own byte) and a crash, repeated three times over: a
// name an fsync covered is gone (by default: the file's own fsync, or
// its directory's, whatever was fsynced above it; with disk.fsync-strict:
// its directory's, and every directory above fsynced in its parent), one
// the program never made (or durably removed) is there; a file holds a
// byte no write ever put at that offset (a torn write or a hole reaching
// outside its write, another file's data); or a byte its last fsync
// covered and nothing touched since has changed, or its size is outside
// what it has been since that fsync. Against vacuity: crashes must lose
// unsynced data, keep fsynced data to compare, drop and keep names, and
// hold a name inside a directory to its fsync, 50 times each.
func TestCrashWithinBounds(t *testing.T) {
	for _, v := range []struct{ ordered, strict bool }{{true, false}, {false, false}, {true, true}, {false, true}} {
		ordered, strict := v.ordered, v.strict
		mode := modeName(ordered)
		if strict {
			mode += ", fsync-strict"
		}
		seen := map[string]int{}
		for seed := uint64(1); seed <= 300; seed++ {
			opts := testOpts{Ordered: ordered, StrictFsync: strict, TornWriteProb: 0.3, TornBytesProb: 0.15, HoleProb: 0.3, WritebackProb: 0.2, UnorderedDirs: true, IOCrashProb: 0.01, PageSize: 4}
			sim := newSim(seed, opts)
			disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: opts.disk()})
			names := []string{"a", "p/b", "p/q/c"}
			dirs := []string{".", "p", "p/q"}
			state := map[string]*durable{}
			for _, n := range names {
				state[n] = &durable{}
			}
			// dirDurable: the directory's own entry is durable (the top
			// always is). above lists the directories over a path.
			dirDurable := map[string]bool{".": true}
			above := func(p string) (out []string) {
				for d := path.Dir(p); d != "."; d = path.Dir(d) {
					out = append(out, d)
				}
				return out
			}
			linked := func(name string) bool {
				for _, d := range above(name) {
					if !dirDurable[d] {
						return false
					}
				}
				return state[name].nameDurable
			}
			var failure string
			res := sim.Run(func(w *dst.World) {
				fsys, r := disk.World.FS(), disk.World.Rand().Stream("bounds")
				next := byte('A')
				for round := 0; round < 3 && failure == ""; round++ {
					for range 40 {
						if disk.Down() { // power lost inside the last operation
							break
						}
						name := names[r.IntN(len(names))]
						d := state[name]
						switch k := r.IntN(10); {
						case k < 4: // write (creating), at an offset or appending
							if fsys.MkdirAll(path.Dir(name), 0o755) != nil {
								continue
							}
							f, err := fsys.OpenFile(name, os.O_CREATE|os.O_WRONLY, 0o644)
							if err != nil {
								continue
							}
							if !d.exists {
								*d = durable{everAt: d.everAt, exists: true, everCreated: true}
							}
							off := r.IntN(len(d.content) + 3)
							p := []byte(strings.Repeat(string(next), 1+r.IntN(9)))
							next = 'A' + (next-'A'+1)%50
							if n, _ := f.WriteAt(p, int64(off)); n > 0 {
								d.wrote(off, p[:n])
							}
							f.Close()
						case k < 5 && d.exists:
							size := r.IntN(len(d.content) + 2)
							if dst.Truncate(fsys, name, int64(size)) == nil {
								d.truncated(size)
							}
						case k < 7 && d.exists:
							if f, err := fsys.OpenFile(name, os.O_WRONLY, 0); err == nil {
								// (Power lost inside the call: it never
								// returned to a real program.)
								if f.Sync() == nil && !disk.Down() {
									d.didFsync()
									if !strict {
										// The file's name and what is above it go
										// with it ([fsync-keeps-path]).
										d.nameDurable = true
										for _, x := range above(name) {
											dirDurable[x] = true
										}
									}
								}
								f.Close()
							}
						case k < 8 && d.exists:
							if fsys.Remove(name) == nil {
								d.exists, d.nameDurable, d.goneDurable, d.fsynced = false, false, false, false
							}
						case k < 10:
							dir := dirs[r.IntN(len(dirs))]
							if dst.SyncDir(fsys, dir) == nil && !disk.Down() {
								for n, x := range state {
									if path.Dir(n) == dir {
										x.nameDurable, x.goneDurable = x.exists, !x.exists
									}
								}
								for _, sub := range dirs[1:] {
									if path.Dir(sub) == dir {
										if _, err := fsys.Stat(sub); err == nil {
											dirDurable[sub] = true
										}
									}
								}
								if !strict {
									dirDurable[dir] = true
									for _, x := range above(dir) {
										dirDurable[x] = true
									}
								}
							}
						}
					}
					if !disk.Down() {
						disk.Crash()
					}
					disk.PowerOn()
					fsys = disk.World.FS()
					for _, name := range names {
						d := state[name]
						data, err := dst.ReadFile(fsys, name)
						missing := errors.Is(err, fs.ErrNotExist)
						if err != nil && !missing {
							failure = fmt.Sprintf("crash %d: reading %s: %v", round+1, name, err)
							return
						}
						must := linked(name)
						if why := d.check(name, data, missing, must); why != "" {
							failure = fmt.Sprintf("crash %d: %s", round+1, why)
							return
						}
						switch {
						case missing && d.exists:
							seen["a name dropped"]++
						case !missing && d.exists && !d.nameDurable:
							seen["an unsynced name kept"]++
						}
						if must && d.exists && name != "a" {
							seen["a name inside a directory held to its fsync"]++
						}
						if !missing && d.exists && string(data) != string(d.content) {
							seen["unsynced data lost"]++
						}
						if !missing && d.exists && must && d.fsynced {
							seen["fsynced data compared"]++
						}
						// What is there now is what the program has.
						keep := d.everAt
						*d = durable{everAt: keep, everCreated: d.everCreated}
						if !missing {
							d.exists, d.content = true, data
							for len(d.everAt) < len(data) {
								d.everAt = append(d.everAt, map[byte]bool{})
							}
							for i, b := range data {
								d.everAt[i][b] = true
							}
							d.sizes = []int{len(data)}
						}
					}
					// A directory that is there now is durable.
					for _, sub := range dirs[1:] {
						_, err := fsys.Stat(sub)
						dirDurable[sub] = err == nil
					}
				}
			})
			if res.Err != nil {
				t.Fatalf("%s, seed %d: %v", mode, seed, res.Err)
			}
			if failure != "" {
				t.Fatalf("%s, seed %d: %s", mode, seed, failure)
			}
		}
		for _, what := range []string{"a name dropped", "an unsynced name kept", "unsynced data lost", "fsynced data compared", "a name inside a directory held to its fsync"} {
			if seen[what] < 50 {
				t.Errorf("%s: %q happened %d times in 300 seeds; want 50 or more", mode, what, seen[what])
			}
		}
	}
}
