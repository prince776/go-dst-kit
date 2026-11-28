package simfs_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simfs"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [disk-stall]
// Fails if: an operation reaching a stalled disk (a write, a Sync, a
// create, a directory Sync, a read) completes before the stall ends; one
// after the end, or on a disk never stalled, waits at all; a later,
// shorter Stall cuts a longer one short; a power loss leaves the disk
// stalled; or a kill ends the stall.
func TestDiskStall(t *testing.T) {
	sim := simworld.New(simworld.Options{Seed: 1})
	disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: simfs.Options{}})
	var failure string
	fail := func(format string, args ...any) {
		if failure == "" {
			failure = fmt.Sprintf(format, args...)
		}
	}
	res := sim.Run(func(w *dst.World) {
		fsys := disk.World.FS()
		f, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			fail("create: %v", err)
			return
		}
		took := func(what string, op func() error) time.Duration {
			start := w.Now()
			if err := op(); err != nil {
				fail("%s: %v", what, err)
			}
			return w.Now().Sub(start)
		}
		ops := map[string]func() error{
			"write": func() error { _, err := f.Write([]byte("x")); return err },
			"sync":  f.Sync,
			"create": func() error {
				g, err := fsys.OpenFile("g", os.O_CREATE|os.O_RDWR, 0o644)
				if err == nil {
					g.Close()
				}
				return err
			},
			"syncdir": func() error { return dst.SyncDir(fsys, ".") },
			"read":    func() error { _, err := dst.ReadFile(fsys, "f"); return err },
		}
		for _, name := range []string{"write", "sync", "create", "syncdir", "read"} {
			if d := took(name, ops[name]); d != 0 {
				fail("%s on a disk never stalled took %v", name, d)
			}
			disk.Disk.Stall(time.Second)
			disk.Disk.Stall(10 * time.Millisecond) // shorter: must not cut it short
			if d := took(name, ops[name]); d < time.Second {
				fail("%s on a disk stalled for 1s returned after %v", name, d)
			}
			if d := took(name, ops[name]); d != 0 {
				fail("%s after the stall ended took %v", name, d)
			}
		}
		// A kill keeps the stall; a power loss ends it.
		disk.Disk.Stall(time.Second)
		disk.Kill()
		sim.S.Restart(disk.M)
		fsys = disk.World.FS()
		if d := took("read after a kill", ops["read"]); d < 900*time.Millisecond {
			fail("a read after a kill mid-stall returned after %v: the kill ended the stall", d)
		}
		disk.Disk.Stall(time.Hour)
		disk.Crash()
		sim.S.Restart(disk.M)
		fsys = disk.World.FS()
		if d := took("read after a power loss", func() error { _, err := fsys.Stat("."); return err }); d != 0 {
			fail("an operation after a power loss mid-stall took %v: the stall survived it", d)
		}
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if failure != "" {
		t.Fatal(failure)
	}
}
