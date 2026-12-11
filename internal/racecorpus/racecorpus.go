// Package racecorpus is program code for the race POC's corpus
// (dst/racepoc_race_test.go): it stands for a user's own package (not
// the kit's, not a test file), so the corpus can place one side of a race
// in production code. The corpus's classifier counts it as the program's.
package racecorpus

import (
	"github.com/prince776/go-dst-kit/dst"
)

// Bank is a service fake with no lock: dst.Call runs each caller's op on
// the caller's goroutine, so two clients' deposits race.
type Bank struct{ balances map[string]int }

func NewBank() *Bank { return &Bank{balances: map[string]int{}} }

func (b *Bank) Deposit(acct string, n int) { b.balances[acct] += n }

// LockedBank is Bank with a lock (the safe twin).
type LockedBank struct {
	mu       dst.Mutex
	balances map[string]int
}

func NewLockedBank() *LockedBank { return &LockedBank{balances: map[string]int{}} }

func (b *LockedBank) Deposit(acct string, n int) {
	b.mu.Lock()
	b.balances[acct] += n
	b.mu.Unlock()
}

// Store is production code: it counts under its lock. N is exported, and
// a test client that reads it directly races with Add; Get reads it under
// the lock.
type Store struct {
	mu dst.Mutex
	N  int
}

func (s *Store) Add() {
	s.mu.Lock()
	s.N++
	s.mu.Unlock()
}

func (s *Store) Get() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.N
}
