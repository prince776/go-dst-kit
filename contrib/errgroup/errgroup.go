// Package errgroup is golang.org/x/sync/errgroup for a World: a group of
// goroutines started with the World, the first error cancelling the
// group's context. In the real World a Group is an errgroup.Group.
//
//	g, ctx := errgroup.WithContext(w, ctx) // instead of errgroup.WithContext(ctx)
//
// Verified:
//   - [first-error-cancels] Wait returns the first error a function
//     returned (nil if none), after every function has returned; the
//     context WithContext gave ends at that first error (its cause), or
//     when Wait returns.
//   - [limit-holds] With SetLimit(n) no more than n functions run at
//     once: Go waits for a free slot, TryGo refuses at the limit;
//     SetLimit panics while functions run.
//   - [real-is-errgroup] In the real World a Group behaves as an
//     errgroup.Group (it is one).
//   - [zero-group-works] A zero Group is ready to use, as errgroup's is:
//     its World is the one its first method runs on (dst.Or(nil), which
//     a simulation reports as a nil World: prefer New(w)).
//
// Depends on: dst, golang.org/x/sync/errgroup
package errgroup

import (
	"context"
	"fmt"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/prince776/go-dst-kit/dst"
)

// Group is errgroup.Group for a World. Make one with New or WithContext;
// a zero Group works too, on the World of the goroutine that first uses it.
type Group struct {
	once   sync.Once // setup
	w      *dst.World
	real   *errgroup.Group // the real World's
	cancel context.CancelCauseFunc

	wg     dst.WaitGroup
	mu     dst.Mutex
	free   *dst.Cond // a slot freed
	active int
	limit  int // -1: none
	err    error
}

// setup readies g on first use: a zero Group takes its goroutine's World
// ([zero-group-works]).
func (g *Group) setup() {
	g.once.Do(func() {
		g.w = dst.Or(g.w)
		if g.real == nil && !dst.Simulated(g.w) {
			g.real = &errgroup.Group{}
		}
		g.limit = -1
		g.free = dst.NewCond(&g.mu)
	})
}

// New returns a Group, as a zero errgroup.Group.
func New(w *dst.World) *Group {
	g := &Group{w: w}
	g.setup()
	return g
}

// WithContext returns a Group and a context derived from ctx that ends
// at the first error a function returns, or when Wait returns.
func WithContext(w *dst.World, ctx context.Context) (*Group, context.Context) {
	if !dst.Simulated(w) {
		real, ctx := errgroup.WithContext(ctx)
		g := &Group{w: w, real: real}
		g.setup()
		return g, ctx
	}
	ctx, cancel := dst.WithCancelCause(w, ctx)
	g := New(w)
	g.cancel = cancel
	return g, ctx
}

func (g *Group) done() {
	g.mu.Lock()
	g.active--
	g.free.Signal()
	g.mu.Unlock()
	g.wg.Done()
}

func (g *Group) start(f func() error) {
	g.wg.Add(1)
	g.w.Go(func() {
		defer g.done()
		if err := f(); err != nil {
			g.mu.Lock()
			first := g.err == nil
			if first {
				g.err = err
			}
			g.mu.Unlock()
			if first && g.cancel != nil {
				g.cancel(err)
			}
		}
	})
}

// Go calls f in a new goroutine of the World, waiting first for a slot
// if SetLimit set a limit.
func (g *Group) Go(f func() error) {
	g.setup()
	if g.real != nil {
		g.real.Go(f)
		return
	}
	g.mu.Lock()
	for g.limit >= 0 && g.active >= g.limit {
		g.free.WaitAs("errgroup: a free slot")
	}
	g.active++
	g.mu.Unlock()
	g.start(f)
}

// TryGo calls f in a new goroutine only if a slot is free, reporting
// whether it did.
func (g *Group) TryGo(f func() error) bool {
	g.setup()
	if g.real != nil {
		return g.real.TryGo(f)
	}
	g.mu.Lock()
	if g.limit >= 0 && g.active >= g.limit {
		g.mu.Unlock()
		return false
	}
	g.active++
	g.mu.Unlock()
	g.start(f)
	return true
}

// SetLimit limits the group to n functions at once (negative: no limit).
// It panics while functions run, as errgroup's does.
func (g *Group) SetLimit(n int) {
	g.setup()
	if g.real != nil {
		g.real.SetLimit(n)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active != 0 {
		panic(fmt.Errorf("errgroup: modify limit while %v goroutines in the group are still active", g.active))
	}
	g.limit = n
}

// Wait waits for every function to return, then returns the first error.
func (g *Group) Wait() error {
	g.setup()
	if g.real != nil {
		return g.real.Wait()
	}
	g.wg.Wait()
	if g.cancel != nil {
		g.cancel(g.err)
	}
	return g.err
}
