package dsttest_test

import (
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
)

// Verifies: [nil-func-panics] (the harness)
// Fails if: a nil start, workload, Always or Final doesn't panic in setup
// at the call, naming it; or a nil optional hook (State, Progress, OnLoss
// with a nil lost, OnCorrupt, OnPanic) isn't taken as none: it fails the
// run, under losses, corruption and crashes.
func TestNilHooks(t *testing.T) {
	// A registration that doesn't panic as it should fails its run
	// (h.Failf): the seeds run in worker processes, so a variable of the
	// test's that setup wrote wouldn't reach the test.
	panicsNaming := func(h *dsttest.Harness, api string, f func()) {
		defer func() {
			if s, _ := recover().(string); !strings.Contains(s, api) || !strings.Contains(s, "nil func") {
				h.Failf("%s: didn't panic naming the API and \"nil func\": %q", api, s)
			}
		}()
		f()
	}
	opts := dsttest.Options{Seeds: 10, Faults: fault.Enable("host.power-loss", "host.lose", "disk.corrupt", "points.latency"),
		FaultPhase: time.Second, RecoveryPhase: time.Second}
	rep := dsttest.Sweep(t, opts, func(h *dsttest.Harness) {
		panicsNaming(h, `Harness.Host("m")`, func() { h.Host("m", nil) })
		panicsNaming(h, "Harness.Go", func() { h.Go(nil) })
		panicsNaming(h, `Harness.Always("a")`, func() { h.Always("a", nil) })
		panicsNaming(h, `Harness.Final("f")`, func() { h.Final("f", nil) })
		h.State(nil)
		h.Progress("p", nil)
		h.OnLoss(func(*dsttest.Host) bool { return true }, nil)
		h.OnCorrupt(nil)
		h.OnPanic(nil)
		for _, name := range []string{"a", "b", "c"} {
			h.Host(name, func(w *dst.World) {
				f, _ := w.FS().OpenFile("x", 0o102, 0o644) // O_RDWR|O_CREATE
				for {
					if f != nil {
						f.Write([]byte("data"))
					}
					w.Sleep(10 * time.Millisecond)
				}
			})
		}
	})
	if !rep.OK() {
		t.Fatalf("a nil start, workload or check didn't panic naming its call, or a nil optional hook failed the sweep: %v", rep.Failed[0].Err)
	}
}
