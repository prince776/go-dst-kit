package simdisk_test

import (
	"errors"
	"io"
	"os"
	"syscall"
	"testing"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [file-size-capped]
// Fails if: a WriteAt at 1<<40 (or a Write after a Seek there), a
// truncate to 1<<40 through a handle or by name, a Preallocate there, or
// a one-byte write ending one byte past 1 GiB succeeds, or fails with
// anything but EFBIG, or changes the file's size or the handle's offset;
// or (the negative case) a write or truncate well under the cap fails.
func TestFileSizeCapped(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1})
	disk := sim.AddMachine("disk", simworld.MachineOptions{})
	var failure string
	res := sim.Run(func(*dst.World) {
		fsys := disk.World.FS()
		check := func(what string, err error) {
			if failure == "" && !errors.Is(err, syscall.EFBIG) {
				failure = what + ": " + errString(err) + ", want EFBIG"
			}
		}
		f, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			failure = err.Error()
			return
		}
		if _, err := f.WriteAt([]byte("abc"), 1<<20); err != nil {
			failure = "a write under the cap: " + err.Error()
			return
		}
		if err := f.Truncate(2 << 20); err != nil {
			failure = "a truncate under the cap: " + err.Error()
			return
		}
		_, err = f.WriteAt([]byte("x"), 1<<40)
		check("WriteAt at 1<<40", err)
		_, err = f.WriteAt([]byte("x"), 1<<30) // ends one byte past the cap
		check("WriteAt ending at 1 GiB + 1", err)
		if _, err := f.Seek(1<<40, io.SeekStart); err != nil {
			failure = "seek: " + err.Error()
			return
		}
		_, err = f.Write([]byte("x"))
		check("Write after a Seek to 1<<40", err)
		if off, _ := f.Seek(0, io.SeekCurrent); off != 1<<40 && failure == "" {
			failure = "a failed write moved the offset"
		}
		check("Truncate to 1<<40", f.Truncate(1<<40))
		check("dst.Truncate to 1<<40", dst.Truncate(fsys, "f", 1<<40))
		check("Preallocate at 1<<40", dst.Preallocate(f, 1<<40, 1))
		if fi, err := fsys.Stat("f"); err != nil || fi.Size() != 2<<20 {
			if failure == "" {
				failure = "after the failed calls the file is " + errString(err) + " / not 2 MiB"
			}
		}
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if failure != "" {
		t.Fatal(failure)
	}
}

func errString(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}
