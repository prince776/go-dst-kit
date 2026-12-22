//go:build linux || darwin

package simdisk_test

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// syncWrites creates "log" on the disk machine, syncs its directory, then
// writes records 0..n-1 to it, each with one Write through a handle
// opened with flag, while power losses may land inside the I/O calls;
// then the power goes, unless it already did. It returns whether the
// setup completed, how many Writes returned, whether the power loss
// landed inside a call, and what the file holds after the restart ("-"
// if it doesn't exist).
func syncWrites(t *testing.T, seed uint64, flag int, opts testOpts) (ready bool, returned int, inside bool, got string) {
	t.Helper()
	sim := newSim(seed, opts)
	disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: opts.disk()})
	res := sim.Run(func(w *dst.World) {
		disk.World.Go(func() {
			fsys := disk.World.FS()
			f, err := fsys.OpenFile("log", os.O_CREATE|os.O_WRONLY, 0o644)
			if err != nil {
				t.Error(err)
				return
			}
			f.Close()
			if err := dst.SyncDir(fsys, "."); err != nil {
				t.Error(err)
				return
			}
			ready = true
			f, err = fsys.OpenFile("log", flag|os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				t.Error(err)
				return
			}
			for i := range 8 {
				if _, err := fmt.Fprintf(f, "[%d]", i); err != nil {
					t.Errorf("write %d: %v", i, err)
					return
				}
				returned++
			}
		})
		w.Sleep(time.Second)
		if inside = disk.Dead(); !inside {
			disk.Crash()
		}
		disk.PowerOn()
		b, err := dst.ReadFile(disk.World.FS(), "log")
		switch {
		case errors.Is(err, fs.ErrNotExist):
			got = "-"
		case err != nil:
			t.Error(err)
		default:
			got = string(b)
		}
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	return ready, returned, inside, got
}

// synced runs before on a plain handle and after on one opened with flag,
// over a durable "log" holding base, loses power, and returns what the
// file holds.
func synced(t *testing.T, seed uint64, opts testOpts, flag int, base string, before func(plain dst.File), after func(sync dst.File)) (got string) {
	t.Helper()
	onDisk(t, seed, opts, func(fsys dst.FS, _ *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
		plain, err := fsys.OpenFile("log", os.O_CREATE|os.O_RDWR, 0o644)
		check(err == nil, "open: %v", err)
		_, err = plain.Write([]byte(base))
		check(err == nil && plain.Sync() == nil && dst.SyncDir(fsys, ".") == nil, "setup: %v", err)
		c, err := fsys.OpenFile("log", os.O_WRONLY|flag, 0)
		check(err == nil, "open: %v", err)
		before(plain)
		after(c)
		powerLoss()
		got = readAll(fsys, "log")
	})
	return got
}

// Verifies: [o-sync]
// Fails if: a synchronous write makes an earlier unsynced write of another
// handle to another page durable (that one is never lost, over 200 seeds;
// or, the negative case, never kept), loses one to a page it wrote to (or,
// with disk.fsync-strict, never does), or is itself lost; where the two overlap,
// or the earlier one was truncated away, a crash brings the old bytes
// back over the synchronous write or past the truncate; or, with
// Ordered, it commits less than the queue.
func TestOSyncCoversItsWrite(t *testing.T) {
	const zeros = "\x00\x00\x00\x00\x00\x00\x00\x00"
	at := func(s string, off int64) func(dst.File) {
		return func(f dst.File) {
			if _, err := f.WriteAt([]byte(s), off); err != nil {
				t.Error(err)
			}
		}
	}
	cut := func(size int64, then func(dst.File)) func(dst.File) {
		return func(f dst.File) {
			if err := f.Truncate(size); err != nil {
				t.Error(err)
			}
			then(f)
		}
	}
	then := func(a, b func(dst.File)) func(dst.File) { return func(f dst.File) { a(f); b(f) } }
	for _, flag := range []int{os.O_SYNC, syscall.O_DSYNC} {
		for _, c := range []struct {
			name          string
			base          string
			before, after func(dst.File)
			strict, want  []string // every state seen, and no other: with disk.fsync-strict, and without (nil: the same)
		}{
			{"elsewhere", zeros, at("ab", 0), at("CD", 4),
				[]string{"\x00\x00\x00\x00CD\x00\x00", "ab\x00\x00CD\x00\x00"}, nil},
			{"overlapping", zeros, at("abcdef", 0), at("CD", 2),
				[]string{"\x00\x00CD\x00\x00\x00\x00", "abCDef\x00\x00"},
				[]string{"abCD\x00\x00\x00\x00", "abCDef\x00\x00"}},
			{"appending past one", "", at("ab", 0), at("CD", 2),
				[]string{"\x00\x00CD", "abCD"}, []string{"abCD"}},
			{"after a truncate", "oldold", cut(0, at("ab", 0)), at("CD", 4),
				[]string{"\x00\x00\x00\x00CD", "ab\x00\x00CD"}, nil},
			{"cutting an earlier write", "", then(at("abcdef", 0), cut(2, func(dst.File) {})), at("CD", 4),
				[]string{"\x00\x00\x00\x00CD", "ab\x00\x00CD"}, nil},
			{"cutting one away", "", then(at("ab", 4), cut(0, func(dst.File) {})), at("C", 0),
				[]string{"C"}, nil},
		} {
			for _, strict := range []bool{true, false} {
				want := c.want
				if strict || want == nil {
					want = c.strict
				}
				seen := map[string]bool{}
				for seed := range uint64(200) {
					got := synced(t, seed, testOpts{PageSize: 4, StrictFsync: strict}, flag, c.base, c.before, c.after)
					if !slices.Contains(want, got) {
						t.Fatalf("flag %#x, strict %v, %s, seed %d: the file holds %q, want one of %q", flag, strict, c.name, seed, got, want)
					}
					seen[got] = true
				}
				if len(seen) != len(want) {
					t.Fatalf("flag %#x, strict %v, %s: saw only %q of %q", flag, strict, c.name, slices.Collect(maps.Keys(seen)), want)
				}
			}
		}
		for seed := range uint64(50) {
			if got := synced(t, seed, testOpts{Ordered: true}, flag, zeros, at("ab", 0), at("CD", 4)); got != "ab\x00\x00CD\x00\x00" {
				t.Fatalf("flag %#x, Ordered, seed %d: the file holds %q", flag, seed, got)
			}
		}
	}
}

// Verifies: [o-sync]
// Fails if: a write through an O_SYNC or O_DSYNC handle that returned is
// lost to a power loss; the disk keeps a record no write began; or, the
// negative cases, without the flag no returned write is ever lost (the
// test couldn't tell), no power loss lands inside a write, or a power
// loss inside one never keeps or never drops it. Then a failed Sync: the
// O_DSYNC write fails with EIO, its bytes are in the file and the
// offset moved past them, and a power loss drops them.
func TestOSync(t *testing.T) {
	opts := testOpts{IOCrashProb: 0.05}
	for _, flag := range []int{os.O_SYNC, syscall.O_DSYNC} {
		inside, kept, dropped := 0, 0, 0
		for seed := range uint64(300) {
			ready, n, in, got := syncWrites(t, seed, flag, opts)
			if !ready {
				if !in || n != 0 || (got != "" && got != "-") {
					t.Fatalf("flag %#x seed %d: the setup didn't finish, yet %v %d %q", flag, seed, in, n, got)
				}
				continue
			}
			var want strings.Builder
			for i := range n {
				fmt.Fprintf(&want, "[%d]", i)
			}
			next := fmt.Sprintf("[%d]", n)
			switch {
			case got == want.String():
				if in {
					dropped++
				}
			case in && got == want.String()+next:
				kept++
			default:
				t.Fatalf("flag %#x seed %d: %d writes returned (power loss inside one: %v), the file holds %q", flag, seed, n, in, got)
			}
			if in {
				inside++
			}
		}
		if inside == 0 || kept == 0 || dropped == 0 {
			t.Fatalf("flag %#x vacuous: %d power losses inside a write, %d kept it, %d dropped it", flag, inside, kept, dropped)
		}
		t.Logf("flag %#x, 300 seeds: %d power losses inside a write (%d kept it, %d dropped it)", flag, inside, kept, dropped)
	}
	// Negative case: without the flag a returned write can be lost.
	lost := 0
	for seed := range uint64(50) {
		_, n, _, got := syncWrites(t, seed, 0, testOpts{})
		if n > 0 && !strings.Contains(got, fmt.Sprintf("[%d]", n-1)) {
			lost++
		}
	}
	if lost == 0 {
		t.Fatal("without O_SYNC no returned write was ever lost: the test can't tell")
	}

	// A Sync that fails fails the write.
	onDisk(t, 1, testOpts{SyncErrProb: 1}, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
		f, err := fsys.OpenFile("log", os.O_CREATE|os.O_RDWR|syscall.O_DSYNC, 0o644)
		check(err == nil, "open: %v", err)
		check(dst.SyncDir(fsys, ".") == nil, "directory sync")
		n, err := f.Write([]byte("abc"))
		check(n == 0 && errors.Is(err, syscall.EIO), "a write whose Sync fails: %d, %v; want 0, EIO", n, err)
		off, _ := f.Seek(0, 1)
		check(off == 3, "offset %d after it, want 3", off)
		check(readAll(fsys, "log") == "abc", "the file holds %q, want abc", readAll(fsys, "log"))
		f.Close()
		powerLoss()
		check(readAll(fsys, "log") == "", "after a power loss the file holds %q, want nothing", readAll(fsys, "log"))
	})
}

// Verifies: [o-sync]
// Fails if: a synchronous write whose sync fails takes the file's other
// unsynced writes with it (no seed of 200 keeps the earlier one), or is
// itself ever durable.
func TestOSyncFailureForgetsItsWrite(t *testing.T) {
	kept := 0
	for seed := range uint64(200) {
		onDisk(t, seed, testOpts{SyncErrProb: 1}, func(fsys dst.FS, _ *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
			plain, err := fsys.OpenFile("log", os.O_CREATE|os.O_RDWR, 0o644)
			check(err == nil && dst.SyncDir(fsys, ".") == nil, "setup: %v", err)
			plain.Write([]byte("ab"))
			c, err := fsys.OpenFile("log", os.O_WRONLY|syscall.O_DSYNC, 0)
			check(err == nil, "open: %v", err)
			_, err = c.WriteAt([]byte("CD"), 2)
			check(errors.Is(err, syscall.EIO), "a write whose sync fails: %v", err)
			powerLoss()
			got := readAll(fsys, "log")
			check(got == "" || got == "a" || got == "ab", "the file holds %q", got)
			if got == "ab" {
				kept++
			}
		})
	}
	if kept == 0 {
		t.Fatal("no seed kept the earlier write")
	}
}

// Verifies: [flags-rejected]
// Fails if: OpenFile accepts a flag bit the disk doesn't model, the error
// doesn't wrap ErrUnsupportedFlag or name the bit, a rejected O_CREATE
// creates the file; or, the negative case, a modelled flag (or O_CLOEXEC)
// is rejected.
func TestFlagsRejected(t *testing.T) {
	onDisk(t, 1, testOpts{}, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
		for _, bad := range unmodelledFlags {
			_, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR|bad.bit, 0o644)
			check(errors.Is(err, simdisk.ErrUnsupportedFlag) && strings.Contains(err.Error(), bad.name),
				"OpenFile with %s: %v; want ErrUnsupportedFlag naming it", bad.name, err)
			_, serr := fsys.Stat("f")
			check(errors.Is(serr, fs.ErrNotExist), "a rejected open with %s created the file: %v", bad.name, serr)
		}
		for _, flag := range []int{os.O_RDONLY, os.O_WRONLY, os.O_RDWR, os.O_APPEND, os.O_EXCL, os.O_TRUNC, os.O_SYNC, syscall.O_DSYNC, syscall.O_CLOEXEC} {
			name := fmt.Sprintf("ok%#x", flag)
			if flag != os.O_RDONLY {
				flag |= os.O_WRONLY
			}
			f, err := fsys.OpenFile(name, os.O_CREATE|flag, 0o644)
			check(err == nil, "OpenFile with modelled flag %#x: %v", flag, err)
			if err == nil {
				f.Close()
			}
		}
	})
}
