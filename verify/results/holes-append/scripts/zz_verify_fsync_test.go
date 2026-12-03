package simdisk_test

import (
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/internal/simworld"
)

func TestVerifyFsyncMark(t *testing.T) {
	t.Cleanup(func() { t.Logf("VERIFY fsync marks: %d", simdisk.VerifyCount()) })
	seen := 0
	for seed := range uint64(40) {
		onDisk(t, seed, testOpts{SyncErrProb: 0.5, EIOLatency: 10 * time.Millisecond}, func(fsys dst.FS, disk *simworld.Machine, powerLoss func(), check func(bool, string, ...any)) {
			f, err := fsys.OpenFile("f", os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
			check(err == nil, "create: %v", err)
			check(dst.SyncDir(fsys, ".") == nil, "directory syncs don't fail")
			f.Write([]byte("a"))
			w := disk.World
			var later, firstFailed bool
			var wg dst.WaitGroup
			wg.Go(w, func() {
				firstFailed = errors.Is(f.Sync(), syscall.EIO)
			})
			wg.Go(w, func() {
				w.Sleep(time.Millisecond) // inside the failing Sync's latency
				g, _ := fsys.OpenFile("f", os.O_WRONLY|os.O_APPEND, 0)
				_, err := g.Write([]byte("b"))
				check(err == nil, "write b: %v", err)
				w.Sleep(20 * time.Millisecond) // after the first Sync returns
				later = g.Sync() == nil
				g.Close()
			})
			wg.Wait()
			if !firstFailed || !later {
				return
			}
			seen++
			powerLoss()
			check(strings.Contains(readAll(fsys, "f"), "b"), "b, written while a Sync failed and synced after it, lost: %q", readAll(fsys, "f"))
		})
	}
	if seen == 0 {
		t.Fatal("vacuous: no seed had the first Sync fail and the second succeed")
	}
}
