package dsttest_test

import (
	"strings"
	"sync"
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
	var bad []string
	var mu sync.Mutex // seeds run in parallel
	panicsNaming := func(api string, f func()) {
		defer func() {
			if s, _ := recover().(string); !strings.Contains(s, api) || !strings.Contains(s, "nil func") {
				mu.Lock()
				bad = append(bad, api+": "+s)
				mu.Unlock()
			}
		}()
		f()
	}
	opts := dsttest.Options{Seeds: 10, Faults: fault.Enable("host.power-loss", "host.lose", "disk.corrupt", "points.latency"),
		FaultPhase: time.Second, RecoveryPhase: time.Second}
	rep := dsttest.Sweep(opts, func(h *dsttest.Harness) {
		panicsNaming(`Harness.Host("m")`, func() { h.Host("m", nil) })
		panicsNaming(`Harness.Host("m")`, func() { h.Machine("m", nil) })
		panicsNaming("Harness.Go", func() { h.Go(nil) })
		panicsNaming(`Harness.Always("a")`, func() { h.Always("a", nil) })
		panicsNaming(`Harness.Final("f")`, func() { h.Final("f", nil) })
		h.State(nil)
		h.Progress("p", nil)
		h.OnLoss(func(*dsttest.Machine) bool { return true }, nil)
		h.OnCorrupt(nil)
		h.OnPanic(nil)
		for _, name := range []string{"a", "b", "c"} {
			h.Machine(name, func(w *dst.World) {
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
	if len(bad) > 0 {
		t.Fatalf("%d registrations didn't panic naming the API:\n%s", len(bad), strings.Join(bad, "\n"))
	}
	if !rep.OK() {
		t.Fatalf("nil optional hooks failed the sweep: %v", rep.Failed[0].Err)
	}
}
