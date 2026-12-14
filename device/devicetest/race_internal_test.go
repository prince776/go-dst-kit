//go:build race

package devicetest

import (
	"flag"
	"runtime"
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/blobfs"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/hubnet"
	"github.com/prince776/go-dst-kit/sim"
)

type raceRecorder struct {
	testing.TB
	errs []string
}

func (r *raceRecorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, format)
}

// Verifies: [fs-race-between-calls], [race-retire-kept]
// Fails if: in a -race build, fs/race-between-calls fails the built-in
// disk or a user-written one (blobfs), or (negative) passes a disk that
// holds a sync.Mutex or a dst.Mutex across every call; on the default
// GOMAXPROCS and on one CPU (one worker: seed 2's race has seed 1's
// stacks). (Hand-broken: the planted write moved before the two tasks
// start, so no race, fails the built-in disk; no worker retirement after
// a kept race -> simdisk and blobfs fail on one CPU, seed 2's race
// unreported.)
func TestRaceSeenBetweenCalls(t *testing.T) {
	if !execution.Supported() {
		t.Skip("no worker processes here: race detection runs in them")
	}
	for _, c := range []struct {
		name string
		disk func(env sim.Env) device.Disk
		fail bool
	}{
		{"simdisk", dsttest.DefaultDisk, false},
		{"blobfs (a user's disk)", func(env sim.Env) device.Disk { return blobfs.New(env, blobfs.Bugs{}) }, false},
		{"lock disk (sync.Mutex)", func(env sim.Env) device.Disk { return racedev.NewLockDisk(dsttest.DefaultDisk(env)) }, true},
		{"lock disk (dst.Mutex)", func(env sim.Env) device.Disk { return racedev.NewWorldLockDisk(dsttest.DefaultDisk(env)) }, true},
	} {
		// On the default GOMAXPROCS, and on one CPU: one worker serves
		// both seeds, and the second seed's race (the same pair of
		// stacks) must still be reported in it (REVIEW-B F6).
		for _, procs := range []int{0, 1} {
			prev := runtime.GOMAXPROCS(procs)
			now := runtime.GOMAXPROCS(0)
			r := &raceRecorder{TB: t}
			fsRaceSeen(r, c.disk)
			runtime.GOMAXPROCS(prev)
			failed := len(r.errs) > 0 && strings.Contains(r.errs[0], "fs/race-between-calls")
			if failed != c.fail {
				t.Errorf("%s (GOMAXPROCS %d): fs/race-between-calls failed=%v, want %v (%d errors)", c.name, now, failed, c.fail, len(r.errs))
			}
		}
	}
}

// Verifies: [fs-race-between-calls] (in-process)
// Fails if: with -dst.inprocess (race detection, which runs in worker
// processes, off), fs/race-between-calls fails a disk, even one that
// hides races: it can't judge one there, so it says so and passes.
func TestRaceSeenInProcess(t *testing.T) {
	if err := flag.Set("dst.inprocess", "true"); err != nil {
		t.Fatal(err)
	}
	defer flag.Set("dst.inprocess", "false")
	r := &raceRecorder{TB: t}
	fsRaceSeen(r, func(env sim.Env) device.Disk { return racedev.NewLockDisk(dsttest.DefaultDisk(env)) })
	if len(r.errs) > 0 {
		t.Errorf("fs/race-between-calls in-process: %d errors (%s), want none: race detection is off there", len(r.errs), r.errs[0])
	}
}

// Verifies: [net-race-between-calls]
// Fails if: in a -race build, net/race-between-calls fails the built-in
// network or a user-written one (hubnet), or (negative) passes a network
// that holds a lock across every Dial and connection Write; on the
// default GOMAXPROCS and on one CPU. (Hand-broken: the planted write
// moved before the tasks start, so no race -> the built-in network
// fails.)
func TestRaceNetSeenBetweenCalls(t *testing.T) {
	if !execution.Supported() {
		t.Skip("no worker processes here: race detection runs in them")
	}
	for _, c := range []struct {
		name string
		net  func(env sim.Env) device.Network
		fail bool
	}{
		{"simnet", dsttest.DefaultNetwork, false},
		{"hubnet (a user's network)", func(env sim.Env) device.Network { return hubnet.New(env, hubnet.Bugs{}) }, false},
		{"lock network (sync.Mutex)", func(env sim.Env) device.Network { return racedev.NewLockNet(dsttest.DefaultNetwork(env)) }, true},
	} {
		for _, procs := range []int{0, 1} {
			prev := runtime.GOMAXPROCS(procs)
			now := runtime.GOMAXPROCS(0)
			r := &raceRecorder{TB: t}
			netRaceSeen(r, c.net)
			runtime.GOMAXPROCS(prev)
			failed := len(r.errs) > 0 && strings.Contains(r.errs[0], "net/race-between-calls")
			if failed != c.fail {
				t.Errorf("%s (GOMAXPROCS %d): net/race-between-calls failed=%v, want %v (%d errors)", c.name, now, failed, c.fail, len(r.errs))
			}
		}
	}
}
