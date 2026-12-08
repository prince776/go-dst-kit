package simdisk_test

import (
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device/simdisk"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/internal/injector"
	"github.com/prince776/go-dst-kit/internal/simworld"
	"github.com/prince776/go-dst-kit/sim"
)

// slows is a disk's episode's "slow" spans, for the tests of device.Slower.
func slows(d *simdisk.Disk) []sim.Span {
	var out []sim.Span
	for _, p := range d.Timeline() {
		if p.What == "slow" {
			out = append(out, p.Span)
		}
	}
	return out
}

// Verifies: [episode-window] (Slower), [episode-skip] (Slower), [episode-heals] (Slower)
// Fails if: a Sync on a disk a Slower slows does not take the drawn factor
// times as long as it usually does (the sums of 30 Syncs, less than 10x);
// a second Slow while one runs, or a factor of 1 or less, reports done;
// Fast or StopFaults leaves a Sync slow, or leaves the "slow" span open;
// an episode's span does not run from its Slow's time to its Fast's; or a
// disk slow by the disk.slow property takes a Slower's Slow. (Against
// vacuity: the plain disk's Syncs do sleep, and its Slow does report done.)
func TestDiskSlower(t *testing.T) {
	sw := simworld.New(simworld.Options{Seed: 1})
	disk := sw.AddMachine("disk", simworld.MachineOptions{Disk: simdisk.Options{SyncLatency: 10 * time.Millisecond}})
	var base, slowed, resumed, afterStop time.Duration
	var t1, t2, s2, t3 time.Duration // the elapsed times of Slow, Fast, the second Slow, StopFaults
	var openWhileSlowed []sim.Span
	res := sw.Run(func(w *dst.World) {
		start := w.Now()
		elapsed := func() time.Duration { return w.Now().Sub(start) }
		f, err := disk.World.FS().OpenFile("f", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			t.Errorf("create: %v", err)
			return
		}
		sum := func(n int, cap time.Duration) time.Duration {
			var total time.Duration
			for range n {
				t0 := w.Now()
				if err := f.Sync(); err != nil {
					t.Errorf("sync: %v", err)
				}
				d := w.Now().Sub(t0)
				if d > cap {
					t.Errorf("a Sync took %v, over its cap %v", d, cap)
				}
				total += d
			}
			return total
		}

		base = sum(30, 100*time.Millisecond) // 30 × exp(10ms), each capped at 100ms
		if base < 50*time.Millisecond {
			t.Errorf("the disk's 30 Syncs slept %v in all; the test proves nothing", base)
		}
		if disk.SimDisk(0).Slow(0.5) {
			t.Errorf("Slow(0.5) reported done")
		}
		if disk.SimDisk(0).Slow(1) {
			t.Errorf("Slow(1) reported done")
		}
		t1 = elapsed()
		if !disk.SimDisk(0).Slow(100) {
			t.Errorf("Slow(100) on a plain disk reported nothing done")
		}
		if disk.SimDisk(0).Slow(50) {
			t.Errorf("a second Slow while an episode runs reported done")
		}
		openWhileSlowed = slows(disk.SimDisk(0))
		slowed = sum(30, 10*time.Second) // 30 × exp(1000ms), each capped at 10s
		disk.SimDisk(0).Fast()
		t2 = elapsed()
		resumed = sum(30, 100*time.Millisecond)

		// StopFaults ends an episode too, and closes its span.
		s2 = elapsed()
		if !disk.SimDisk(0).Slow(100) {
			t.Errorf("a second episode's Slow reported nothing done")
		}
		sum(3, 10*time.Second) // Syncs while the second episode runs
		t3 = elapsed()
		disk.SimDisk(0).StopFaults()
		afterStop = sum(10, time.Second)
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if slowed < 10*base {
		t.Errorf("30 Syncs took %v slowed vs %v usual; a x100 episode must be at least 10x", slowed, base)
	}
	if resumed > slowed/3 {
		t.Errorf("after Fast, 30 Syncs took %v; the episode is over (they took %v slowed)", resumed, slowed)
	}
	if afterStop > 3*time.Second {
		t.Errorf("after StopFaults, 10 Syncs took %v; the episode should be over", afterStop)
	}
	if len(openWhileSlowed) != 1 || !openWhileSlowed[0].Open {
		t.Errorf("while an episode runs the timeline shows %v, want one open span", openWhileSlowed)
	}
	sp := slows(disk.SimDisk(0))
	if len(sp) != 2 {
		t.Fatalf("the timeline shows %v slow spans, want 2", sp)
	}
	if sp[0] != (sim.Span{From: t1, To: t2}) {
		t.Errorf("the first episode's span is %v, want %v to %v (Slow's and Fast's times)", sp[0], t1, t2)
	}
	if sp[1] != (sim.Span{From: s2, To: t3}) {
		t.Errorf("the second episode's span is %v, want %v to %v (its Slow's and StopFaults' times)", sp[1], s2, t3)
	}
	if sp[1].From <= sp[0].To {
		t.Errorf("spans %v: the episodes overlap", sp)
	}
}

// Verifies: [episode-skip] (Slower)
// Fails if: a disk slow by the disk.slow property (its SyncLatency up at
// creation) takes a Slower's Slow, compounding the two. (Against vacuity:
// TestDiskSlower's plain disk takes it.)
func TestDiskSlowerRefusesPropertySlow(t *testing.T) {
	sw := simworld.New(simworld.Options{Seed: 2, Faults: injector.Exactly(fault.Mix{}, "disk.slow", 1, fault.Level(50, 50))})
	disk := sw.AddMachine("disk", simworld.MachineOptions{Disk: simdisk.Options{SyncLatency: time.Millisecond}})
	var refused bool
	var periods []sim.Span
	res := sw.Run(func(w *dst.World) {
		refused = !disk.SimDisk(0).Slow(10)
		for _, p := range disk.SimDisk(0).Timeline() {
			if p.What == "slow" {
				periods = append(periods, p.Span)
			}
		}
	})
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if !refused {
		t.Errorf("Slow(10) on a disk.slow disk reported done")
	}
	// The only "slow" on the timeline is the property's own (all run):
	// the refused Slow added no episode's span.
	if len(periods) != 1 || !periods[0].Open {
		t.Errorf("the refused Slow left the timeline with %v; want only the property's own open span", periods)
	}
}
