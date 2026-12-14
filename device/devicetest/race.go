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
	"github.com/prince776/go-dst-kit/internal/runhook"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/sim"
)

// raceSeeds is how many seeds fsRaceSeen and netRaceSeen run.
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
	raceSeen(t, "fs/race-between-calls", "one's WriteAt and the other's Stat", dsttest.Options{}, func(h *dsttest.Harness) {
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
}

// netRaceSeen is Net's check net/race-between-calls, as fsRaceSeen for a
// network: task A writes a variable, then Writes on a connection; task B
// sleeps, Dials a second connection, then reads the variable. In Go
// nothing orders them (a socket write releases ioSync, a connect acquires
// nothing: $GOROOT/src/syscall/syscall_unix.go), so each seed must fail
// with the race. A network holding a lock of its own across its callers'
// calls hides it (the device contract's rule 4).
func netRaceSeen(t testing.TB, newNet func(env sim.Env) device.Network) {
	t.Helper()
	raceSeen(t, "net/race-between-calls", "one's Write and the other's Dial", dsttest.Options{Network: newNet}, func(h *dsttest.Harness) {
		h.Host("dut", func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "localhost:0")
			must(err)
			var wg dst.WaitGroup
			wg.Go(w, func() {
				for range 2 {
					c, err := ln.Accept()
					must(err)
					defer c.Close()
				}
			})
			c, err := w.Net().Dial("tcp", ln.Addr().String())
			must(err)
			x := new(int)
			wg.Go(w, func() {
				*x = 1 // the planted race's write
				_, err := c.Write([]byte("a"))
				must(err)
			})
			wg.Go(w, func() {
				w.Sleep(time.Millisecond)
				c2, err := w.Net().Dial("tcp", ln.Addr().String())
				must(err)
				if *x == 42 { // the planted race's read
					panic("unreachable")
				}
				must(c2.Close())
			})
			wg.Wait()
			must(c.Close())
			must(ln.Close())
		})
	})
}

// raceSeen sweeps prog with race detection on and fails t (naming check)
// unless every seed failed with a RaceError on the planted race (in this
// file): only in a -race build whose seeds run in worker processes.
func raceSeen(t testing.TB, check, between string, opts dsttest.Options, prog func(h *dsttest.Harness)) {
	t.Helper()
	if !sched.RaceBuild {
		return
	}
	if why := runhook.RaceOffWhy(t); why != "" {
		// Race detection runs in worker processes only: here it would be
		// off, every seed would pass, and a correct device would fail.
		t.Logf("devicetest: %s not run: race detection runs in worker processes, and this test's seeds run in its own (%s)", check, why)
		return
	}
	opts.Race, opts.Seeds, opts.FirstSeed, opts.KeepGoing = true, raceSeeds, 1, true
	opts.FaultPhase, opts.RecoveryPhase = 10*time.Millisecond, 10*time.Millisecond
	rep := dsttest.Sweep(t, opts, prog)
	failed := map[uint64]error{}
	for _, r := range rep.Failed {
		failed[r.Seed] = r.Err
	}
	for seed := uint64(1); seed <= raceSeeds; seed++ {
		var re *dsttest.RaceError
		err := failed[seed]
		if !errors.As(err, &re) || !strings.Contains(re.Report, "devicetest/race.go") {
			t.Errorf(check+" (seed %d): a program race between two tasks, separated only by "+between+", wasn't reported (the seed's error: %v). A device that orders its callers (a lock held across calls) hides the program's races from the race detector; under the baton it needs no lock", seed, err)
		}
	}
}
