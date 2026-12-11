package hubnet_test

import (
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/systems/hubnet"
	"github.com/prince776/go-dst-kit/fault"
)

// hubWork is the schedule workload: host "srv" (a hubnet, a user-written
// network) listens on srv:7, accepts one connection, reads an increment
// and answers "ok"; host "cli" dials it, sends "inc 1\n", reads the
// answer and closes; both park, and the final check says the server saw
// the increment, so a run in which no bytes moved fails.
func hubWork(h *dsttest.Harness) {
	got := ""
	h.Host("srv", func(w *dst.World) {
		ln, err := w.Net().Listen("tcp", "srv:7")
		if err != nil {
			h.Fail(err)
			return
		}
		c, err := ln.Accept()
		if err != nil {
			h.Fail(err)
			return
		}
		// One connection is all it serves: close the listener (left open
		// and unused during the final Sleep it is a leak, which -dst.leaks
		// reports).
		if err := ln.Close(); err != nil {
			h.Fail(err)
			return
		}
		buf := make([]byte, 6) // "inc 1\n"
		if _, err := io.ReadFull(c, buf); err != nil {
			h.Fail(err)
			return
		}
		got = string(buf)
		if _, err := c.Write([]byte("ok\n")); err != nil {
			h.Fail(err)
			return
		}
		if err := c.Close(); err != nil {
			h.Fail(err)
			return
		}
		w.Sleep(time.Hour)
	})
	h.Host("cli", func(w *dst.World) {
		c, err := w.Net().Dial("tcp", "srv:7")
		if err != nil {
			h.Fail(err)
			return
		}
		if _, err := c.Write([]byte("inc 1\n")); err != nil {
			h.Fail(err)
			return
		}
		buf := make([]byte, 3) // "ok\n"
		if _, err := io.ReadFull(c, buf); err != nil {
			h.Fail(err)
			return
		}
		if string(buf) != "ok\n" {
			h.Failf("read %q, want ok", buf)
			return
		}
		if err := c.Close(); err != nil {
			h.Fail(err)
			return
		}
		w.Sleep(time.Hour)
	})
	h.Final("the server saw the increment", func(*dst.World) error {
		if got != "inc 1\n" {
			return fmt.Errorf("the server read %q, want %q", got, "inc 1\n")
		}
		return nil
	})
}

// Verifies: [leak-no-schedule-change]
// Tracking doesn't schedule: with the Leaks option on, the same seed's
// run over hubnet -- a user-written network -- gives the same
// fingerprint, step count and simulated time as with tracking off, and
// the on run's registry holds the workload's handles: the two conns,
// closed (the server's listener stays open: hubWork never closes it).
// Fails if: tracking on changes a seed's fingerprint, step count or
// simulated time, or fails a run that succeeds with tracking off; the
// off run makes a registry, or the on run's doesn't, caps, or recorded
// no conn closes (the World layer never handed hubnet's handles to the
// registry -- the schedule comparison above would then prove nothing);
// or the final check passes on a run in which the server read nothing
// (the workload's own read-back catches that inside the run, the final
// check at its end).
func TestTrackingDoesNotReschedule(t *testing.T) {
	opts := dsttest.Options{Faults: fault.Mix{}, FaultPhase: 2 * time.Second, RecoveryPhase: time.Second, DeterminismChecks: -1, Network: hub(hubnet.Bugs{})}
	var hOff *dsttest.Harness
	off := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) { hOff = h; hubWork(h) }, nil)
	if off.Err != nil {
		t.Fatalf("tracking off: %v", off.Err)
	}
	onOpts := opts
	onOpts.Leaks = true
	var hOn *dsttest.Harness
	on := dsttest.RunSeed(1, onOpts, func(h *dsttest.Harness) { hOn = h; hubWork(h) }, nil)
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
		t.Errorf("the registry recorded %+v: the two conns' closes went untracked", st)
	}
}
