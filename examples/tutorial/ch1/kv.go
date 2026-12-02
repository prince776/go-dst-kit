// Package kv is the tutorial's key-value store as chapter 1 leaves it:
// one host, every write numbered with the key's next version.
//
//dst:simulated
package kv

import (
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// #region store

// Store holds string values, each key with a version: 1 after its first
// write, one more after each write since.
type Store struct {
	w    *dst.World
	mu   dst.Mutex
	vals map[string]string
	vers map[string]int
	bugs Bugs
}

// Bugs are mistakes the tutorial plants, to show the test catches them.
type Bugs struct {
	// UnlockedPut reads the version, writes, and stores the version
	// without holding the lock across the three.
	UnlockedPut bool
}

func NewStore(w *dst.World, bugs Bugs) *Store {
	return &Store{w: w, vals: map[string]string{}, vers: map[string]int{}, bugs: bugs}
}

// Put stores val under key and returns the key's new version.
func (s *Store) Put(key, val string) int {
	if !s.bugs.UnlockedPut {
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	v := s.vers[key] + 1
	s.w.Sleep(time.Millisecond) // writing the value takes a moment
	s.vals[key], s.vers[key] = val, v
	return v
}

// Get returns key's value and version (0 if it was never written).
func (s *Store) Get(key string) (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vals[key], s.vers[key]
}

// #endregion store
