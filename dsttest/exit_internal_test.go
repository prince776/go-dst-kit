package dsttest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Verifies: [exit-restarts]
// Fails if: a host process that calls dst.Exit isn't restarted by its
// supervisor (its next boot never comes), its deferred function runs, its
// code isn't LastExit's and logged, or the markers for code 0 and a
// non-zero code aren't counted; a process whose start function returns
// is down afterwards (a start function is an init, not main); or a
// dst.Exit from the test's own goroutines doesn't fail the run.
func TestExitRestarts(t *testing.T) {
	var boots, deferred int
	var p *Process
	var host *Host
	var log []string
	r := runSeed(1, Options{FaultPhase: 5 * time.Second, RecoveryPhase: 5 * time.Second}, func(h *Harness) {
		host = h.Host("db", func(w *dst.World) {
			boots++
			n := boots
			if n > 3 {
				return // an init: the process stays up
			}
			w.Go(func() {
				defer func() { deferred++ }()
				w.Sleep(10 * time.Millisecond)
				dst.Exit(w, n-1) // 0, then 1, then 2
			})
		})
		p = host.Processes()[0]
	}, func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) })
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	code, ok := p.LastExit()
	if boots != 4 || deferred != 0 || !ok || code != 2 || host.Dead() {
		t.Fatalf("boots %d (want 4), defers ran %d, LastExit %d %v (want 2), down at the end %v", boots, deferred, code, ok, host.Dead())
	}
	if r.Coverage["process exited (code 0)"] == 0 || r.Coverage["process exited (non-zero code)"] == 0 {
		t.Fatalf("markers: %v", r.Coverage)
	}
	if !strings.Contains(strings.Join(log, "\n"), "db exited with code 1") {
		t.Fatal("the exit isn't logged with its code")
	}
	// From the test's own goroutines: the run fails.
	r = runSeed(1, Options{FaultPhase: time.Second, RecoveryPhase: time.Second}, func(h *Harness) {
		h.Go(func(w *dst.World) { dst.Exit(w, 0) })
	}, nil)
	if r.Err == nil || !strings.Contains(r.Err.Error(), "test's own goroutines") {
		t.Fatalf("dst.Exit from h.Go: got %v", r.Err)
	}
}
