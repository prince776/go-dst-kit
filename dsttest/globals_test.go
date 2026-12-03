package dsttest_test

import (
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
)

// requests is a package-level counter, the shape [flags-mutable-global]
// reports: written by the simulated process, outside init.
var requests int

// Verifies: [globals-outlive-processes]
// A host's process counts requests in a package-level variable and in a
// field of an instance its start function makes. After a power loss and
// a restart, the new process's instance starts at 0, while the package
// variable still holds what the dead process counted. Fails if the
// restarted process saw a fresh package variable (the law, and the docs
// telling users to keep state in instances, would be wrong) or didn't
// restart at all.
func TestGlobalsOutliveProcesses(t *testing.T) {
	type server struct{ requests int }
	requests = 0
	var boots []struct{ global, instance int }
	r := dsttest.RunSeed(1, dsttest.Options{FaultPhase: 200 * time.Millisecond, RecoveryPhase: 100 * time.Millisecond, DeterminismChecks: -1},
		func(h *dsttest.Harness) {
			db := h.Host("db", func(w *dst.World) {
				s := &server{}
				boots = append(boots, struct{ global, instance int }{requests, s.requests})
				for {
					requests++
					s.requests++
					w.Sleep(10 * time.Millisecond)
				}
			})
			h.Go(func(w *dst.World) {
				w.Sleep(55 * time.Millisecond)
				db.PowerOff()
				db.PowerOn()
			})
		}, nil)
	if r.Err != nil {
		t.Fatal(r.Err)
	}
	if len(boots) != 2 {
		t.Fatalf("%d boots, want 2 (the restart didn't run the start function again?)", len(boots))
	}
	if boots[1].instance != 0 {
		t.Fatalf("the restarted process's instance started at %d", boots[1].instance)
	}
	if boots[1].global == 0 {
		t.Fatal("the restarted process saw a fresh package variable: package state would be per process")
	}
}
