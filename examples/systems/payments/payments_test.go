package payments_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/examples/systems/payments"
	"github.com/prince776/go-dst-kit/fault"
)

func harness(bugs payments.Bugs) func(h *dsttest.Harness) {
	return func(h *dsttest.Harness) {
		// #region service
		bank := NewBank() // outside the host's start: its ledger outlives an outage
		// The endpoint bank.* calls cross; its process only stays up.
		h.Service("bank", func(w *dst.World) { w.Sleep(time.Hour) })
		// #endregion service
		orders := 0
		h.Host("shop", func(w *dst.World) {
			p := payments.NewPayer(w, faultyBank{bank}, bugs)
			for ; h.Phase() == dsttest.Faulty; orders++ {
				p.Pay(payments.Order(orders))
				w.Sleep(20 * time.Millisecond)
			}
		}, dsttest.NeverCrash())
		h.Final("every order paid once", func(*dst.World) error {
			for i := range orders {
				if n := bank.Paid(payments.Order(i)); n != 1 {
					return fmt.Errorf("%s paid %d times", payments.Order(i), n)
				}
			}
			return nil
		})
	}
}

func opts(faults fault.Mix) dsttest.Options {
	return dsttest.Options{Seeds: 300, Faults: faults, FaultPhase: 5 * time.Second, RecoveryPhase: 2 * time.Second}
}

// Verifies: [paid-once]
// Fails if: an order is paid twice or never, under partitions, one-way
// cuts and bank outages (RetryWithoutKey's plant shows the check can
// fail).
func TestPayments(t *testing.T) {
	dsttest.Run(t, opts(fault.Enable("link.cut", "link.cut-one-way", "service.outage", "points.latency")), harness(payments.Bugs{}))
}

// RetryWithoutKey is caught by a cut that loses a reply.
func TestPlantedRetryWithoutKey(t *testing.T) {
	o := opts(fault.Enable("link.cut-one-way", "points.latency"))
	o.DeterminismChecks = -1
	rep := dsttest.Sweep(t, o, harness(payments.Bugs{RetryWithoutKey: true}))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught RetryWithoutKey", rep.Runs)
	}
	if f := rep.Failed[0]; !strings.Contains(f.Err.Error(), `"every order paid once"`) {
		t.Fatalf("caught at seed %d for another reason: %v", f.Seed, f.Err)
	}
}

// NewKeyOnUnavailable is caught by a transfer that stopped after paying:
// the bank says unavailable, the payer pays again under a new key.
func TestPlantedNewKeyOnUnavailable(t *testing.T) {
	o := opts(fault.Enable(fault.Points))
	o.DeterminismChecks = -1
	rep := dsttest.Sweep(t, o, harness(payments.Bugs{NewKeyOnUnavailable: true}))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught NewKeyOnUnavailable", rep.Runs)
	}
	if f := rep.Failed[0]; !strings.Contains(f.Err.Error(), `"every order paid once"`) {
		t.Fatalf("caught at seed %d for another reason: %v", f.Seed, f.Err)
	}
	if rep.Coverage["point bank.transfer: stopped"] == 0 {
		t.Fatalf("no transfer stopped at a step: %v", rep.Coverage)
	}
}

// An outage refuses a transfer before anything happens: under outages
// alone "unavailable" is true, and NewKeyOnUnavailable passes. (A lost
// reply or a slow call before an outage catches it too: the earlier
// attempt paid under the old key.)
func TestNewKeyOnUnavailableNeedsStops(t *testing.T) {
	o := opts(fault.Enable("service.outage"))
	o.Seeds = 100 // a control: with the fault class it lacks, these 100 seeds catch the plant
	o.DeterminismChecks = -1
	if rep := dsttest.Sweep(t, o, harness(payments.Bugs{NewKeyOnUnavailable: true})); len(rep.Failed) > 0 {
		t.Fatalf("NewKeyOnUnavailable failed without stops: seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
}

// A slow call catches the plant as a cut does: the caller gives up at
// its 100ms deadline while the transfer runs, retries under no key, and
// the first transfer lands after the caller left.
func TestRetryWithoutKeyCaughtByLatency(t *testing.T) {
	o := opts(fault.Enable("points.latency"))
	o.Seeds = 100
	o.DeterminismChecks = -1
	rep := dsttest.Sweep(t, o, harness(payments.Bugs{RetryWithoutKey: true}))
	if len(rep.Failed) == 0 {
		t.Fatalf("%d seeds never caught RetryWithoutKey", rep.Runs)
	}
	if f := rep.Failed[0]; !strings.Contains(f.Err.Error(), `"every order paid once"`) {
		t.Fatalf("caught at seed %d for another reason: %v", f.Seed, f.Err)
	}
}

// Outages refuse requests before anything happens: on their own they
// never catch the plant (cuts and latency above do).
func TestRetryWithoutKeyNeedsCutsOrLatency(t *testing.T) {
	o := opts(fault.Enable("service.outage"))
	o.Seeds = 100 // a control: with the fault class it lacks, these 100 seeds catch the plant
	o.DeterminismChecks = -1
	if rep := dsttest.Sweep(t, o, harness(payments.Bugs{RetryWithoutKey: true})); len(rep.Failed) > 0 {
		t.Fatalf("RetryWithoutKey failed without cuts or latency: seed %d: %v", rep.Failed[0].Seed, rep.Failed[0].Err)
	}
}
