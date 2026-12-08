package objstore_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/mistakes/objstore"
	"github.com/prince776/go-dst-kit/fault"
)

func harness(bugs objstore.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		outcomeUnknown := h.Sometimes("an append's outcome is unknown")
		svc := NewService() // the cloud service: outside every machine
		// The endpoint objstore.* calls cross; its process only stays up.
		h.Service("objstore", func(w *dst.World) { w.Sleep(time.Hour) })
		outcomes := map[string]objstore.Outcome{}
		for _, name := range []string{"c0", "c1", "c2"} {
			boots := 0
			h.Host(name, func(w *dst.World) {
				boots++
				store := faulty{svc.Bucket(w)} // the plain fake, with faults added
				log := objstore.NewLog(w, store, "log", bugs)
				for i := 0; ; i++ {
					id := fmt.Sprintf("%s.%d.%d", name, boots, i)
					o := log.Append(id)
					outcomes[id] = o
					if o == objstore.Unknown {
						outcomeUnknown()
					}
					w.Sleep(20 * time.Millisecond) // every append rereads the whole log
				}
			})
		}
		h.Final("the log agrees with what clients were told", func(w *dst.World) error {
			entries := objstore.Entries(svc.Peek("log"))
			in := map[string]int{}
			for _, id := range entries {
				in[id]++
				if in[id] == 2 {
					return fmt.Errorf("duplicate: %s is in the log twice", id)
				}
			}
			ids := slices.Sorted(func(yield func(string) bool) {
				for id := range outcomes {
					if !yield(id) {
						return
					}
				}
			})
			for _, id := range ids {
				switch o := outcomes[id]; {
				case o == objstore.Applied && in[id] == 0:
					return fmt.Errorf("lost update: %s was reported applied but isn't in the log", id)
				case o == objstore.NotApplied && in[id] > 0:
					return fmt.Errorf("lost ack: %s was reported not applied but is in the log", id)
				}
			}
			if len(entries) == 0 {
				return fmt.Errorf("nothing was appended")
			}
			return nil
		})
		h.Sometimes("point objstore.put: fail-after")
		h.Sometimes("fault: service.outage")
	}
}

func opts() dsttest.Options {
	return dsttest.Options{
		Seeds: 300,
		// As the tutorial's service chapters: the faults a client with a
		// 100ms per-request deadline can meet. Not the gray ones: a slow
		// link adds 5-300ms a way and stays slow in the recovery phase,
		// outlasting every deadline, and a correct system's timeouts must
		// outlast its slowest path (dsttest's DefaultFaults note).
		Faults:        fault.Enable("link.cut", "link.reset", "host.power-loss", "service.outage", fault.Points),
		FaultPhase:    5 * time.Second,
		RecoveryPhase: 2 * time.Second,
	}
}

// Verifies: [no-duplicates], [applied-is-durable], [not-applied-is-true]
// Fails if: the correct client breaks any of them on some seed (each
// planted bug below breaks one, so each check can fail).
func TestObjstore(t *testing.T) {
	dsttest.Run(t, opts(), harness(objstore.Bugs{}))
}

// Each planted bug must be caught, by the check it breaks.
func TestPlantedBugs(t *testing.T) {
	for name, c := range map[string]struct {
		bugs objstore.Bugs
		want string
	}{
		"BlindRetry":       {objstore.Bugs{BlindRetry: true}, "duplicate"},
		"TimeoutAsFailure": {objstore.Bugs{TimeoutAsFailure: true}, "lost ack"},
		"NoConditional":    {objstore.Bugs{NoConditional: true}, "lost update"},
	} {
		t.Run(name, func(t *testing.T) {
			o := opts()
			o.DeterminismChecks = -1
			rep := dsttest.Sweep(t, o, harness(c.bugs))
			if len(rep.Failed) == 0 {
				t.Fatalf("%s not caught in %d seeds", name, rep.Runs)
			}
			if err := rep.Failed[0].Err.Error(); !strings.Contains(err, c.want) {
				t.Fatalf("caught for the wrong reason: %s", err)
			}
			t.Logf("caught at seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
		})
	}
}

// The ambiguity bugs only show when a write can time out after taking
// effect. With no faults nothing times out, and they pass every seed;
// with a lost reply alone (FailAfter on objstore.put: the write happens,
// the caller sees a timeout) both are caught. Across a service host a
// slowed call is service-side working the caller waits out (dst's Call),
// so latency does not time one out; the other source, a cut holding the
// reply, is in TestPlantedBugs' mix too.
func TestAmbiguityBugsNeedFaultPoints(t *testing.T) {
	// In a fixed order: a sweep's worker finds its sweep by the order of
	// the test's calls (see dsttest's "Worker processes").
	for _, c := range []struct {
		name string
		bugs objstore.Bugs
	}{{"BlindRetry", objstore.Bugs{BlindRetry: true}}, {"TimeoutAsFailure", objstore.Bugs{TimeoutAsFailure: true}}} {
		name, bugs := c.name, c.bugs
		o := opts()
		o.Seeds, o.DeterminismChecks = 100, -1
		// No faults at all: no points, no cut links, so nothing times
		// out and the plants must pass. (The harness's coverage
		// expectations go unmet: no points, no outage.) A cut would be a
		// source of timeouts: one holding a reply leaves the write
		// applied and the caller none the wiser, which is what the plants
		// must not see here.
		o.Faults = fault.Enable()
		rep := dsttest.Sweep(t, o, harness(bugs))
		if len(rep.Failed) > 0 {
			t.Errorf("%s caught with no faults at all: %v", name, rep.Failed[0].Err)
		}
		// And the point's one ambiguous decision alone: a lost reply to a
		// put. The other points stay quiet (a zero Point never fires), so
		// nothing else reaches the caller.
		o.Faults = fault.Enable(fault.Points)
		o.Points = map[string]dsttest.Point{"objstore.": {}, "objstore.put": {FailAfter: 0.5}}
		if rep := dsttest.Sweep(t, o, harness(bugs)); len(rep.Failed) == 0 {
			t.Errorf("%s not caught with a lost reply alone in %d seeds", name, rep.Runs)
		}
	}
}
