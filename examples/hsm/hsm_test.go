package hsm_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/hsm"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/sim"
)

func harness(bugs hsm.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		h.Host("signer", func(w *dst.World) {
			s, err := hsm.NewService(w, dst.Device[hsm.Module](w, "hsm"), bugs)
			if err != nil {
				return // can't log in: the restart tries again
			}
			ln, err := w.Net().Listen("tcp", "signer:1")
			if err != nil {
				return
			}
			s.Serve(ln)
		}, dsttest.Device("hsm", func(env sim.Env) *hsm.Fake { return hsm.NewFake(env) }))
		unsigned := map[string]bool{}
		h.Go(func(w *dst.World) {
			for i := 0; h.Phase() == dsttest.Faulty; i++ {
				msg := fmt.Sprint("m", i)
				unsigned[msg] = true
				for try := 0; try < 100 && unsigned[msg]; try++ {
					if sig, err := hsm.Sign(w, "signer:1", msg); err == nil && sig == "sig("+msg+")" {
						delete(unsigned, msg)
					} else {
						w.Sleep(50 * time.Millisecond)
					}
				}
			}
		})
		h.Final("every request signed", func(*dst.World) error {
			if len(unsigned) > 0 {
				return fmt.Errorf("%d requests never signed", len(unsigned))
			}
			return nil
		})
	}
}

func opts(faults fault.Mix) dsttest.Options {
	return dsttest.Options{Seeds: 300, Faults: faults, FaultPhase: 5 * time.Second, RecoveryPhase: 5 * time.Second}
}

// Verifies: [every-request-signed]
// Fails if: a client's request is never signed, under process kills and
// power losses (ReuseSession's plant shows the check can fail).
func TestHSM(t *testing.T) {
	dsttest.Run(t, opts(fault.Enable("process.kill", "host.power-loss", "points.latency")), harness(hsm.Bugs{}))
}

// ReuseSession is caught by a kill: the fake ends the dead process's
// session (ProcessGone), and the reused ID is no one's.
func TestPlantedReuseSession(t *testing.T) {
	o := opts(fault.Enable("process.kill", "points.latency"))
	o.DeterminismChecks = -1
	rep := dsttest.Sweep(o, harness(hsm.Bugs{ReuseSession: true}))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught ReuseSession", rep.Runs)
	}
	if f := rep.Failed[0]; !strings.Contains(f.Err.Error(), `"every request signed"`) {
		t.Fatalf("caught at seed %d for another reason: %v", f.Seed, f.Err)
	}
}

// Without crashes the session lives: the plant passes.
func TestReuseSessionNeedsCrashes(t *testing.T) {
	o := opts(fault.Enable("link.cut", "points.latency"))
	o.DeterminismChecks = -1
	if rep := dsttest.Sweep(o, harness(hsm.Bugs{ReuseSession: true})); len(rep.Failed) > 0 {
		t.Fatalf("ReuseSession failed without crashes: seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
}
