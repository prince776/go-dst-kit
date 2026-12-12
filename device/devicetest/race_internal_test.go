//go:build race

package devicetest

import (
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/execution"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/racecorpus/userdev/blobfs"
	"github.com/prince776/go-dst-kit/sim"
)

type raceRecorder struct {
	testing.TB
	errs []string
}

func (r *raceRecorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, format)
}

// Verifies: [fs-race-between-calls]
// Fails if: in a -race build, fs/race-between-calls fails the built-in
// disk or a user-written one (blobfs), or (negative) passes a disk that
// holds a sync.Mutex or a dst.Mutex across every call. (Hand-broken: the
// planted write moved before the two tasks start, so no race, fails the
// built-in disk.)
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
		r := &raceRecorder{TB: t}
		fsRaceSeen(r, c.disk)
		failed := len(r.errs) > 0 && strings.Contains(r.errs[0], "fs/race-between-calls")
		if failed != c.fail {
			t.Errorf("%s: fs/race-between-calls failed=%v, want %v (%d errors)", c.name, failed, c.fail, len(r.errs))
		}
	}
}
