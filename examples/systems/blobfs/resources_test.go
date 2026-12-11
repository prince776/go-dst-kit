package blobfs_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/device"
	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/systems/blobfs"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

// blobWork is the schedule workload: host "db" appends three records to
// a log on a blobfs (a user-written disk), syncing each, reads the log
// back through the same file name, closes the file and parks; the final
// check reads the log again, so a run that wrote nothing fails.
func blobWork(h *dsttest.Harness) {
	h.Host("db", func(w *dst.World) {
		fsys := w.FS()
		f, err := fsys.OpenFile("log", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
		if err != nil {
			h.Fail(err)
			return
		}
		for i := range 3 {
			if _, err := fmt.Fprintf(f, "rec %d\n", i); err != nil {
				h.Fail(err)
				return
			}
			for f.Sync() != nil { // a failed Sync is retried: blobfs keeps the data dirty
				w.Sleep(time.Millisecond)
			}
		}
		b, err := dst.ReadFile(fsys, "log")
		if err != nil || string(b) != "rec 0\nrec 1\nrec 2\n" {
			h.Failf("read back %q, %v", b, err)
			return
		}
		if err := f.Close(); err != nil {
			h.Fail(err)
			return
		}
		w.Sleep(time.Hour)
	}, dsttest.RootDisk(func(env sim.Env) device.Disk {
		return blobfs.New(env, blobfs.Bugs{})
	}))
	h.Final("the log holds the records", func(*dst.World) error {
		b, err := dst.ReadFile(h.Hosts()[0].World().FS(), "log")
		if err != nil {
			return err
		}
		if string(b) != "rec 0\nrec 1\nrec 2\n" {
			return fmt.Errorf("the log is %q", b)
		}
		return nil
	})
}

// Verifies: [leak-no-schedule-change]
// Tracking doesn't schedule: with the Leaks option on, the same seed's
// run over blobfs -- a user-written disk -- gives the same fingerprint,
// step count and simulated time as with tracking off, and the on run's
// registry holds the workload's handles: the log's own and the
// read-back's, both closed.
// Fails if: tracking on changes a seed's fingerprint, step count or
// simulated time, or fails a run that succeeds with tracking off; the
// off run makes a registry, or the on run's doesn't, caps, or recorded
// no closes (the World layer never handed blobfs's handles to the
// registry -- the schedule comparison above would then prove nothing);
// or the final check passes on a run that wrote nothing (the workload's
// own read-back catches that inside the run, the final check at its
// end).
func TestTrackingDoesNotReschedule(t *testing.T) {
	opts := dsttest.Options{Faults: fault.Mix{}, FaultPhase: 2 * time.Second, RecoveryPhase: time.Second, DeterminismChecks: -1}
	var hOff *dsttest.Harness
	off := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) { hOff = h; blobWork(h) }, nil)
	if off.Err != nil {
		t.Fatalf("tracking off: %v", off.Err)
	}
	onOpts := opts
	onOpts.Leaks = true
	var hOn *dsttest.Harness
	on := dsttest.RunSeed(1, onOpts, func(h *dsttest.Harness) { hOn = h; blobWork(h) }, nil)
	if on.Err != nil {
		t.Fatalf("tracking on: %v", on.Err)
	}
	if on.Fingerprint != off.Fingerprint || on.Steps != off.Steps || on.SimTime != off.SimTime {
		t.Errorf("the schedule changed: off (%016x, %d steps, %v), on (%016x, %d steps, %v)",
			off.Fingerprint, off.Steps, off.SimTime, on.Fingerprint, on.Steps, on.SimTime)
	}
	if st, ok := hOff.ResourceStats(); ok {
		t.Errorf("tracking off: a registry was made: %+v", st)
	}
	st, ok := hOn.ResourceStats()
	if !ok {
		t.Fatal("tracking on: no registry")
	}
	if st.Capped {
		t.Error("the registry capped: the totals are floors")
	}
	if st.Closed < 2 {
		t.Errorf("the registry recorded %+v: the log's own handle and the read-back's went untracked", st)
	}
	if st.Open != 0 {
		t.Errorf("the run ended with %d handles open; blobWork closes every one it opens", st.Open)
	}
}
