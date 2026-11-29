package dsttest_test

import (
	"fmt"
	"hash/fnv"
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// everyFault turns on every fault class the nemesis injects: crashes and
// kills, partitions, pauses, losses, disk fills and errors, corruption,
// gray failure (slow machines, links, disks), with machines that write and
// sync files so the disk faults have something to act on.
func everyFault() (dsttest.Options, func(h *dsttest.Harness)) {
	f := dsttest.AllFaults
	f.Kill, f.Loss, f.Corrupt = true, true, true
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

// noDropFingerprint hashes 12 seeds' run fingerprints (each a hash of
// every scheduling decision) under every fault class, and reports the
// fault markers the runs reached.
func noDropFingerprint() (uint64, map[string]int) {
	o, setup := everyFault()
	h := fnv.New64a()
	cover := map[string]int{}
	for seed := uint64(1); seed <= 12; seed++ {
		r := dsttest.RunSeed(seed, o, setup, nil)
		fmt.Fprintf(h, "%d:%x:%d;", seed, r.Fingerprint, r.Steps)
		for k, n := range r.Coverage {
			cover[k] += n
		}
	}
	return h.Sum64(), cover
}

// Verifies: [fault-event-drop]
// A path without drops runs exactly as it did before fault events were
// numbered: every scheduling decision of 12 seeds under every fault class
// hashes to what go-dst-kit 6ea3954 (main before Path.Drop) gave, and the
// runs reach the disk faults (the machines really write: the golden was
// once taken with an open flag that created no file on darwin). Fails if
// numbering, or a dropped event's handling, changes a run with nothing
// dropped, or if the machines stop writing.
func TestNoDropRunsAsBefore(t *testing.T) {
	const before = 0x98b0dff358117331 // go-dst-kit 6ea3954 with this setup (checked there)
	got, cover := noDropFingerprint()
	for _, m := range []string{"fault: a machine crashed", "fault: the network partitioned", "fault: a machine paused", "fault: a machine was lost for good", "a disk filled up", "a slow machine stalled", "a crash lost an unsynced write", "an fsync failed (EIO)", "fault: silent corruption (bit flip)"} {
		if cover[m] == 0 {
			t.Errorf("no seed reached %q: the fingerprint doesn't cover that class", m)
		}
	}
	if got != before {
		t.Fatalf("fingerprint %#x, want %#x (6ea3954's): a path without drops runs differently", got, uint64(before))
	}
}
