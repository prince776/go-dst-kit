// Package work holds the "Work that takes time" guide's sample.
//
//dst:simulated
package work

import (
	"time"

	"github.com/prince776/go-dst-kit/dst"
)

// Store keeps its rows in tables: Flush adds one, Compact merges them.
type Store struct {
	mu     dst.Mutex
	tables [][]string
}

// Flush adds a table.
func (s *Store) Flush(rows []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tables = append(s.tables, rows)
}

// Rows is how many rows the store holds.
func (s *Store) Rows() (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tables {
		n += len(t)
	}
	return n
}

// #region compact
// Compact merges the tables there are into one.
func (s *Store) Compact(w *dst.World) {
	s.mu.Lock()
	old := s.tables
	s.mu.Unlock()

	var merged []string
	for _, t := range old {
		merged = append(merged, t...)
	}
	dst.Work(w, "compact", time.Duration(len(merged))*time.Microsecond) // about 1µs a row

	s.mu.Lock()
	defer s.mu.Unlock()
	s.tables = append([][]string{merged}, s.tables[len(old):]...) // keep what was flushed meanwhile
}

// #endregion compact
