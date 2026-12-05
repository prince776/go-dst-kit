package dsttest

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/fault"
)

// Verifies: [faults-line-says-test-power-off]
// Fails if: a run whose Final powered a host off reports only "faults:
// none" (the wal trial's report hid that the crash model had been
// applied), the clause names the wrong host or is lost crossing to the
// parent process, or a fault's power-off is listed as the test's.
func TestFaultsLineSaysTestPowerOff(t *testing.T) {
	setup := func(h *Harness) {
		m := h.Host("db", func(w *dst.World) { w.Sleep(time.Hour) })
		h.Host("other", func(w *dst.World) { w.Sleep(time.Hour) })
		h.Final("durable", func(w *dst.World) error {
			m.PowerOff()
			return errors.New("lost a write")
		})
	}
	res := runSeed(1, Options{Faults: fault.Mix{}, FaultPhase: time.Second, RecoveryPhase: 100 * time.Millisecond}, setup, nil)
	if res.Err == nil {
		t.Fatal("the run passed")
	}
	want := "none; the test itself powered off db (its disk kept only what was durable)"
	if got := faultsReport(res); got != want {
		t.Errorf("faults line %q, want %q", got, want)
	}
	// Across processes: the worker's record carries it.
	rr, err := decodeResult(encodeResult(resultRecord{R: res}))
	if err != nil {
		t.Fatal(err)
	}
	if got := faultsReport(rr.R); got != want {
		t.Errorf("decoded faults line %q, want %q", got, want)
	}
	// A fault's power-off isn't the test's.
	faulted := runSeed(1, Options{Faults: alwaysOn("host.power-loss"), FaultPhase: 20 * time.Second, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1}, func(h *Harness) {
		for _, name := range []string{"a", "b", "c"} {
			h.Host(name, func(w *dst.World) { w.Sleep(time.Hour) })
		}
		h.Go(func(w *dst.World) { w.Sleep(20 * time.Second) }) // a workload: the fault phase runs
	}, nil)
	if faulted.Coverage["host powered off"] == 0 {
		t.Fatalf("against vacuity: the fault powered nothing off: %v err %v faults %s events %d", faulted.Coverage, faulted.Err, faultsLine(faulted.Faults), faulted.FaultEvents)
	}
	if got := faultsReport(faulted); strings.Contains(got, "the test itself") {
		t.Errorf("a fault's power-off reported as the test's: %q", got)
	}
}
