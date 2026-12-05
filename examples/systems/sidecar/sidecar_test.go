package sidecar_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/systems/sidecar"
	"github.com/prince776/go-dst-kit/fault"
)

func harness(bugs sidecar.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		var srv *sidecar.Server
		db := h.Host("db", func(w *dst.World) {
			srv = sidecar.NewServer(w, bugs) // a restart: a new server, no locks
			ln, err := w.Net().Listen("tcp", "db:1")
			if err != nil {
				h.Failf("listen: %v", err)
				return
			}
			srv.Serve(ln)
		})
		h.Process(db, "proxy", func(w *dst.World) {
			ln, err := w.Net().Listen("tcp", "db:2")
			if err != nil {
				h.Failf("proxy listen: %v", err)
				return
			}
			sidecar.Proxy(w, ln, "db:1")
		})
		for i := range 3 {
			h.Go(func(w *dst.World) {
				cl := sidecar.NewClient(w, "db:2")
				for h.Phase() == dsttest.Faulty {
					cl.WithLock("x", time.Duration(1+i)*10*time.Millisecond)
					w.Sleep(20 * time.Millisecond)
				}
			})
		}
		h.Final("every lock released", func(*dst.World) error {
			if held := srv.Held(); len(held) > 0 {
				return fmt.Errorf("locks still held: %v", held)
			}
			return nil
		})
	}
}

// The recovery phase is 5s: a dial begun while the host was off connects at
// one of its SYN's retransmissions (1s apart), not at the moment the power
// returns: a workload's last dial was seen to connect 2.04s into recovery.
func opts(faults fault.Mix) dsttest.Options {
	return dsttest.Options{Seeds: 300, Faults: faults, FaultPhase: 5 * time.Second, RecoveryPhase: 5 * time.Second}
}

// Verifies: [locks-released]
// Fails if: a lock is still held at the end, under process kills (either
// process alone) and power losses (SessionsOutliveProxy's plant shows the
// check can fail).
func TestSidecar(t *testing.T) {
	dsttest.Run(t, opts(fault.Enable("process.kill", "host.power-loss", "points.latency")), harness(sidecar.Bugs{}))
}

// SessionsOutliveProxy is caught by killing the proxy alone.
func TestPlantedSessionsOutliveProxy(t *testing.T) {
	o := opts(fault.Enable("process.kill", "points.latency"))
	o.DeterminismChecks = -1
	rep := dsttest.Sweep(t, o, harness(sidecar.Bugs{SessionsOutliveProxy: true}))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught SessionsOutliveProxy", rep.Runs)
	}
	if f := rep.Failed[0]; !strings.Contains(f.Err.Error(), `"every lock released"`) {
		t.Fatalf("caught at seed %d for another reason: %v", f.Seed, f.Err)
	}
}

// Power losses end both processes together: the plant passes under them.
func TestSessionsOutliveProxyNeedsKills(t *testing.T) {
	o := opts(fault.Enable("host.power-loss", "points.latency"))
	o.Seeds = 100 // a control: with the fault class it lacks, these 100 seeds catch the plant
	o.DeterminismChecks = -1
	if rep := dsttest.Sweep(t, o, harness(sidecar.Bugs{SessionsOutliveProxy: true})); len(rep.Failed) > 0 {
		t.Fatalf("SessionsOutliveProxy failed under power losses alone: seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
}
