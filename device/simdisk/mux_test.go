package simdisk_test

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// onMounted runs fn on a machine whose root disk has rootOpts and which
// has a second disk at "wal" with walOpts.
func onMounted(t *testing.T, seed uint64, rootOpts, walOpts simdisk.Options, fn func(w *dst.World, disk *simworld.Machine, sim *simworld.Sim, check func(bool, string, ...any))) {
	t.Helper()
	sim := simworld.New(simworld.Options{Seed: seed})
	disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: rootOpts, Mounts: map[string]simdisk.Options{"wal": walOpts}})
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
		onMounted(t, seed, simdisk.Options{}, simdisk.Options{NoDurability: true}, func(w *dst.World, disk *simworld.Machine, sim *simworld.Sim, check func(bool, string, ...any)) {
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
			sim.S.Restart(disk.M)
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

	onMounted(t, 1, simdisk.Options{}, simdisk.Options{}, func(w *dst.World, disk *simworld.Machine, sim *simworld.Sim, check func(bool, string, ...any)) {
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
		without, _ := playDisk(t, ops, seed, simdisk.Options{})
		with, _ := playDiskMounts(t, ops, seed, simdisk.Options{}, map[string]simdisk.Options{"m": {TornWriteProb: 0.5}})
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
		onMounted(t, seed, simdisk.Options{TornWriteProb: 0.5}, simdisk.Options{TornWriteProb: 0.5}, func(w *dst.World, disk *simworld.Machine, sim *simworld.Sim, check func(bool, string, ...any)) {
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
			sim.S.Restart(disk.M)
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
