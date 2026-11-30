//go:build linux || darwin

package simdisk_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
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
func syncWrites(t *testing.T, seed uint64, flag int, opts simdisk.Options) (ready bool, returned int, inside bool, got string) {
	t.Helper()
	sim := simworld.New(simworld.Options{Seed: seed})
	disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: opts})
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
		sim.S.Restart(disk.M)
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

// Verifies: [o-sync]
// Fails if: a write through an O_SYNC or O_DSYNC handle that returned is
// lost to a power loss; the disk keeps a record no write began; or, the
// negative cases, without the flag no returned write is ever lost (the
// test couldn't tell), no power loss lands inside a write, or a power
// loss inside one never keeps or never drops it. Then a failed Sync: the
// O_DSYNC write fails with EIO, its bytes are in the file and the
// offset moved past them, and a power loss drops them.
func TestOSync(t *testing.T) {
	opts := simdisk.Options{IOCrashProb: 0.05}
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
		_, n, _, got := syncWrites(t, seed, 0, simdisk.Options{})
		if n > 0 && !strings.Contains(got, fmt.Sprintf("[%d]", n-1)) {
			lost++
		}
	}
	if lost == 0 {
		t.Fatal("without O_SYNC no returned write was ever lost: the test can't tell")
	}

	// A Sync that fails fails the write.
	onDisk(t, 1, simdisk.Options{SyncErrProb: 1}, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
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

// Verifies: [flags-rejected]
// Fails if: OpenFile accepts a flag bit the disk doesn't model, the error
// doesn't wrap ErrUnsupportedFlag or name the bit, a rejected O_CREATE
// creates the file; or, the negative case, a modelled flag (or O_CLOEXEC)
// is rejected.
func TestFlagsRejected(t *testing.T) {
	onDisk(t, 1, simdisk.Options{}, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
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
