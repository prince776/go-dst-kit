package dsttest

import (
	"reflect"
	"testing"
	"time"
)

// Verifies: [disk-meta-errors]
// Fails if: over 300 seeds and four fault sets, a seed's Swarm differs
// from its draw without directory-operation errors in any field but the
// four rates; a seed without DiskErrors gets one; a rate exceeds its cap;
// or (against vacuity) the share of DiskErrors seeds with each rate isn't
// about two thirds.
func TestDiskMetaErrors(t *testing.T) {
	const seeds = 300
	all := Faults{Crash: true, Kill: true, Partition: true, Disk: true, Network: true, Pause: true, Gray: true, Loss: true, DiskErrors: true}
	on := [4]int{}
	caps := [4]float64{0.005, 0.005, 0.05, 0.005}
	for _, f := range []Faults{{DiskErrors: true}, {Crash: true, Disk: true}, all, {Crash: true, Disk: true, DiskErrors: true}} {
		for seed := uint64(1); seed <= seeds; seed++ {
			noMetaErrors = true
			base := newSwarm(seed, f, time.Minute)
			noMetaErrors = false
			got := newSwarm(seed, f, time.Minute)
			rates := [4]float64{got.MetaErrProb, got.MetaNoSpaceProb, got.DirSyncErrProb, got.CloseErrProb}
			for i, p := range rates {
				if (!f.DiskErrors && p != 0) || p < 0 || p >= caps[i] {
					t.Fatalf("seed %d (%+v): rate %d is %v (cap %v, DiskErrors %v)", seed, f, i, p, caps[i], f.DiskErrors)
				}
				if f == (Faults{DiskErrors: true}) && p > 0 {
					on[i]++
				}
			}
			got.MetaErrProb, got.MetaNoSpaceProb, got.DirSyncErrProb, got.CloseErrProb = 0, 0, 0, 0
			if !reflect.DeepEqual(got, base) {
				t.Fatalf("seed %d (%+v): Swarm differs from its draw without them in more than the four rates:\n got %+v\nbase %+v", seed, f, got, base)
			}
		}
	}
	for i, n := range on {
		if share := float64(n) / seeds; share < 0.55 || share > 0.78 {
			t.Errorf("rate %d: %d of %d DiskErrors seeds (%.2f), want about two thirds", i, n, seeds, share)
		}
	}
	t.Logf("of %d DiskErrors seeds: dir ops %d, no space %d, dir fsync %d, close %d", seeds, on[0], on[1], on[2], on[3])
}
