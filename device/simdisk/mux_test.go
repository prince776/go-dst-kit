package simdisk_test

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// onMounted runs fn on a machine whose root disk has rootOpts and which
// has a second disk at "wal" with walOpts.
func onMounted(t *testing.T, seed uint64, rootOpts, walOpts testOpts, fn func(w *dst.World, disk *simworld.Machine, sim *simworld.Sim, check func(bool, string, ...any))) {
	t.Helper()
	sim := newSim(seed, rootOpts, walOpts)
	disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: rootOpts.disk(), Mounts: map[string]simdisk.Options{"wal": walOpts.disk()}})
	var failure error
	check := func(cond bool, format string, args ...any) {
		if !cond && failure == nil {
			failure = fmt.Errorf(format, args...)
		}
	}
	res := sim.Run(func(w *dst.World) { fn(w, disk, sim, check) })
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if failure != nil {
		t.Fatalf("seed %d: %v", seed, failure)
	}
}

// Verifies: [mounts]
// Fails if: a name under the mount isn't on the mounted disk (its rules
// don't apply: a disk that keeps everything loses it, or filling or
// stalling the root disk reaches it, or the other way round); a rename or
// link between the disks doesn't fail with EXDEV, or removing or renaming
// the mount point doesn't fail with EBUSY; the mount point isn't a
// directory named as on os in Stat and the root's ReadDir; file names and
// error paths aren't the machine-tree names; RemoveAll of the root doesn't
// empty both disks and fail with EBUSY, keeping the mount point. Against
// vacuity, over the seeds the root disk loses its unsynced file at least
// once while the mounted one never does.
func TestMounts(t *testing.T) {
	rootLost := 0
	for seed := range uint64(40) {
		onMounted(t, seed, testOpts{}, testOpts{NoDurability: true}, func(w *dst.World, disk *simworld.Machine, sim *simworld.Sim, check func(bool, string, ...any)) {
			fsys := disk.World.FS()
			for _, name := range []string{"a", "wal/x"} {
				f, err := fsys.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o644)
				check(err == nil, "create %s: %v", name, err)
				if err == nil {
					check(f.Name() == name, "%s's Name is %q", name, f.Name())
					_, err = f.Write([]byte("data"))
					check(err == nil, "write %s: %v", name, err)
					f.Close()
				}
			}
			disk.Crash()
			disk.PowerOn()
			fsys = disk.World.FS()
			b, err := dst.ReadFile(fsys, "wal/x")
			check(err == nil && string(b) == "data", "wal/x on a disk that keeps everything: %q, %v", b, err)
			if _, err := dst.ReadFile(fsys, "a"); err != nil {
				rootLost++
			}
		})
	}
	if rootLost == 0 {
		t.Fatal("vacuous: the root disk never lost its unsynced file")
	}

	onMounted(t, 1, testOpts{}, testOpts{}, func(w *dst.World, disk *simworld.Machine, sim *simworld.Sim, check func(bool, string, ...any)) {
		fsys := disk.World.FS()
		write := func(name string) error {
			f, err := fsys.OpenFile(name, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = f.Write([]byte("more"))
			return err
		}
		check(write("a") == nil && write("wal/x") == nil, "first writes")
		// Filling the root disk leaves the mounted one; then the other way.
		disk.SimDisk(0).Fill()
		check(errors.Is(write("a"), syscall.ENOSPC), "the root disk is full: want ENOSPC")
		check(write("wal/x") == nil, "the mounted disk isn't full")
		disk.SimDisk(0).StopFaults()
		disk.SimDisk(1).Fill()
		check(write("a") == nil, "the root disk has room again")
		check(errors.Is(write("wal/x"), syscall.ENOSPC), "the mounted disk is full: want ENOSPC")
		disk.SimDisk(1).StopFaults()
		// A stall of the mounted disk blocks only its names.
		disk.SimDisk(1).Stall(time.Second)
		t0 := w.Now()
		check(write("a") == nil && w.Since(t0) == 0, "a root write waited for the mounted disk's stall")
		check(write("wal/x") == nil && w.Since(t0) >= time.Second, "a mounted write didn't wait for its disk's stall")

		// Between the disks, and the mount point itself.
		var le *os.LinkError
		err := fsys.Rename("a", "wal/a")
		check(errors.As(err, &le) && errors.Is(err, syscall.EXDEV), "rename across disks: %v, want EXDEV", err)
		err = dst.Link(fsys, "wal/x", "y")
		check(errors.Is(err, syscall.EXDEV), "link across disks: %v, want EXDEV", err)
		check(errors.Is(fsys.Remove("wal"), syscall.EBUSY), "removing the mount point: want EBUSY")
		check(errors.Is(fsys.Rename("wal", "w2"), syscall.EBUSY), "renaming the mount point: want EBUSY")
		check(fsys.Rename("wal/x", "wal/z") == nil, "a rename within the mounted disk")

		// Names, as os gives them.
		fi, err := fsys.Stat("wal")
		check(err == nil && fi.Name() == "wal" && fi.IsDir(), "Stat(wal): %v, %v", fi, err)
		ents, err := fsys.ReadDir(".")
		names := []string{}
		for _, e := range ents {
			names = append(names, e.Name())
		}
		check(err == nil && slices.Contains(names, "wal") && slices.Contains(names, "a"), "ReadDir(.): %v, %v", names, err)
		_, err = fsys.Stat("wal/nope")
		var pe *fs.PathError
		check(errors.As(err, &pe) && pe.Path == "wal/nope" && errors.Is(err, fs.ErrNotExist), "Stat(wal/nope): %v", err)
		check(fsys.MkdirAll("wal/d/e", 0o755) == nil, "MkdirAll on the mounted disk")
		_, err = fsys.Stat("wal/d/e")
		check(err == nil, "wal/d/e after MkdirAll: %v", err)

		// RemoveAll of the root: both disks emptied, the mount point kept.
		err = fsys.RemoveAll(".")
		check(errors.Is(err, syscall.EBUSY), "RemoveAll(.) over a mount: %v, want EBUSY", err)
		ents, _ = fsys.ReadDir(".")
		check(len(ents) == 1 && ents[0].Name() == "wal", "after RemoveAll(.), the root holds %v; want only the mount point", ents)
		ents, _ = fsys.ReadDir("wal")
		check(len(ents) == 0, "after RemoveAll(.), the mounted disk holds %v", ents)
	})
}

// Verifies: [mounts] (streams)
// Fails if: adding a mounted disk the run never touches changes what a
// crash leaves on the root disk, for any of 300 sequences and seeds: the
// mounted disk drew from the root's streams.
func TestMountsOwnStreams(t *testing.T) {
	r := rand.New(rand.NewPCG(13, 5))
	for i := range 300 {
		ops := gen(r, 1+r.IntN(10))
		seed := uint64(i)
		without, _ := playDisk(t, ops, seed, testOpts{})
		with, _ := playDiskMounts(t, ops, seed, testOpts{}, map[string]testOpts{"m": {TornWriteProb: 0.5}})
		if with != without {
			t.Fatalf("after %v, seed %d: %q with an unused mounted disk, %q without", ops, seed, with, without)
		}
	}
}

// Verifies: [mounts] (streams)
// Fails if: the root disk and a mounted one, given the same unsynced
// writes, lose them alike in every one of 60 seeds: they draw the same
// choices (a shared stream, or streams with the same label).
func TestMountsDrawApart(t *testing.T) {
	differ := 0
	for seed := range uint64(60) {
		onMounted(t, seed, testOpts{TornWriteProb: 0.5}, testOpts{TornWriteProb: 0.5}, func(w *dst.World, disk *simworld.Machine, sim *simworld.Sim, check func(bool, string, ...any)) {
			fsys := disk.World.FS()
			for _, name := range []string{"a", "wal/a"} {
				f, err := fsys.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o644)
				check(err == nil, "create %s: %v", name, err)
				f.Sync()
				f.Close()
			}
			check(dst.SyncDir(fsys, ".") == nil && dst.SyncDir(fsys, "wal") == nil, "sync dirs")
			for _, name := range []string{"a", "wal/a"} {
				f, _ := fsys.OpenFile(name, os.O_RDWR|os.O_APPEND, 0)
				for _, chunk := range []string{"one;", "two;", "three;"} {
					f.Write([]byte(chunk))
				}
				f.Close()
			}
			disk.Crash()
			disk.PowerOn()
			fsys = disk.World.FS()
			a, _ := dst.ReadFile(fsys, "a")
			b, _ := dst.ReadFile(fsys, "wal/a")
			if string(a) != string(b) {
				differ++
			}
		})
	}
	if differ == 0 {
		t.Fatal("the two disks lost their unsynced writes alike in all 60 seeds: they share their draws")
	}
	t.Logf("the disks' crash outcomes differed in %d of 60 seeds", differ)
}

// Verifies: [mount-dir-checked]
// Fails if: a mount at a directory the processes can't name (absolute,
// the tree itself, empty, or escaping it) is accepted, or the panic
// doesn't name it (as given, or cleaned); or (against a check that refuses everything) a mount
// at "wal", "./data/" or "a/wal" isn't accepted, or a name under it
// doesn't reach the mounted disk.
func TestMountDirChecked(t *testing.T) {
	for _, dir := range []string{"/wal", "/", ".", "", "..", "../x", "a/../../x"} {
		func() {
			defer func() {
				r := recover()
				if r == nil {
					t.Errorf("a mount at %q was accepted", dir)
				} else if msg := fmt.Sprint(r); !strings.Contains(msg, strconv.Quote(dir)) && !strings.Contains(msg, strconv.Quote(path.Clean(dir))) {
					t.Errorf("a mount at %q: panic %q doesn't name it", dir, r)
				}
			}()
			sim := simworld.New(simworld.Options{Seed: 1})
			sim.AddMachine("disk", simworld.MachineOptions{Mounts: map[string]simdisk.Options{dir: {}}})
		}()
	}
	for _, dir := range []string{"wal", "./data/", "a/wal"} {
		sim := simworld.New(simworld.Options{Seed: 1})
		disk := sim.AddMachine("disk", simworld.MachineOptions{Mounts: map[string]simdisk.Options{dir: {}}})
		var mounted []string
		res := sim.Run(func(w *dst.World) {
			name := path.Join(dir, "x")
			f, err := disk.World.FS().OpenFile(name, os.O_CREATE|os.O_RDWR, 0o644)
			if err != nil {
				t.Errorf("mount at %q: create %s: %v", dir, name, err)
				return
			}
			mounted = disk.SimDisk(1).OpenFiles()
			f.Close()
		})
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		if len(mounted) != 1 {
			t.Errorf("mount at %q: the mounted disk has %v open, want the file under it", dir, mounted)
		}
	}
}

// Verifies: [mount-ancestor-busy]
// Fails if: renaming a directory that holds a mount point (or renaming
// onto one) succeeds, or fails otherwise than EBUSY as an *os.LinkError,
// or changes anything (the mount stays reachable at its directory); or
// (against a Rename that refuses everything) a directory holding no mount
// can't be renamed.
func TestMountAncestorBusy(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1})
	disk := sim.AddMachine("disk", simworld.MachineOptions{Mounts: map[string]simdisk.Options{"a/wal": {}}})
	res := sim.Run(func(w *dst.World) {
		fsys := disk.World.FS()
		if err := fsys.MkdirAll("c/d", 0o755); err != nil {
			t.Fatal(err)
		}
		var le *os.LinkError
		for _, rn := range [][2]string{{"a", "b"}, {"c", "a"}, {".", "z"}} {
			err := fsys.Rename(rn[0], rn[1])
			if !errors.As(err, &le) || !errors.Is(err, syscall.EBUSY) {
				t.Errorf("rename %s -> %s: %v, want EBUSY", rn[0], rn[1], err)
			}
		}
		if _, err := fsys.Stat("a/wal"); err != nil {
			t.Errorf("a/wal after the refused renames: %v", err)
		}
		if _, err := fsys.Stat("b"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("b after a refused rename: %v", err)
		}
		f, err := fsys.OpenFile("a/wal/x", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		if err := fsys.Rename("c", "e"); err != nil {
			t.Errorf("renaming a directory holding no mount: %v", err)
		}
		if _, err := disk.SimDisk(1).Stat("a/wal/x"); err != nil {
			t.Errorf("a/wal/x isn't on the mounted disk: %v", err)
		}
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
}

// Verifies: [mounts]
// Fails if: a refusal the mux answers itself doesn't first resolve the
// names involved on their disks, in Linux's order: a rename across disks
// from a missing parent isn't ENOENT, or one of a missing file isn't
// EXDEV (Linux checks the parents' mounts before the old name); a link
// across disks of a missing file isn't ENOENT, or onto an existing name
// isn't EEXIST; removing a mount point isn't EBUSY; or a refusal doesn't
// wait out a stall of the disk it resolves a name on.
func TestMountRefusalsResolve(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1})
	disk := sim.AddMachine("disk", simworld.MachineOptions{Mounts: map[string]simdisk.Options{"wal": {}}})
	res := sim.Run(func(w *dst.World) {
		fsys := disk.World.FS()
		f, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		if f, err = fsys.OpenFile("wal/g", os.O_CREATE|os.O_RDWR, 0o644); err != nil {
			t.Fatal(err)
		}
		f.Close()
		for _, c := range []struct {
			op       string
			old, new string
			want     error
		}{
			{"rename", "nodir/f", "wal/f", fs.ErrNotExist},
			{"rename", "f", "wal/nodir/f", fs.ErrNotExist},
			{"rename", "missing", "wal/f", syscall.EXDEV},
			{"rename", "f", "wal/f", syscall.EXDEV},
			{"link", "missing", "wal/f", fs.ErrNotExist},
			{"link", "f", "wal/nodir/f", fs.ErrNotExist},
			{"link", "f", "wal/g", syscall.EEXIST},
			{"link", "f", "wal/f", syscall.EXDEV},
		} {
			var err error
			if c.op == "rename" {
				err = fsys.Rename(c.old, c.new)
			} else {
				err = dst.Link(fsys, c.old, c.new)
			}
			var le *os.LinkError
			if !errors.As(err, &le) || !errors.Is(err, c.want) {
				t.Errorf("%s %s -> %s: %v, want %v as an *os.LinkError", c.op, c.old, c.new, err, c.want)
			}
		}
		if err := fsys.Remove("wal"); !errors.Is(err, syscall.EBUSY) {
			t.Errorf("remove of the mount point: %v, want EBUSY", err)
		}
		for i := range 2 {
			disk.SimDisk(i).Stall(time.Second)
			t0 := w.Now()
			fsys.Rename("f", "wal/f")
			if waited := w.Since(t0); waited < time.Second {
				t.Errorf("a rename across disks refused after %v with disk %d stalled for 1s: it resolved nothing on it", waited, i)
			}
		}
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
}
