package dsttest

import (
	"reflect"
	"testing"
	"time"
)

// Verifies: [gray-disk-stalls] (the draws)
// Fails if: over 300 seeds and four fault sets, a seed's Swarm differs
// from its draw without disk stalls in any field but DiskStallShare and
// DiskStallEvery and DiskStallMax; a seed without Gray gets stalls; the
// mean gap is outside a quarter to all of the fault phase (a minute here),
// or the longest stall isn't the fault phase capped at 30s; or (against
// vacuity) the share of Gray seeds with stalls isn't about half, or none
// has every machine stalling.
func TestDiskStallDraws(t *testing.T) {
	const seeds = 300
	all := Faults{Crash: true, Kill: true, Partition: true, Disk: true, Network: true, Pause: true, Gray: true, Loss: true, DiskErrors: true}
	on, full := 0, 0
	for _, f := range []Faults{{Gray: true}, {Crash: true, Disk: true}, all, {Gray: true, Partition: true}} {
		for seed := uint64(1); seed <= seeds; seed++ {
			noDiskStalls = true
			base := newSwarm(seed, f, time.Minute)
			noDiskStalls = false
			got := newSwarm(seed, f, time.Minute)
			share, every, longest := got.DiskStallShare, got.DiskStallEvery, got.DiskStallMax
			if !f.Gray && (share != 0 || every != 0 || longest != 0) {
				t.Fatalf("seed %d (%+v): disk stalls without Gray: %v every %v", seed, f, share, every)
			}
			if share > 0 && (every < 15*time.Second || every >= time.Minute || share > 1 || longest != 30*time.Second) {
				t.Fatalf("seed %d (%+v): disk stalls %v every %v", seed, f, share, every)
			}
			got.DiskStallShare, got.DiskStallEvery, got.DiskStallMax = 0, 0, 0
			if !reflect.DeepEqual(got, base) {
				t.Fatalf("seed %d (%+v): Swarm differs from its draw without disk stalls in more than their fields:\n got %+v\nbase %+v", seed, f, got, base)
			}
			if f == (Faults{Gray: true}) && share > 0 {
				on++
				if share == 1 {
					full++
				}
			}
		}
	}
	if s := float64(on) / seeds; s < 0.4 || s > 0.6 || full == 0 {
		t.Errorf("%d of %d Gray seeds stall disks (%.2f), %d of them all machines; want about half, some all", on, seeds, s, full)
	}
	t.Logf("%d of %d Gray seeds stall disks, %d of them every machine's", on, seeds, full)
}
