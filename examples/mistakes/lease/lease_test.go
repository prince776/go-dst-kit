package lease_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/mistakes/lease"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
)

// Drift bounds the tests use: realistic, and exaggerated to reach the
// edge of the drift assumption quickly.
const (
	realistic   = 100e-6
	exaggerated = 0.05
)

func harness(bugs lease.Bugs, drift float64) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		handedOver, quietChecked := h.Sometimes("lease handed over"), h.Sometimes("quiet window checked")
		var lastHolder string
		var grantsInRecovery int
		var grants []time.Duration // true times, since the run's start
		lock := h.Host("lock", func(w *dst.World) {
			s := lease.NewServer(w, bugs)
			s.OnGrant = func(client string) {
				if client != lastHolder && lastHolder != "" {
					handedOver()
				}
				lastHolder = client
				grants = append(grants, h.Elapsed())
				if h.Phase() == dsttest.Recovery {
					grantsInRecovery++
				}
			}
			ln, err := w.Net().Listen("tcp", "lock:1")
			if err != nil {
				h.Failf("listen: %v", err)
				return
			}
			s.Serve(ln)
		})
		// The store plays a reliable storage service: never crashed (it can
		// still be paused and partitioned).
		var store *lease.Store
		h.Host("store", func(w *dst.World) {
			store = lease.NewStore(w, bugs)
			ln, err := w.Net().Listen("tcp", "store:2")
			if err != nil {
				h.Failf("listen: %v", err)
				return
			}
			store.Serve(ln)
		}, dsttest.NeverCrash())
		h.Always("the store never accepts a stale holder's write", func() error {
			if store != nil && store.Regressed != "" {
				return fmt.Errorf("%s", store.Regressed)
			}
			return nil
		})
		clients := map[string]*lease.Client{}
		var machines []*dsttest.Host
		for i := range 3 {
			name := fmt.Sprintf("c%d", i)
			machines = append(machines, h.Host(name, func(w *dst.World) {
				c := lease.NewClient(w, name, "lock:1", bugs)
				c.MaxDrift = drift
				c.Store = "store:2"
				clients[name] = c // a restarted client starts with no lease
				c.Run()
			}))
		}
		h.Always("at most one live client believes it holds the lease", func() error {
			var holders []string
			for _, m := range machines {
				if c := clients[m.Name()]; c != nil && !m.Dead() && c.Holds() {
					holders = append(holders, m.Name())
				}
			}
			if len(holders) > 1 {
				return fmt.Errorf("%v all believe they hold it", holders)
			}
			return nil
		})
		// Bounded failover, during faults too: whenever the server and a
		// client have been quiet together for FailoverBound, a grant came
		// within FailoverBound of the quiet's start.
		h.Final("a lease is granted when quiet", func(*dst.World) error {
			start := h.Now().Add(-h.Elapsed()) // the run's start, in true time
			for _, m := range machines {
				for _, q := range h.Quiet(lock, m) {
					from, to := q.From.Sub(start), q.To.Sub(start)
					if to-from <= lease.FailoverBound {
						continue
					}
					quietChecked()
					i, _ := slices.BinarySearch(grants, from)
					if i == len(grants) || grants[i] > from+lease.FailoverBound {
						return fmt.Errorf("lock and %s quiet from %v to %v, but no grant from %v to %v", m.Name(), from, to, from, from+lease.FailoverBound)
					}
				}
			}
			return nil
		})
		h.Final("the lease is granted once faults stop", func(*dst.World) error {
			if grantsInRecovery == 0 {
				return fmt.Errorf("no grant during the recovery phase")
			}
			return nil
		})
	}
}

// optsFor tests right up to the drift bound the clients assume.
func optsFor(drift float64) dsttest.Options {
	return dsttest.Options{
		Seeds:         300,
		Faults:        fault.Enable("host.power-loss", "link.cut", "host.pause", "points.latency").Enable(faults.Network()...),
		FaultPhase:    5 * time.Second,
		RecoveryPhase: 2 * time.Second,
		Clock:         dsttest.ClockOptions{MaxDrift: drift},
	}
}

// Verifies: [one-holder], [lease-is-granted], [writes-are-fenced],
// [lease-granted-when-quiet]
// Fails if: two clients ever believe they hold the lease at once, no one
// gets it after faults stop, or the server and a client are quiet for
// FailoverBound with no grant (HolderGrace's plant shows it can fail).
func TestLease(t *testing.T) {
	for _, drift := range []float64{realistic, exaggerated} {
		t.Run(fmt.Sprintf("drift=%g", drift), func(t *testing.T) {
			dsttest.Run(t, optsFor(drift), harness(lease.Bugs{}, drift))
		})
	}
}

// Each planted bug must be caught: as two simultaneous holders, or as a
// stale holder's write getting into the store.
func TestPlantedBugs(t *testing.T) {
	for name, c := range map[string]struct {
		bugs   lease.Bugs
		drift  float64  // the bound that exposes it
		faults []string // beyond optsFor's
	}{
		"ClockFromReply": {lease.Bugs{ClockFromReply: true}, realistic, nil},
		"NoStepDown":     {lease.Bugs{NoStepDown: true}, realistic, nil},
		"ServerForgets":  {lease.Bugs{ServerForgets: true}, realistic, nil},
		"NoDriftMargin":  {lease.Bugs{NoDriftMargin: true}, exaggerated, nil},
		"AbsoluteExpiry": {lease.Bugs{AbsoluteExpiry: true}, realistic, nil},
		"NoFencing":      {lease.Bugs{NoFencing: true}, realistic, nil},
		"HolderGrace":    {lease.Bugs{HolderGrace: true}, realistic, nil},
		// clock.step: the server's wall clock steps forward while a lease
		// runs, mid-run.
		"WallClockLease": {lease.Bugs{WallClockLease: true}, realistic, []string{"clock.step"}},
	} {
		t.Run(name, func(t *testing.T) {
			o := optsFor(c.drift)
			o.DeterminismChecks = -1
			o.Faults = o.Faults.Enable(c.faults...)
			if name == "ClockFromReply" {
				o.Seeds = 1000 // caught in about 1% of seeds: 300 miss it 5% of the time
			}
			rep := dsttest.Sweep(t, o, harness(c.bugs, c.drift))
			if len(rep.Failed) == 0 {
				t.Fatalf("%d seeds never caught %s", rep.Runs, name)
			}
			if err := rep.Failed[0].Err.Error(); !strings.Contains(err, "all believe they hold it") && !strings.Contains(err, "stale holder's write") && !strings.Contains(err, "no grant from") {
				t.Fatalf("%s caught for the wrong reason: %v", name, err)
			}
			t.Logf("caught at seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
		})
	}
}

// Correct clients and server under clock steps too: they measure with
// w.Since and w.Until, which a step doesn't move.
func TestLeaseClockSteps(t *testing.T) {
	o := optsFor(realistic)
	o.Faults = o.Faults.Enable("clock.step")
	dsttest.Run(t, o, harness(lease.Bugs{}, realistic))
}

// A wall-clock lease table is right until the clock steps: without
// clock.step the plant passes.
func TestWallClockLeaseNeedsSteps(t *testing.T) {
	o := optsFor(realistic)
	o.Seeds = 100 // a control: with the fault class it lacks, these 100 seeds catch the plant
	o.DeterminismChecks = -1
	if rep := dsttest.Sweep(t, o, harness(lease.Bugs{WallClockLease: true}, realistic)); len(rep.Failed) > 0 {
		t.Fatalf("WallClockLease failed without clock steps: %v", rep.Failed[0].Err)
	}
}

// The clock bugs need skew: with synchronized clocks they pass.
func TestClockBugsNeedSkew(t *testing.T) {
	// In a fixed order: a sweep's worker finds its sweep by the order of
	// the test's calls (see dsttest's "Worker processes").
	for _, c := range []struct {
		name string
		bugs lease.Bugs
	}{{"NoDriftMargin", lease.Bugs{NoDriftMargin: true}}, {"AbsoluteExpiry", lease.Bugs{AbsoluteExpiry: true}}} {
		name, bugs := c.name, c.bugs
		o := optsFor(exaggerated)
		o.Seeds = 200 // a control: with skew, these 200 seeds catch both plants (NoDriftMargin first at seed 157)
		o.DeterminismChecks = -1
		o.Clock = dsttest.ClockOptions{Synchronized: true}
		if rep := dsttest.Sweep(t, o, harness(bugs, exaggerated)); len(rep.Failed) > 0 {
			t.Errorf("%s failed with synchronized clocks: %v", name, rep.Failed[0].Err)
		}
	}
}
