// Package semaphore is golang.org/x/sync/semaphore for a World: a
// weighted semaphore whose waits are the World's. In the real World a
// Weighted is a semaphore.Weighted.
//
//	sem := semaphore.NewWeighted(w, 4) // instead of semaphore.NewWeighted(4)
//
// The algorithm is x/sync's, step for step: a FIFO queue of waiters, the
// front one served first, a context checked before taking a free slot.
// Only the waiting differs: a simulated Acquire waits on a World channel
// and the context through the World, which x/sync's mutex and channels
// would hide from the simulation.
//
// Verified:
//   - [never-over-size] The weight held never exceeds the size: an
//     Acquire or TryAcquire that would pass it waits or is refused.
//     Release of more than is held panics, as x/sync's does.
//   - [fifo-no-barging] Waiters are served in the order they began to
//     wait, and a waiting request blocks later ones, even smaller ones
//     that would fit (TryAcquire refuses while anyone waits): a large
//     request is never starved.
//   - [acquire-honours-ctx] An Acquire whose context is done before it
//     is served returns the context's error and leaves the semaphore as
//     it was (a request larger than the size waits only for the
//     context); a context already done fails Acquire even with weight
//     free.
//   - [real-is-x-sync] In the real World every method is x/sync's.
//
// Depends on: dst, golang.org/x/sync/semaphore
package semaphore

import (
	"container/list"
	"context"

	"golang.org/x/sync/semaphore"

	"github.com/prince776/go-dst-kit/dst"
)

type waiter struct {
	n     int64
	ready dst.Chan[struct{}] // closed when the weight is granted
}

// Weighted is semaphore.Weighted for a World. Make one with NewWeighted.
type Weighted struct {
	real *semaphore.Weighted // the real World's

	w       *dst.World
	size    int64
	cur     int64
	mu      dst.Mutex
	waiters list.List // of waiter
}

// NewWeighted returns a semaphore of total weight n. It panics if n is
// negative, as x/sync's does.
func NewWeighted(w *dst.World, n int64) *Weighted {
	if !dst.Simulated(w) {
		return &Weighted{real: semaphore.NewWeighted(n)}
	}
	if n < 0 {
		panic("semaphore: size < 0")
	}
	return &Weighted{w: w, size: n}
}

// Acquire takes weight n, waiting until it is free or ctx is done. On
// failure it returns ctx.Err() and leaves the semaphore unchanged.
func (s *Weighted) Acquire(ctx context.Context, n int64) error {
	if s.real != nil {
		return s.real.Acquire(ctx, n)
	}
	if n < 0 {
		panic("semaphore: n < 0")
	}
	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		return ctx.Err()
	}
	if s.size-s.cur >= n && s.waiters.Len() == 0 {
		s.cur += n
		s.mu.Unlock()
		return nil
	}
	if n > s.size {
		// Don't make later requests wait behind one that can never be served.
		s.mu.Unlock()
		dst.Done(ctx).Recv()
		return ctx.Err()
	}
	ready := dst.MakeChan[struct{}](s.w, 0)
	elem := s.waiters.PushBack(waiter{n: n, ready: ready})
	s.mu.Unlock()

	var canceled bool
	dst.Select2(s.w,
		dst.OnDone(ctx, func() { canceled = true }),
		dst.OnRecv(ready, nil))
	if canceled {
		s.mu.Lock()
		if _, _, granted := ready.TryRecv(); granted {
			// Served after the context ended: give the weight back.
			s.cur -= n
			s.notifyWaiters()
		} else {
			front := s.waiters.Front() == elem
			s.waiters.Remove(elem)
			if front && s.size > s.cur {
				s.notifyWaiters()
			}
		}
		s.mu.Unlock()
		return ctx.Err()
	}
	if ctx.Err() != nil {
		s.Release(n)
		return ctx.Err()
	}
	return nil
}

// TryAcquire takes weight n if it is free and nobody waits, without
// waiting, reporting whether it did.
func (s *Weighted) TryAcquire(n int64) bool {
	if s.real != nil {
		return s.real.TryAcquire(n)
	}
	if n < 0 {
		panic("semaphore: n < 0")
	}
	s.mu.Lock()
	ok := s.size-s.cur >= n && s.waiters.Len() == 0
	if ok {
		s.cur += n
	}
	s.mu.Unlock()
	return ok
}

// Release gives back weight n. It panics if more is released than is
// held.
func (s *Weighted) Release(n int64) {
	if s.real != nil {
		s.real.Release(n)
		return
	}
	if n < 0 {
		panic("semaphore: n < 0")
	}
	s.mu.Lock()
	s.cur -= n
	if s.cur < 0 {
		s.mu.Unlock()
		panic("semaphore: released more than held")
	}
	s.notifyWaiters()
	s.mu.Unlock()
}

// notifyWaiters serves waiters from the front while their weight fits,
// stopping at the first that doesn't ([fifo-no-barging]).
func (s *Weighted) notifyWaiters() {
	for {
		next := s.waiters.Front()
		if next == nil {
			return
		}
		w := next.Value.(waiter)
		if s.size-s.cur < w.n {
			return
		}
		s.cur += w.n
		s.waiters.Remove(next)
		w.ready.Close()
	}
}
