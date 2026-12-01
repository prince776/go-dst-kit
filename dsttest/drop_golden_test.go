package dsttest_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// everyFault turns on every fault class the injector injects: crashes and
// kills, partitions, pauses, losses, disk fills and errors, corruption,
// gray failure (slow machines, links, disks), with machines that write and
// sync files so the disk faults have something to act on.
func everyFault() (dsttest.Options, func(h *dsttest.Harness)) {
	f := dsttest.AllFaults.Enable("process.kill", "host.lose", "disk.corrupt")
	o := dsttest.Options{Faults: f, FaultPhase: 3 * time.Second, RecoveryPhase: 200 * time.Millisecond, DeterminismChecks: -1}
	setup := func(h *dsttest.Harness) {
		h.OnLoss(func(*dsttest.Machine) bool { return true }, func(*dsttest.Machine) {})
		for _, n := range []string{"a", "b", "c", "d"} {
			h.Machine(n, func(w *dst.World) {
				for i := 0; ; i++ {
					if f, err := w.FS().OpenFile(fmt.Sprintf("f%d", i%3), os.O_RDWR|os.O_CREATE, 0o644); err == nil {
						f.Write([]byte("some bytes to write"))
						if i%4 == 0 {
							f.Sync()
						}
						f.Close()
					}
					w.Rand().Uint64()
					w.Sleep(time.Duration(1+w.Rand().IntN(5)) * time.Millisecond)
				}
			})
		}
	}
	return o, setup
}

// Verifies: [drop-keeps-draws]
// A path whose Drop names only events that never fire runs exactly as the
// path without it: every scheduling decision of 12 seeds under every
// built-in fault hashes the same; and the runs reach the faults (the
// machines really write). Fails if numbering, or the drop handling,
// changes a run with nothing dropped, or if a fault is never reached.
func TestNoDropRunsAsBefore(t *testing.T) {
	o, setup := everyFault()
	cover := map[string]int{}
	for seed := uint64(1); seed <= 12; seed++ {
		a := dsttest.RunPath(dsttest.Path{Seed: seed}, o, setup, nil)
		b := dsttest.RunPath(dsttest.Path{Seed: seed, Drop: []int{1 << 30}}, o, setup, nil)
		if a.Fingerprint != b.Fingerprint || a.Steps != b.Steps {
			t.Fatalf("seed %d: a drop of an event that never fires changed the run (%x/%d vs %x/%d)", seed, a.Fingerprint, a.Steps, b.Fingerprint, b.Steps)
		}
		for k, n := range a.Coverage {
			cover[k] += n
		}
	}
	for _, m := range []string{"fault: host.power-loss", "fault: process.kill", "fault: link.cut", "fault: host.pause", "fault: host.lose", "fault: disk.full", "fault: host.slow", "a crash lost an unsynced write", "an fsync failed (EIO)", "silent corruption (bit flip)"} {
		if cover[m] == 0 {
			t.Errorf("no seed reached %q", m)
		}
	}
}
