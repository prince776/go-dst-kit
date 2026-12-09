// Package pay is the quickstart's payment service at one step of the page.
//
//dst:simulated
package pay

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/prince776/go-dst-kit/dst"
)

// #region service
// Bank charges cards. Like real payment APIs, it makes a charge only once
// per idempotency key: a second request with the same key changes nothing.
type Bank interface {
	Charge(idempotencyKey, order string, cents int) error
}

// Service charges orders. Its ledger file has one line per order charged.
type Service struct {
	w      *dst.World
	bank   Bank
	ledger dst.File
	mu     dst.Mutex
	seen   map[string]bool // orders in the ledger
}

// #region charge
// Charge handles POST /charge with an order id and an amount in cents.
func (s *Service) Charge(rw http.ResponseWriter, r *http.Request) {
	order := r.FormValue("order")
	cents, _ := strconv.Atoi(r.FormValue("cents"))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen[order] { // a retry of an order already charged
		fmt.Fprintln(rw, "ok")
		return
	}
	key := fmt.Sprint(s.w.Rand().Uint64()) // a fresh key for each request
	if err := s.bank.Charge(key, order, cents); err != nil {
		http.Error(rw, err.Error(), http.StatusBadGateway)
		return
	}
	if _, err := fmt.Fprintf(s.ledger, "%s %d\n", order, cents); err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := s.ledger.Sync(); err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}
	s.seen[order] = true
	fmt.Fprintln(rw, "ok")
}

// #endregion charge
// #endregion service

// Open opens the ledger and reads back the orders it has charged.
func Open(w *dst.World, name string, bank Bank) (*Service, error) {
	f, err := w.FS().OpenFile(name, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	data, err := dst.ReadFile(w.FS(), name)
	if err != nil {
		return nil, err
	}
	// A power loss can leave half a line at the end: cut it off.
	end := bytes.LastIndexByte(data, '\n') + 1
	if err := dst.Truncate(w.FS(), name, int64(end)); err != nil {
		return nil, err
	}
	s := &Service{w: w, bank: bank, ledger: f, seen: map[string]bool{}}
	for line := range strings.SplitSeq(string(data[:end]), "\n") {
		if order, _, ok := strings.Cut(line, " "); ok {
			s.seen[order] = true
		}
	}
	return s, nil
}

// Has reports whether the ledger has a charge for order.
func (s *Service) Has(order string) bool { return s.seen[order] }
