// Package ledger moves money between accounts held in memory: a small
// system whose test reuses ordinary testify assertions inside the
// simulation, through a seed-scoped testing.TB (dsttest's Harness.T).
//
// Bugs plants two classic mistakes; the test shows each is caught by the
// check its assertions are named for.
//
// Verified:
//   - [money-conserved] The accounts' total never changes: not after a
//     transfer, and not between any two steps while transfers run.
//
// Depends on: dst
//
//dst:simulated
package ledger

import (
	"fmt"
	"slices"

	"github.com/prince776/go-dst-kit/dst"
)

// Bugs are mistakes Transfer can be told to make.
type Bugs struct {
	// SplitLock debits and credits under two separate holds of the lock:
	// between them the money is in neither account.
	SplitLock bool
	// ReadThenWrite reads both balances, lets other goroutines run, then
	// writes the new balances: a concurrent transfer's update is lost.
	ReadThenWrite bool
}

// Ledger is a set of accounts.
type Ledger struct {
	w        *dst.World
	mu       dst.Mutex
	balances map[string]int
	bugs     Bugs
}

// New returns a ledger with the opening balances.
func New(w *dst.World, opening map[string]int, bugs Bugs) *Ledger {
	l := &Ledger{w: w, balances: map[string]int{}, bugs: bugs}
	for k, v := range opening {
		l.balances[k] = v
	}
	return l
}

// Transfer moves amount from one account to another; an unknown account
// is an error, and a balance may go negative (an overdraft).
func (l *Ledger) Transfer(from, to string, amount int) error {
	l.mu.Lock()
	_, okF := l.balances[from]
	_, okT := l.balances[to]
	if !okF || !okT {
		l.mu.Unlock()
		return fmt.Errorf("ledger: unknown account in %s -> %s", from, to)
	}
	switch {
	case l.bugs.SplitLock:
		l.balances[from] -= amount
		l.mu.Unlock()
		l.w.Yield()
		l.mu.Lock()
		l.balances[to] += amount
	case l.bugs.ReadThenWrite:
		f, t := l.balances[from], l.balances[to]
		l.mu.Unlock()
		l.w.Yield()
		l.mu.Lock()
		l.balances[from], l.balances[to] = f-amount, t+amount
	default:
		l.balances[from] -= amount
		l.balances[to] += amount
	}
	l.mu.Unlock()
	return nil
}

// Total is the sum of every balance. It takes no lock: a check between
// steps reads it while no goroutine runs.
func (l *Ledger) Total() int {
	n := 0
	for _, v := range l.balances {
		n += v
	}
	return n
}

// Accounts are the account names, sorted.
func (l *Ledger) Accounts() []string {
	var out []string
	l.mu.Lock()
	for k := range l.balances {
		out = append(out, k)
	}
	l.mu.Unlock()
	slices.Sort(out)
	return out
}
