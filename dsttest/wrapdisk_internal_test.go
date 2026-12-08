package dsttest

import (
	"fmt"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// thinDisk wraps a disk with nothing but device.Disk's methods.
type thinDisk struct{ device.Disk }

// unwrapping is thinDisk saying what it wraps.
type unwrapping struct{ thinDisk }

func (u unwrapping) Unwrap() any { return u.Disk }

// fsUnwrapping is thinDisk saying what it wraps as a dst.FS (the shape a
// wrapper of the filesystem alone has).
type fsUnwrapping struct{ thinDisk }

func (u fsUnwrapping) Unwrap() dst.FS { return u.Disk }

// Verifies: [wrapper-keeps-capabilities]
// Fails if: a disk wrapped by a type with only device.Disk's methods, but
// an Unwrap (Unwrap() any, or Unwrap() dst.FS), loses LockFile, or never
// fills, stalls or corrupts (its own full and stalled periods, OnCorrupt)
// over 20 seeds that turn disk.full, disk.stall and disk.corrupt on; or
// (the negative) the same wrapper without Unwrap does any of them.
func TestWrapperKeepsCapabilities(t *testing.T) {
	run := func(wrap func(device.Disk) device.Disk) (map[string]int, []string) {
		hits := map[string]int{}
		var bad []string
		for seed := uint64(1); seed <= 20; seed++ {
			res := runSeed(seed, Options{Faults: fault.Enable("disk.full", "disk.stall", "disk.corrupt").
				Set("disk.full", fault.OffShare(0)).Set("disk.corrupt", fault.OffShare(0)),
				FaultPhase: 4 * time.Second, RecoveryPhase: 100 * time.Millisecond}, func(h *Harness) {
				h.OnCorrupt(func(*Host, Corruption) { hits["disk.corrupt"]++ })
				var m *Host
				m = h.Host("a", func(w *dst.World) {
					if _, err := dst.LockFile(w.FS(), "LOCK"); err != nil {
						bad = append(bad, fmt.Sprintf("seed %d: LockFile: %v", seed, err))
					}
					for i := 0; ; i++ {
						dst.WriteFile(w.FS(), fmt.Sprintf("f%d", i%3), []byte("some data to corrupt"), 0o644)
						w.Sleep(20 * time.Millisecond)
					}
				}, RootDisk(func(env sim.Env) device.Disk { return wrap(DefaultDisk(env)) }))
				h.Final("note what the disk did", func(*dst.World) error {
					// What happened to the disk, not only that a fault
					// fired: periods it reports itself, and corruptions.
					hits["disk.full"] += len(m.Timeline().Of(Full).Intervals())
					hits["disk.stall"] += len(m.Timeline().Of(Stalled).Intervals())
					return nil
				})
			}, nil)
			if res.Err != nil {
				bad = append(bad, fmt.Sprintf("seed %d: %v", seed, res.Err))
			}
		}
		return hits, bad
	}
	for name, wrap := range map[string]func(device.Disk) device.Disk{
		"Unwrap() any":    func(d device.Disk) device.Disk { return unwrapping{thinDisk{d}} },
		"Unwrap() dst.FS": func(d device.Disk) device.Disk { return fsUnwrapping{thinDisk{d}} },
	} {
		hits, bad := run(wrap)
		for _, e := range bad {
			t.Errorf("%s: %s", name, e)
		}
		for _, f := range []string{"disk.full", "disk.stall", "disk.corrupt"} {
			if hits[f] == 0 {
				t.Errorf("%s: %s never acted on the wrapped disk in 20 seeds", name, f)
			}
		}
	}
	hits, _ := run(func(d device.Disk) device.Disk { return thinDisk{d} })
	if hits["disk.full"]+hits["disk.stall"]+hits["disk.corrupt"] > 0 {
		t.Errorf("without Unwrap, the wrapper was acted on: %v (the test can't tell Unwrap matters)", hits)
	}
}
