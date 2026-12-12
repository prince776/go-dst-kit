package blobfs_test

import (
	"errors"
	"fmt"
	"os"
	"strings"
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
func blobWork(h *dsttest.Harness, leakFile bool) {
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
		// The log's own handle is dropped here, unclosed, in the planted
		// run: nothing reaches it, so -dst.leaks reports it.
		if !leakFile {
			if err := f.Close(); err != nil {
				h.Fail(err)
				return
			}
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
// step count and simulated time as with tracking off.
// Fails if: tracking on changes a seed's fingerprint, step count or
// simulated time, or fails a run that succeeds with tracking off.
func TestTrackingDoesNotReschedule(t *testing.T) {
	opts := dsttest.Options{Faults: fault.Mix{}, FaultPhase: 2 * time.Second, RecoveryPhase: time.Second, DeterminismChecks: -1}
	off := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) { blobWork(h, false) }, nil)
	if off.Err != nil {
		t.Fatalf("tracking off: %v", off.Err)
	}
	onOpts := opts
	onOpts.Leaks = true
	on := dsttest.RunSeed(1, onOpts, func(h *dsttest.Harness) { blobWork(h, false) }, nil)
	if on.Err != nil {
		t.Fatalf("tracking on: %v", on.Err)
	}
	if on.Fingerprint != off.Fingerprint || on.Steps != off.Steps || on.SimTime != off.SimTime {
		t.Errorf("the schedule changed: off (%016x, %d steps, %v), on (%016x, %d steps, %v)",
			off.Fingerprint, off.Steps, off.SimTime, on.Fingerprint, on.Steps, on.SimTime)
	}
}

// Verifies: [leaks-unreachable-while-open]
// A user-written disk's handles reach the World layer's registry: the
// workload that drops its log file open is reported as a leak with the
// Leaks option, naming the file, and its twin that closes it passes. It
// is also what makes the schedule test above non-vacuous: nothing else
// tells "tracked, and the same schedule" from "never tracked".
// Fails if: blobfs's handles are never registered (the planted leak
// passes); the twin is reported; or the planted run fails without the
// option (the leak is then not the only difference).
func TestBlobfsLeakIsReported(t *testing.T) {
	opts := dsttest.Options{Faults: fault.Mix{}, FaultPhase: 2 * time.Second, RecoveryPhase: time.Second, DeterminismChecks: -1, Leaks: true}
	if res := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) { blobWork(h, false) }, nil); res.Err != nil {
		t.Fatalf("the twin that closes its file: %v", res.Err)
	}
	res := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) { blobWork(h, true) }, nil)
	var le *dsttest.LeakError
	if !errors.As(res.Err, &le) || !strings.Contains(le.Error(), `"log"`) {
		t.Fatalf("the planted file leak: %v, want a leak naming the log file", res.Err)
	}
	opts.Leaks = false
	if res := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) { blobWork(h, true) }, nil); res.Err != nil {
		t.Errorf("the planted leak without the option: %v", res.Err)
	}
}
