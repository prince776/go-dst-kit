package dsttest

import (
	"reflect"
	"testing"
	"time"
)

// Verifies: [corrupt-class] (the draws)
// Fails if: over 300 seeds and four fault sets, a seed's Swarm differs
// from its draw without corruption in any field but CorruptEvery; a seed
// without Faults.Corrupt gets one; or the mean gap is outside a quarter
// to all of the fault phase (a minute here).
func TestCorruptDraws(t *testing.T) {
	all := Faults{Crash: true, Kill: true, Disk: true, DiskErrors: true, Gray: true, Corrupt: true}
	for _, f := range []Faults{{Corrupt: true}, {Crash: true, Disk: true}, all, AllFaults} {
		for seed := uint64(1); seed <= 300; seed++ {
			noCorrupt = true
			base := newSwarm(seed, f, time.Minute)
			noCorrupt = false
			got := newSwarm(seed, f, time.Minute)
			every := got.CorruptEvery
			if f.Corrupt != (every != 0) || (f.Corrupt && (every < 15*time.Second || every >= time.Minute)) {
				t.Fatalf("seed %d (%+v): corrupt every %v", seed, f, every)
			}
			got.CorruptEvery = 0
			if !reflect.DeepEqual(got, base) {
				t.Fatalf("seed %d (%+v): Swarm differs from its draw without corruption in more than CorruptEvery", seed, f)
			}
		}
	}
}
