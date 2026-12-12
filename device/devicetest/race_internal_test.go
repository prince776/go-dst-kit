//go:build race

package devicetest

import (
	"strings"
	"testing"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/internal/racecorpus/racedev"
	"github.com/prince776/go-dst-kit/internal/sched"
	"github.com/prince776/go-dst-kit/sim"
)

type raceRecorder struct {
	testing.TB
	errs []string
}

func (r *raceRecorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, format)
}

// Fails if: under -race with the race switch on, fs/race-between-calls
// fails the built-in disk, or (negative) passes a disk that holds a
// sync.Mutex or a dst.Mutex across every call (race POC AW3).
func TestRaceSeenBetweenCalls(t *testing.T) {
	if !sched.RaceSim() {
		t.Skip("the race switch is off (DST_RACESIM=1)")
	}
	for _, c := range []struct {
		name string
		disk func(env sim.Env) device.Disk
		fail bool
	}{
		{"simdisk", dsttest.DefaultDisk, false},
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
