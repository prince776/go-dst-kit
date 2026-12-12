package hubnet_test

import (
	"errors"
	"fmt"
	"io"
	"strings"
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
func hubWork(h *dsttest.Harness, leakListener bool) {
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
		// One connection is all it serves: close the listener. Left
		// open and unused during the final Sleep it is a leak, which
		// -dst.leaks reports: leakListener plants that.
		if !leakListener {
			if err := ln.Close(); err != nil {
				h.Fail(err)
				return
			}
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
// fingerprint, step count and simulated time as with tracking off.
// Fails if: tracking on changes a seed's fingerprint, step count or
// simulated time, or fails a run that succeeds with tracking off.
func TestTrackingDoesNotReschedule(t *testing.T) {
	opts := dsttest.Options{Faults: fault.Mix{}, FaultPhase: 2 * time.Second, RecoveryPhase: time.Second, DeterminismChecks: -1, Network: hub(hubnet.Bugs{})}
	off := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) { hubWork(h, false) }, nil)
	if off.Err != nil {
		t.Fatalf("tracking off: %v", off.Err)
	}
	onOpts := opts
	onOpts.Leaks = true
	on := dsttest.RunSeed(1, onOpts, func(h *dsttest.Harness) { hubWork(h, false) }, nil)
	if on.Err != nil {
		t.Fatalf("tracking on: %v", on.Err)
	}
	if on.Fingerprint != off.Fingerprint || on.Steps != off.Steps || on.SimTime != off.SimTime {
		t.Errorf("the schedule changed: off (%016x, %d steps, %v), on (%016x, %d steps, %v)",
			off.Fingerprint, off.Steps, off.SimTime, on.Fingerprint, on.Steps, on.SimTime)
	}
}

// Verifies: [leaks-unreachable-while-open]
// A user-written network's handles reach the World layer's registry: the
// workload that drops its listener open is reported as a leak with the
// Leaks option, naming the listener, and its twin that closes it passes.
// It is also what makes the schedule test above non-vacuous: nothing
// else tells "tracked, and the same schedule" from "never tracked".
// Fails if: hubnet's handles are never registered (the planted leak
// passes); the twin is reported; or the planted run fails without the
// option (the leak is then not the only difference).
func TestHubnetLeakIsReported(t *testing.T) {
	opts := dsttest.Options{Faults: fault.Mix{}, FaultPhase: 2 * time.Second, RecoveryPhase: time.Second, DeterminismChecks: -1, Network: hub(hubnet.Bugs{}), Leaks: true}
	if res := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) { hubWork(h, false) }, nil); res.Err != nil {
		t.Fatalf("the twin that closes its listener: %v", res.Err)
	}
	res := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) { hubWork(h, true) }, nil)
	var le *dsttest.LeakError
	if !errors.As(res.Err, &le) || !strings.Contains(le.Error(), "listener") {
		t.Fatalf("the planted listener leak: %v, want a leak naming the listener", res.Err)
	}
	opts.Leaks = false
	if res := dsttest.RunSeed(1, opts, func(h *dsttest.Harness) { hubWork(h, true) }, nil); res.Err != nil {
		t.Errorf("the planted leak without the option: %v", res.Err)
	}
}
