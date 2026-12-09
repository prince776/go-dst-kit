package pay_test

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/prince776/go-dst-kit/dst"
	"github.com/prince776/go-dst-kit/dsttest"
	"github.com/prince776/go-dst-kit/fault"
	"github.com/prince776/go-dst-kit/fault/faults"
	"github.com/prince776/go-dst-kit/integration/dsthttp"
	pay "github.com/prince776/go-dst-kit/site/snippets/quickstart/locked"
)

// #region test
func TestChargeOnce(t *testing.T) {
	// #region faults
	opts := dsttest.Options{Seeds: 100, Faults: fault.Enable("link.*", "host.power-loss").Enable(faults.PowerLossEffects()...)}
	// #endregion faults
	dsttest.Run(t, opts, func(h *dsttest.Harness) {
		// These live in the test, outside the hosts, so they survive crashes.
		var acked []string   // orders the service said it charged
		cards := &bank{h: h} // the bank's own record of every charge

		h.Host("pay", func(w *dst.World) { // runs at boot, and again after every restart
			cards.w = w
			s, err := pay.Open(w, "ledger", cards)
			if err != nil {
				return
			}
			for _, order := range acked {
				if !s.Has(order) {
					h.Failf("after a restart: %s was acknowledged, but the ledger lost it", order)
				}
			}
			mux := http.NewServeMux()
			mux.HandleFunc("POST /charge", s.Charge)
			dsthttp.ListenAndServe(w, &http.Server{Addr: "pay:80", Handler: mux})
		})

		h.Go(func(w *dst.World) { // a client, on a host that never fails
			client := dsthttp.Client(w, &http.Client{Timeout: time.Second})
			for i := range 10 {
				order := fmt.Sprintf("order-%d", i)
				for { // retry until the service says ok, as any careful client would
					resp, err := client.PostForm("http://pay:80/charge", url.Values{"order": {order}, "cents": {"500"}})
					if err == nil {
						resp.Body.Close()
						if resp.StatusCode == http.StatusOK {
							break
						}
					}
					w.Sleep(100 * time.Millisecond)
				}
				acked = append(acked, order)
			}
		})
	})
}

// #endregion test

// #region bank
// bank is a fake card network. It is slow now and then, it keeps one
// charge per idempotency key as real payment APIs do, and it fails the
// test when a card is charged twice for one order.
type bank struct {
	h       *dsttest.Harness
	w       *dst.World      // the World of the host calling it
	keys    map[string]bool // idempotency keys seen
	charged map[string]bool // orders charged
}

func (b *bank) Charge(key, order string, cents int) error {
	if b.keys == nil {
		b.keys, b.charged = map[string]bool{}, map[string]bool{}
	}
	if b.keys[key] {
		b.h.Logf("bank: %s again, key %s seen before: nothing charged", order, key)
	} else {
		b.keys[key] = true
		b.h.Logf("bank: charged %s, key %s", order, key)
		if b.charged[order] {
			b.h.Failf("%s: the card was charged twice", order)
		}
		b.charged[order] = true
	}
	if b.w.Rand().IntN(10) == 0 {
		b.w.Sleep(2 * time.Second) // now and then, the bank is slow
	} else {
		b.w.Sleep(20 * time.Millisecond)
	}
	return nil
}

// #endregion bank
