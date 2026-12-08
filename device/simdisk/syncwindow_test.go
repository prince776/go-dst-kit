package simdisk_test

import (
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

// Verifies: [sync-covers-before]
// Fails if: a write to a file, or a create in a directory, issued while
// a Sync of it (10 ms on average) is in flight is never lost by a crash
// after the Sync returns (the Sync covered it: fsync(2) promises only the
// writes made before the call); or a write or create issued before the
// Sync started is ever lost.
func TestSyncCoversBefore(t *testing.T) {
	const seeds = 40
	for _, dir := range []bool{false, true} {
		inFlight, lostLater := 0, 0
		for seed := range uint64(seeds) {
			sim := simworld.New(simworld.Options{Seed: seed})
			disk := sim.AddMachine("disk", simworld.MachineOptions{Disk: simdisk.Options{SyncLatency: 10 * time.Millisecond}})
			var failure string
			res := sim.Run(func(*dst.World) {
				dw, fsys := disk.World, disk.World.FS()
				fail := func(s string, err error) {
					if failure == "" {
						failure = s + ": " + err.Error()
					}
				}
				f, err := fsys.OpenFile("f", os.O_CREATE|os.O_WRONLY, 0o644)
				if err != nil {
					fail("create", err)
					return
				}
				if err := dst.SyncDir(fsys, "."); err != nil {
					fail("sync dir", err)
					return
				}
				// Before the Sync: a write of A (or the create of "early").
				if dir {
					err = dst.WriteFile(fsys, "early", nil, 0o644)
				} else {
					_, err = f.Write([]byte("A"))
				}
				if err != nil {
					fail("before", err)
					return
				}
				var done, during bool
				var wg dst.WaitGroup
				wg.Go(dw, func() {
					var err error
					if dir {
						err = dst.SyncDir(fsys, ".")
					} else {
						err = f.Sync()
					}
					if err != nil {
						fail("sync", err)
					}
					done = true
				})
				wg.Go(dw, func() {
					dw.Sleep(100 * time.Microsecond)
					during = !done
					var err error
					if dir {
						err = dst.WriteFile(fsys, "late", nil, 0o644)
					} else {
						_, err = f.Write([]byte("B"))
					}
					if err != nil {
						fail("during", err)
					}
				})
				wg.Wait()
				if !during {
					return // the Sync was over before the write: not this case
				}
				inFlight++
				disk.Crash()
				disk.PowerOn()
				fsys = disk.World.FS()
				var early, late bool
				if dir {
					_, err1 := fsys.Stat("early")
					_, err2 := fsys.Stat("late")
					early, late = err1 == nil, err2 == nil
				} else {
					b, err := dst.ReadFile(fsys, "f")
					if err != nil {
						fail("read after crash", err)
						return
					}
					early, late = len(b) >= 1 && b[0] == 'A', len(b) == 2 && b[1] == 'B'
				}
				if !early {
					failure = "what came before the Sync was lost"
				}
				if !late {
					lostLater++
				}
			})
			if res.Err != nil {
				t.Fatalf("dir %v, seed %d: %v", dir, seed, res.Err)
			}
			if failure != "" {
				t.Fatalf("dir %v, seed %d: %s", dir, seed, failure)
			}
		}
		if inFlight < seeds/2 {
			t.Fatalf("dir %v: the write came while the Sync was in flight in only %d of %d seeds", dir, inFlight, seeds)
		}
		if lostLater == 0 {
			t.Errorf("dir %v: a write made while the Sync was in flight was never lost by a crash after it (%d seeds): the Sync covered it", dir, inFlight)
		}
		t.Logf("dir %v: %d seeds with the write in flight; a crash lost it in %d", dir, inFlight, lostLater)
	}
}
