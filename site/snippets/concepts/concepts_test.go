package concepts

import (
	"context"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/realworld"
	"github.com/prince776/go-dst-kit/sim"
)

func production() {
	// #region real
	w := realworld.New(realworld.Options{}) // goroutines, time, os and net, as they are
	db := Open(w)
	db.Serve()
	// #endregion real
}

func TestModel(t *testing.T) {
	// #region faults
	opts := dsttest.Options{
		Seeds:  500,
		Faults: fault.Enable("host.crash", "link.cut", "service.outage").Enable(faults.PowerLossEffects()...),
	}
	// #endregion faults
	dsttest.Run(t, opts, func(h *dsttest.Harness) {
		// #region host
		db1 := h.Host("db1", func(w *dst.World) { // the host's main function: runs at boot and after every restart
			db := Open(w) // recover from whatever the disk kept
			db.Serve()
		})
		// #endregion host

		// #region process
		h.Process(db1, "compactor", func(w *dst.World) { Compact(w) }) // the process is named "db1/compactor"
		// #endregion process

		// #region device
		h.Host("signer", func(w *dst.World) { Open(w).Serve() },
			dsttest.Device("hsm", func(env sim.Env) Signer { return FakeHSM{} }))
		// #endregion device

		// #region service
		bank := &FakeBank{}                                          // the fake, created outside any host so its ledger outlives an outage
		h.Service("bank", func(w *dst.World) { w.Sleep(time.Hour) }) // the service host for "bank.*" calls; its process only stays up
		h.Host("shop", func(w *dst.World) {
			pay(context.Background(), w, bank, "order-1") // the program under test, given the fake
		})
		// #endregion service

		// #region checks
		h.Always("one leader per term", func() error { return nil }) // after every scheduling step
		h.Final("replicas converge", func(w *dst.World) error { return nil })
		changed := h.Sometimes("leader changed") // some seed must get there, or the sweep fails
		// a client, on the test's own host, which never fails
		h.Go(func(w *dst.World) {
			changed() // it got there: counted in this seed
		})
		// #endregion checks
	})
}

var _ = production

// FakeBank is the test's fake of the bank: an ordinary Go type that keeps
// a ledger in memory.
type FakeBank struct{ paid map[string]int }

func (b *FakeBank) Transfer(order string) error {
	if b.paid == nil {
		b.paid = map[string]int{}
	}
	b.paid[order]++
	return nil
}
