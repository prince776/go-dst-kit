// Package raceprog holds small program code for race detection's verdict
// tests: accesses written outside test files, as a program's own package
// is (two accesses in test files are the harness's, which the filter
// drops).
package raceprog

import "github.com/prince776/go-dst-kit/dst"

// Counter is a program's shared state.
type Counter struct {
	N  int
	mu dst.Mutex
}

// Bump writes c.N without a lock: racy when two goroutines call it.
//
//go:noinline
func Bump(c *Counter) { c.N++ }

// BumpLocked writes c.N under c's lock.
//
//go:noinline
func BumpLocked(c *Counter) {
	c.mu.Lock()
	c.N++
	c.mu.Unlock()
}

// Read reads c.N without a lock.
//
//go:noinline
func Read(c *Counter) int { return c.N }

// Pair runs a and b as two goroutines of w and waits for both: edges to
// the caller only, never between a and b.
func Pair(w *dst.World, a, b func()) {
	var wg dst.WaitGroup
	wg.Go(w, a)
	wg.Go(w, b)
	wg.Wait()
}

// Marker is what the program reaches a run's markers through (a
// *dsttest.Harness).
type Marker interface {
	Mark(name string)
	Count(name string) int
}

// MarkLog is the program's log hook that marks each message (as an
// adopter's log writer does): the program's code calling the harness's
// Mark and Count.
func MarkLog(m Marker, msg string) {
	if m.Count("log: "+msg) < 1<<20 {
		m.Mark("log: " + msg)
	}
}

// Sim is a named device kept in the program's own package
// (dsttest.Device): its methods are the device's, and the program's code
// beside it (Bump) stays the program's ([race-device-package]).
type Sim struct{ n int }

// NewSim is a fresh Sim.
func NewSim() *Sim { return &Sim{} }

// Inc counts a call: the device's own state.
//
//go:noinline
func (s *Sim) Inc() { s.n++ }

// Count reads the count.
//
//go:noinline
func (s *Sim) Count() int { return s.n }

// Res is a fake's resource (dst.Opened), handed to the program by an op
// behind dst.Call: its methods are the fake's code ([race-device-package]).
type Res struct {
	n   int
	pad [2]int // large enough for leak tracking
}

// Inc counts an op on the resource: the fake's own state.
//
//go:noinline
func (r *Res) Inc() { r.n++ }

// Count reads the count, a method the program calls on the resource.
//
//go:noinline
func (r *Res) Count() int { return r.n }
