package dsttest

import (
	"reflect"
	"testing"
	"time"
)

// Verifies: [disk-dirs-unordered]
// Fails if: over 300 seeds and four fault sets, a seed's Swarm differs
// from its draw without unordered directories in any field but
// DiskUnorderedDirs; a seed without Disk faults, or with an ordered disk,
// gets them; or (against vacuity) the share of unordered-disk Disk seeds
// with them isn't about half.
func TestDiskDirsUnordered(t *testing.T) {
	const seeds = 300
	all := Faults{Crash: true, Kill: true, Partition: true, Disk: true, Network: true, Pause: true, Gray: true, Loss: true, DiskErrors: true}
	on, eligible := 0, 0
	for _, f := range []Faults{{Disk: true}, {Crash: true, Disk: true}, all, {Crash: true, Partition: true}} {
		for seed := uint64(1); seed <= seeds; seed++ {
			noDiskDirs = true
			base := newSwarm(seed, f, time.Minute)
			noDiskDirs = false
			got := newSwarm(seed, f, time.Minute)
			u := got.DiskUnorderedDirs
			if u && (!f.Disk || got.DiskOrdered) {
				t.Fatalf("seed %d (%+v): unordered directories with Disk %v, ordered disk %v", seed, f, f.Disk, got.DiskOrdered)
			}
			got.DiskUnorderedDirs = false
			if !reflect.DeepEqual(got, base) {
				t.Fatalf("seed %d (%+v): Swarm differs from its draw without unordered directories in more than DiskUnorderedDirs:\n got %+v\nbase %+v", seed, f, got, base)
			}
			if f == (Faults{Disk: true}) && !got.DiskOrdered {
				eligible++
				if u {
					on++
				}
			}
		}
	}
	if eligible < 50 {
		t.Fatalf("only %d of %d Disk seeds have an unordered disk", eligible, seeds)
	}
	if share := float64(on) / float64(eligible); share < 0.38 || share > 0.62 {
		t.Errorf("%d of %d unordered-disk Disk seeds have unordered directories (%.2f), want about half", on, eligible, share)
	}
	t.Logf("%d of %d unordered-disk Disk seeds have unordered directories", on, eligible)
}
