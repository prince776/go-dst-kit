package devicetest

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/sim"
)

// raceSeeds is how many seeds fsRaceSeen runs.
const raceSeeds = 2

// fsRaceSeen is FS's check fs/race-between-calls, in a -race build only
// (without -race it does nothing): with race detection on
// (dsttest.Options.Race, in workers), a program race between two tasks
// whose accesses are separated only by device calls is still reported.
// Task A writes a variable, then WriteAt's a file; task B sleeps, Stats
// the file, then reads the variable. In Go nothing orders them (pwrite
// and stat have no ioSync edge between them:
// $GOROOT/src/syscall/syscall_unix.go), so it is a race the race detector
// reports, and each seed must fail with it. A device that orders its
// callers with a lock of its own held across their calls (a sync.Mutex
// or a dst.Mutex around every method) gives B A's clock and hides it:
// under the baton a device needs no lock, and one hides the program's
// races (the device contract's rule 4).
func fsRaceSeen(t testing.TB, newDisk func(env sim.Env) device.Disk) {
	t.Helper()
	if !sched.RaceBuild {
		return
	}
	opts := dsttest.Options{Race: true, Seeds: raceSeeds, FirstSeed: 1, KeepGoing: true,
		FaultPhase: 10 * time.Millisecond, RecoveryPhase: 10 * time.Millisecond}
	rep := dsttest.Sweep(t, opts, func(h *dsttest.Harness) {
		h.Host("dut", func(w *dst.World) {
			fsys := w.FS()
			f, err := fsys.OpenFile("race", os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
			must(err)
			x := new(int)
			var wg dst.WaitGroup
			wg.Go(w, func() {
				*x = 1 // the planted race's write
				_, err := f.WriteAt([]byte("a"), 0)
				must(err)
			})
			wg.Go(w, func() {
				w.Sleep(time.Millisecond)
				_, err := fsys.Stat("race")
				must(err)
				if *x == 42 { // the planted race's read
					panic("unreachable")
				}
			})
			wg.Wait()
			must(f.Close())
		}, dsttest.RootDisk(newDisk))
	})
	failed := map[uint64]error{}
	for _, r := range rep.Failed {
		failed[r.Seed] = r.Err
	}
	for seed := uint64(1); seed <= raceSeeds; seed++ {
		var re *dsttest.RaceError
		err := failed[seed]
		if !errors.As(err, &re) || !strings.Contains(re.Report, "devicetest/race.go") {
			t.Errorf("fs/race-between-calls (seed %d): a program race between two tasks, separated only by one's WriteAt and the other's Stat, wasn't reported (the seed's error: %v). A disk that orders its callers (a lock held across calls) hides the program's races from the race detector; under the baton it needs no lock", seed, err)
		}
	}
}
